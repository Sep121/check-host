// Command server is the check-host clone backend: it serves the web UI,
// accepts donated node connections over WebSocket and dispatches checks.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Sep121/check-host/internal/server/auth"
	"github.com/Sep121/check-host/internal/server/geo"
	"github.com/Sep121/check-host/internal/server/heleket"
	"github.com/Sep121/check-host/internal/server/hub"
	"github.com/Sep121/check-host/internal/server/jobs"
	"github.com/Sep121/check-host/internal/server/quota"
	"github.com/Sep121/check-host/internal/server/store"
)

var (
	adminToken = flag.String("admin-token", os.Getenv("ADMIN_TOKEN"), "admin API token (X-Admin-Token header)")
)

func main() {
	addr := flag.String("addr", ":8437", "listen address")
	dbPath := flag.String("db", "check-host.db", "bbolt database file")
	webDir := flag.String("web", "./web", "static web directory")

	// accounts, logins and the daily limits
	baseURL := flag.String("base-url", os.Getenv("CH_BASE_URL"),
		"public origin of this site (https://check-host.cv); logins stay off when empty")
	freeLimit := flag.Int("free-daily-limit", envInt("CH_FREE_DAILY_LIMIT", 5),
		"free checks per visitor per UTC day, counted per account or per IP address (0 = no limit)")
	// what a payment buys, and the gateway that takes it
	proPrice := flag.Float64("pro-price", envFloat("CH_PRO_PRICE", 1), "price of a paid month, in USD")
	proTests := flag.Int("pro-tests", envInt("CH_PRO_TESTS", 500), "tests a paid month holds (0 = no limit)")
	proDays := flag.Int("pro-days", envInt("CH_PRO_DAYS", 30), "days in a paid month")
	proContact := flag.String("pro-contact", os.Getenv("CH_PRO_CONTACT"),
		"how unpaid users reach the operator; shown when payments are off")
	heleketMerchant := flag.String("heleket-merchant", os.Getenv("CH_HELEKET_MERCHANT"),
		"Heleket merchant ID (payments stay off until it and the API key are set)")
	heleketKey := flag.String("heleket-key", os.Getenv("CH_HELEKET_API_KEY"), "Heleket payment API key")
	googleID := flag.String("google-client-id", os.Getenv("CH_GOOGLE_CLIENT_ID"), "Google OAuth client ID (empty = Google login off)")
	googleSecret := flag.String("google-client-secret", os.Getenv("CH_GOOGLE_CLIENT_SECRET"), "Google OAuth client secret")
	flag.Parse()

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer st.Close()

	gr := geo.New()
	h := hub.New(st, gr)
	d := jobs.New(st, h, gr)

	month := time.Duration(*proDays) * 24 * time.Hour
	q := quota.New(st, *freeLimit, *proTests, month)
	offer := auth.Offer{Price: strconv.FormatFloat(*proPrice, 'f', 2, 64), Currency: "USD", Tests: *proTests, Days: *proDays}
	am, err := auth.New(st, auth.Config{
		BaseURL:    *baseURL,
		Google:     auth.Credentials{ClientID: *googleID, ClientSecret: *googleSecret},
		Quota:      q,
		ProContact: *proContact,
		Pay:        auth.PayConfig{Gateway: heleket.New("", *heleketMerchant, *heleketKey), Offer: offer},
	})
	if err != nil {
		log.Fatalf("auth: %v", err)
	}
	if (*googleID == "") != (*googleSecret == "") {
		log.Printf("auth: Google login is off: client id and secret must both be set")
	}
	if (*heleketMerchant == "") != (*heleketKey == "") {
		log.Printf("payments are off: Heleket merchant id and API key must both be set")
	}
	log.Printf("limits: %d free checks/day; a paid month (%d days) holds %d tests for %s %s",
		*freeLimit, *proDays, *proTests, offer.Price, offer.Currency)
	janitor, stopJanitor := context.WithCancel(context.Background())
	defer stopJanitor()
	am.StartJanitor(janitor)

	mux := http.NewServeMux()

	// node connections
	mux.HandleFunc("/ws/node", h.HandleWS)

	// accounts: /auth/google/{start|callback} and /auth/logout
	mux.HandleFunc("/auth/", am.HandleAuth)

	// ---- public API ----
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"status":          "ok",
			"connected_nodes": h.ConnectedCount(),
			"time":            time.Now().UTC(),
		})
	})

	// who am I, what may I do today, which logins does the site offer, what is for sale
	mux.HandleFunc("/api/me", am.HandleMe)

	// payments: /api/buy opens one, /api/order/{id} tells how it is going,
	// and /pay/heleket/callback is where Heleket announces the result
	mux.HandleFunc("/api/buy", am.HandleBuy)
	mux.HandleFunc("/api/order/", am.HandleOrder)
	mux.HandleFunc("/pay/heleket/callback", am.HandleWebhook)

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

	// one check is one test, taken from the caller's daily allowance
	mux.HandleFunc("/api/check", handleCheck(d, q, am))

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
			httpError(w, http.StatusInternalServerError, err.Error())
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
			httpError(w, http.StatusInternalServerError, err.Error())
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
			httpError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, n)
	})
	mux.HandleFunc("/admin/api/users", handleAdminUsers(st))
	mux.HandleFunc("/admin/api/user/", handleAdminUser(am))
	mux.HandleFunc("/admin/api/orders", handleAdminOrders(st))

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
	if err := http.ListenAndServe(*addr, mux); err != nil {
		log.Fatal(err)
	}
}

