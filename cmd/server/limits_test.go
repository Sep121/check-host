package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeRequest(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		code       int
	}{
		{"valid", `{"target":"example.com"}`, 200},
		{"trailing", `{} {}`, 400},
		{"malformed", `{`, 400},
		{"large", `{"target":"` + strings.Repeat("a", maxRequestBody) + `"}`, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/api/check", strings.NewReader(tc.body))
			var dst map[string]any
			ok := decodeRequest(w, r, &dst)
			if w.Code != tc.code || ok != (tc.code == 200) {
				t.Fatalf("ok=%v code=%d", ok, w.Code)
			}
		})
	}
}

func TestLimitChecks(t *testing.T) {
	h := limitChecks(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for i := 0; i < 11; i++ {
		r := httptest.NewRequest("POST", "/api/check", nil)
		r.RemoteAddr = "192.0.2.1:1234"
		r.Header.Set("X-Forwarded-For", strings.Repeat("a", i))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		want := 204
		if i == 10 {
			want = 429
		}
		if w.Code != want {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	for _, path := range []string{"/ws/node", "/api/check/abc"} {
		r := httptest.NewRequest("GET", path, nil)
		r.RemoteAddr = "192.0.2.1:1234"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatalf("%s limited", path)
		}
	}
}

func TestAdminHeaderOnly(t *testing.T) {
	old := *adminToken
	*adminToken = "secret"
	defer func() { *adminToken = old }()
	r := httptest.NewRequest("GET", "/admin/api/nodes?token=secret", nil)
	if adminOK(r) {
		t.Fatal("query token accepted")
	}
	r.Header.Set("X-Admin-Token", "secret")
	if !adminOK(r) {
		t.Fatal("header token rejected")
	}
}
