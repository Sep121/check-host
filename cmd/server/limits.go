package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

const maxRequestBody = 64 << 10

func decodeRequest(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	d := json.NewDecoder(r.Body)
	err := d.Decode(dst)
	if err == nil {
		var extra any
		if e := d.Decode(&extra); e != io.EOF {
			err = e
			if err == nil {
				err = errors.New("extra JSON value")
			}
		}
	}
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpError(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			httpError(w, http.StatusBadRequest, "bad json")
		}
		return false
	}
	return true
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	// Upgraded WebSockets own their connection deadlines. Avoid a global
	// WriteTimeout so long-lived node connections remain usable.
	return &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
}

func limitChecks(next http.Handler) http.Handler {
	type bucket struct {
		start time.Time
		count int
	}
	var mu sync.Mutex
	var nextSweep time.Time
	clients := make(map[string]bucket)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/check" || r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		// Only trust the peer address; forwarding headers are client controlled.
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		now := time.Now()
		mu.Lock()
		if !now.Before(nextSweep) {
			nextSweep = now.Add(time.Second)
			for key, b := range clients {
				if now.Sub(b.start) >= time.Minute {
					delete(clients, key)
				}
			}
		}
		b := clients[ip]
		if now.Sub(b.start) >= time.Minute {
			delete(clients, ip)
			b = bucket{start: now}
		}
		allowed := b.count < 10 && (len(clients) < 10000 || b.count > 0)
		if allowed {
			b.count++
			clients[ip] = b
		}
		mu.Unlock()
		if !allowed {
			w.Header().Set("Retry-After", "60")
			httpError(w, http.StatusTooManyRequests, "check rate limit exceeded")
			return
		}
		next.ServeHTTP(w, r)
	})
}