// handleCheck serves POST /api/check. One check is one test: it is taken
// from the caller's daily allowance first and given back if it does not
// start, so refused checks never cost anything.
func handleCheck(d *jobs.Dispatcher, q *quota.Limiter, am *auth.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
		var req struct {
			Probe    string `json:"probe"`
			Target   string `json:"target"`
			Port     int    `json:"port"`
			MaxNodes int    `json:"max_nodes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			httpError(w, http.StatusBadRequest, "bad json")
			return
		}
		id := am.Identify(r)
		taken, err := q.Reserve(id.Subject, id.UserKey())
		if err != nil {
			if errors.Is(err, quota.ErrExceeded) {
				used := taken
				until := time.Until(used.ResetsAt)
				if until < 0 {
					until = 0
				}
				w.Header().Set("Retry-After", strconv.Itoa(int(until.Seconds())+1))
				httpErrorQuota(w, http.StatusTooManyRequests, fmt.Sprintf(
					"daily limit reached: %d of %d tests used %s; resets at 00:00 UTC",
					used.Used, used.Limit, scope(id)), used)
				return
			}
			log.Printf("api: quota: %v", err)
			httpError(w, http.StatusInternalServerError, "daily limit could not be checked")
			return
		}
		check, assigned, err := d.Create(req.Probe, strings.TrimSpace(req.Target), req.Port, req.MaxNodes, true)
		if err != nil {
			q.Release(id.Subject, taken) // refused: the test goes back
			httpError(w, http.StatusBadRequest, err.Error())
			return
		}
		// xray targets carry credentials: log the masked display form
		log.Printf("api: check %s %s %s -> %d nodes (by %s)", check.ID[:8], check.Probe, jobs.DisplayTarget(check), len(assigned), id.Subject)
		used := taken
		w.Header().Set("X-Quota-Limit", strconv.Itoa(used.Limit))
		w.Header().Set("X-Quota-Remaining", strconv.Itoa(used.Remaining))
		writeJSON(w, map[string]any{
			"request_id":    check.ID,
			"probe":         check.Probe,
			"target":        check.Target,
			"expected":      len(assigned),
			"permanent_url": "/?report=" + check.ID,
			"xray":          check.Xray,
			"quota":         used,
		})
	}
}

// handleAdminUsers serves GET /admin/api/users: every account with its plan.
func handleAdminUsers(st *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !adminOK(r) {
			httpError(w, http.StatusUnauthorized, "bad admin token")
			return
		}
		all, err := st.AllUsers()
		if err != nil {
			httpError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if all == nil {
			all = []store.User{}
		}
		writeJSON(w, all)
	}
}

// handleAdminOrders serves GET /admin/api/orders: every payment, newest first.
func handleAdminOrders(st *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !adminOK(r) {
			httpError(w, http.StatusUnauthorized, "bad admin token")
			return
		}
		all, err := st.AllOrders()
		if err != nil {
			httpError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if all == nil {
			all = []store.Order{}
		}
		writeJSON(w, all)
	}
}

// handleAdminUser serves /admin/api/user/{key}/{plan|ban|unban}; plan takes
// POST {"days":N} and gives a paid month of that length, which is how a
// payment taken by hand is recorded.
func handleAdminUser(am *auth.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !adminOK(r) {
			httpError(w, http.StatusUnauthorized, "bad admin token")
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/admin/api/user/"), "/")
		if len(parts) != 2 {
			httpError(w, http.StatusBadRequest, "use /admin/api/user/{key}/{plan|ban|unban}")
			return
		}
		key, action := parts[0], parts[1]
		var u store.User
		var err error
		switch action {
		case "plan":
			if r.Method != http.MethodPost {
				httpError(w, http.StatusMethodNotAllowed, `POST {"days":N} to set a plan`)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
			var req struct {
				Days int `json:"days"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				httpError(w, http.StatusBadRequest, "bad json")
				return
			}
			u, err = am.GrantPlan(key, req.Days)
		case "ban":
			u, err = am.SetBanned(key, true)
		case "unban":
			u, err = am.SetBanned(key, false)
		default:
			httpError(w, http.StatusBadRequest, "unknown action")
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			httpError(w, http.StatusNotFound, "user not found")
			return
		}
		if err != nil {
			httpError(w, http.StatusInternalServerError, err.Error())
			return
		}
		log.Printf("admin: user %s: %s (plan until %s)", key, action, u.Plan.Until.Format("2006-01-02"))
		writeJSON(w, u)
	}
}

// scope names what a limit is counted on, for messages.
func scope(id auth.Identity) string {
	if id.SignedIn {
		return "on this account"
	}
	return "from this address"
}

// envFloat reads a number from the environment, falling back to def.
func envFloat(key string, def float64) float64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 {
		log.Printf("config: ignoring invalid %s=%q, using %v", key, v, def)
		return def
	}
	return f
}

// envInt reads an integer setting from the environment, falling back to def.
func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		log.Printf("config: ignoring invalid %s=%q, using %d", key, v, def)
		return def
	}
	return n
}

func adminOK(r *http.Request) bool {
	if *adminToken == "" {
		return false
	}
	tok := r.Header.Get("X-Admin-Token")
	if tok == "" {
		// convenience: allow ?token= too for simple curl use
		tok = r.URL.Query().Get("token")
	}
	return tok == *adminToken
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

// httpErrorQuota is httpError that also carries the caller's allowance, so a
// client can tell why it was refused and when it resets.
func httpErrorQuota(w http.ResponseWriter, code int, msg string, st quota.Status) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": msg, "quota": st})
}
