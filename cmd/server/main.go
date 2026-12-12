// Command server is the check-host clone backend: it serves the web UI,
// accepts donated node connections over WebSocket and dispatches checks.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/sinaspooler/check-host/internal/server/geo"
	"github.com/sinaspooler/check-host/internal/server/hub"
	"github.com/sinaspooler/check-host/internal/server/jobs"
	"github.com/sinaspooler/check-host/internal/server/store"
)

var (
	adminToken = flag.String("admin-token", os.Getenv("ADMIN_TOKEN"), "admin API token (X-Admin-Token header)")
)

func main() {
	addr := flag.String("addr", ":8437", "listen address")
	dbPath := flag.String("db", "check-host.db", "bbolt database file")
	webDir := flag.String("web", "./web", "static web directory")
	flag.Parse()

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer st.Close()

	gr := geo.New()
	h := hub.New(st, gr)
	d := jobs.New(st, h, gr)

	mux := http.NewServeMux()

	// node connections
	mux.HandleFunc("/ws/node", h.HandleWS)

	// ---- public API ----
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"status":          "ok",
			"connected_nodes": h.ConnectedCount(),
			"time":            time.Now().UTC(),
		})
	})

	mux.HandleFunc("/api/nodes", func(w http.ResponseWriter, r *http.Request) {
		// public list: live nodes that are active (trial nodes stay hidden)
		var out []map[string]any
		for _, n := range h.LiveNodes() {
			s, err := st.GetNode(n.ID)
			if err != nil || s.Status != "active" {
				continue
			}
			out = append(out, map[string]any{
				"node_id":      n.ID,
				"country_code": n.Location.CountryCode,
				"country":      n.Location.Country,
				"city":         n.Location.City,
				"asn":          n.Location.ASN,
				"isp":          n.Location.ISP,
			})
		}
		sort.Slice(out, func(i, j int) bool {
			a, _ := out[i]["country"].(string)
			b, _ := out[j]["country"].(string)
			return a < b
		})
		if out == nil {
			out = []map[string]any{}
		}
		writeJSON(w, out)
	})

	mux.HandleFunc("/api/check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Probe    string `json:"probe"`
			Target   string `json:"target"`
			Port     int    `json:"port"`
			MaxNodes int    `json:"max_nodes"`
		}
		if !decodeRequest(w, r, &req) {
			return
		}
		check, assigned, err := d.Create(req.Probe, strings.TrimSpace(req.Target), req.Port, req.MaxNodes, true)
		if err != nil {
			if errors.Is(err, jobs.ErrNoNodes) {
				httpError(w, http.StatusServiceUnavailable, "no eligible nodes available for this check")
				return
			}
			httpError(w, http.StatusBadRequest, "unable to create check; verify the request")
			return
		}
		// xray targets carry credentials: log the masked display form
		log.Printf("api: check %s %s %s -> %d nodes", check.ID[:8], check.Probe, jobs.DisplayTarget(check), len(assigned))
		writeJSON(w, map[string]any{
			"request_id":    check.ID,
			"probe":         check.Probe,
			"target":        jobs.DisplayTarget(check),
			"expected":      len(assigned),
			"permanent_url": "/?report=" + check.ID,
			"xray":          check.Xray,
		})
	})

	mux.HandleFunc("/api/check/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/api/check/")
		if id == "" {
			httpError(w, http.StatusBadRequest, "missing check id")
			return
		}
		rep, err := d.Get(id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				httpError(w, http.StatusNotFound, "check not found")
				return
			}
			httpError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		writeJSON(w, rep)
	})

	// ---- admin (X-Admin-Token) ----
	mux.HandleFunc("/admin/api/nodes", func(w http.ResponseWriter, r *http.Request) {
		if !adminOK(r) {
			httpError(w, http.StatusUnauthorized, "bad admin token")
			return
		}
		all, err := st.AllNodes()
		if err != nil {
			httpError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		writeJSON(w, all)
	})
	mux.HandleFunc("/admin/api/node/", func(w http.ResponseWriter, r *http.Request) {
		if !adminOK(r) {
			httpError(w, http.StatusUnauthorized, "bad admin token")
			return
		}
		// path: /admin/api/node/{id}/{ban|unban}
		rest := strings.TrimPrefix(r.URL.Path, "/admin/api/node/")
		parts := strings.Split(rest, "/")
		if len(parts) != 2 {
			httpError(w, http.StatusBadRequest, "use /admin/api/node/{id}/{ban|unban}")
			return
		}
		n, err := st.GetNode(parts[0])
		if err != nil {
			httpError(w, http.StatusNotFound, "node not found")
			return
		}
		switch parts[1] {
		case "ban":
			n.Status = "banned"
		case "unban":
			n.Status = "trial"
		default:
			httpError(w, http.StatusBadRequest, "unknown action")
			return
		}
		if err := st.PutNode(n); err != nil {
			httpError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		writeJSON(w, n)
	})

	// static web UI
	fs := http.FileServer(http.Dir(*webDir))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.ServeFile(w, r, *webDir+"/index.html")
			return
		}
		fs.ServeHTTP(w, r)
	})

	log.Printf("server listening on %s (web=%s db=%s)", *addr, *webDir, *dbPath)
	srv := newHTTPServer(*addr, limitChecks(mux))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("http shutdown: %v", err)
			_ = srv.Close()
		}
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("http server: %v", err)
	}
	stop()
	<-shutdownDone
}

func adminOK(r *http.Request) bool {
	if *adminToken == "" {
		return false
	}
	tok := r.Header.Get("X-Admin-Token")
	return subtle.ConstantTimeCompare([]byte(tok), []byte(*adminToken)) == 1
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
