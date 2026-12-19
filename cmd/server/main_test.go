package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Sep121/check-host/internal/proto"
	"github.com/Sep121/check-host/internal/server/auth"
	"github.com/Sep121/check-host/internal/server/geo"
	"github.com/Sep121/check-host/internal/server/hub"
	"github.com/Sep121/check-host/internal/server/jobs"
	"github.com/Sep121/check-host/internal/server/quota"
	"github.com/Sep121/check-host/internal/server/store"
)

// fixture wires the check handler the way main() does, around a real store.
type fixture struct {
	st      *store.Store
	hub     *hub.Hub
	d       *jobs.Dispatcher
	q       *quota.Limiter
	am      *auth.Manager
	nodeSrv *httptest.Server
}

func newFixture(t *testing.T, free int) *fixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "main.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	gr := geo.New() // a loopback node resolves without any network access
	h := hub.New(st, gr)
	f := &fixture{st: st, hub: h, d: jobs.New(st, h, gr), q: quota.New(st, free, 500, 30*24*time.Hour)}
	f.am, err = auth.New(st, auth.Config{Quota: f.q})
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	f.nodeSrv = httptest.NewServer(http.HandlerFunc(h.HandleWS))
	t.Cleanup(f.nodeSrv.Close)
	return f
}

// connectNode brings a donated node online for the rest of the test. Without
// a node no check can start, so this is what makes checks succeed.
func (f *fixture) connectNode(t *testing.T) {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.nodeSrv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("node dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.WriteJSON(proto.Hello{Type: proto.TypeHello, OS: "linux", Arch: "arm64",
		Capabilities: []string{proto.ProbePing}}); err != nil {
		t.Fatalf("node hello: %v", err)
	}
	var welcome proto.Welcome
	if err := conn.ReadJSON(&welcome); err != nil || welcome.Type != proto.TypeWelcome {
		t.Fatalf("node welcome = %+v, %v", welcome, err)
	}
	// the hub answers a node first and lists it a moment later; until then no
	// check can pick it
	deadline := time.Now().Add(2 * time.Second)
	for f.hub.ConnectedCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.hub.ConnectedCount() == 0 {
		t.Fatal("the hub never listed the node")
	}
}

// check posts one check as a visitor behind the proxy.
func (f *fixture) check(t *testing.T, ip, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/check", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:5000"
	req.Header.Set("X-Forwarded-For", ip)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handleCheck(f.d, f.q, f.am)(w, req)
	return w
}

func decode(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatalf("decode %d response: %v", resp.StatusCode, err)
	}
	return m
}

func TestCheckStopsAtTheDailyLimit(t *testing.T) {
	f := newFixture(t, 2)
	f.connectNode(t)
	const ping = `{"probe":"ping","target":"1.1.1.1"}`

	for i, want := range []int{1, 0} {
		resp := f.check(t, "203.0.113.7", ping).Result()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("check %d: status %d, want 200: %v", i+1, resp.StatusCode, decode(t, resp)["error"])
		}
		if got := resp.Header.Get("X-Quota-Remaining"); got != itoa(want) {
			t.Fatalf("check %d: X-Quota-Remaining = %q, want %d", i+1, got, want)
		}
		body := decode(t, resp)
		if body["request_id"] == "" || body["quota"] == nil {
			t.Fatalf("check %d response = %v, want a request id and the quota", i+1, body)
		}
	}
	refused := f.check(t, "203.0.113.7", ping).Result()
	if refused.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third check: status %d, want 429", refused.StatusCode)
	}
	if refused.Header.Get("Retry-After") == "" {
		t.Fatal("a refused check must say when the allowance returns (Retry-After)")
	}
	body := decode(t, refused)
	if msg, _ := body["error"].(string); !strings.Contains(msg, "2 of 2 tests used from this address") {
		t.Fatalf("refusal message = %q", body["error"])
	}
	if q, _ := body["quota"].(map[string]any); q == nil || q["used"] != float64(2) || q["remaining"] != float64(0) {
		t.Fatalf("refusal quota = %v", body["quota"])
	}
	// another address has its own allowance
	if resp := f.check(t, "203.0.113.8", ping).Result(); resp.StatusCode != http.StatusOK {
		t.Fatalf("other address: status %d, want 200", resp.StatusCode)
	}
}

func TestRefusedChecksNeverCostATest(t *testing.T) {
	f := newFixture(t, 1)
	const ping = `{"probe":"ping","target":"1.1.1.1"}`

	// nothing can start without a node, and that must not consume the test
	if resp := f.check(t, "203.0.113.7", ping).Result(); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("without nodes: status %d, want 400", resp.StatusCode)
	}
	// a target the nodes refuse to probe
	if resp := f.check(t, "203.0.113.7", `{"probe":"ping","target":"192.168.1.1"}`).Result(); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("private target: status %d, want 400", resp.StatusCode)
	}
	f.connectNode(t)
	if resp := f.check(t, "203.0.113.7", ping).Result(); resp.StatusCode != http.StatusOK {
		t.Fatalf("first real check: status %d, want 200 (the earlier refusals must not count)", resp.StatusCode)
	}
	if resp := f.check(t, "203.0.113.7", ping).Result(); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second real check: status %d, want 429", resp.StatusCode)
	}
	// a refused check does not eat into the allowance either
	if resp := f.check(t, "203.0.113.7", ping).Result(); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third check: status %d, want 429", resp.StatusCode)
	}
	if used := f.st.QuotaUsed(time.Now().UTC().Format("20060102") + "|ip:203.0.113.7"); used != 1 {
		t.Fatalf("counter = %d, want exactly 1", used)
	}
}

func TestCheckHandlerInputRules(t *testing.T) {
	f := newFixture(t, 5)
	req := httptest.NewRequest(http.MethodGet, "/api/check", nil)
	w := httptest.NewRecorder()
	handleCheck(f.d, f.q, f.am)(w, req)
	if w.Result().StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d, want 405", w.Result().StatusCode)
	}
	if resp := f.check(t, "203.0.113.7", "not json").Result(); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad json: %d, want 400", resp.StatusCode)
	}
	big := `{"probe":"ping","target":"` + strings.Repeat("a", 9<<10) + `"}`
	if resp := f.check(t, "203.0.113.7", big).Result(); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized body: %d, want 400", resp.StatusCode)
	}
	if used := f.st.QuotaUsed(time.Now().UTC().Format("20060102") + "|ip:203.0.113.7"); used != 0 {
		t.Fatalf("malformed requests consumed %d tests", used)
	}
}

func TestAdminUserHandlers(t *testing.T) {
	f := newFixture(t, 5)
	old := *adminToken
	*adminToken = "t0k"
	t.Cleanup(func() { *adminToken = old })

	u := store.User{Key: "google:1", Provider: "google", Subject: "1", Name: "Ada", CreatedAt: time.Now()}
	if err := f.st.PutUser(u); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	call := func(method, path, body string, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("X-Admin-Token", token)
		}
		w := httptest.NewRecorder()
		switch path {
		case "/admin/api/users":
			handleAdminUsers(f.st)(w, req)
		case "/admin/api/orders":
			handleAdminOrders(f.st)(w, req)
		default:
			handleAdminUser(f.am)(w, req)
		}
		return w
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/admin/api/users", ""},
		{http.MethodPost, "/admin/api/user/google:1/plan", `{"days":30}`},
		{http.MethodGet, "/admin/api/orders", ""},
	} {
		if resp := call(c.method, c.path, c.body, "").Result(); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s without token: %d, want 401", c.method, c.path, resp.StatusCode)
		}
		if resp := call(c.method, c.path, c.body, "wrong").Result(); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s with a wrong token: %d, want 401", c.method, c.path, resp.StatusCode)
		}
	}

	resp := call(http.MethodPost, "/admin/api/user/google:1/plan", `{"days":30}`, "t0k").Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant: %d %v", resp.StatusCode, decode(t, resp))
	}
	granted := decode(t, resp)
	plan, _ := granted["plan"].(map[string]any)
	until, _ := time.Parse(time.RFC3339, plan["until"].(string))
	if d := time.Until(until); d < 29*24*time.Hour || d > 31*24*time.Hour {
		t.Fatalf("plan until %v, want about 30 days out", until)
	}

	resp = call(http.MethodGet, "/admin/api/orders", "", "t0k").Result()
	var orders []store.Order
	if err := json.NewDecoder(resp.Body).Decode(&orders); err != nil || len(orders) != 0 {
		t.Fatalf("orders = %+v, %v, want an empty list", orders, err)
	}

	resp = call(http.MethodGet, "/admin/api/users", "", "t0k").Result()
	var users []store.User
	if err := json.NewDecoder(resp.Body).Decode(&users); err != nil || len(users) != 1 || users[0].Name != "Ada" {
		t.Fatalf("users = %+v, %v", users, err)
	}
	for _, action := range []string{"ban", "unban"} {
		resp = call(http.MethodPost, "/admin/api/user/google:1/"+action, "", "t0k").Result()
		if got := decode(t, resp)["banned"]; got != (action == "ban") {
			t.Fatalf("%s: banned = %v", action, got)
		}
	}
	if resp = call(http.MethodPost, "/admin/api/user/google:9/plan", `{"days":30}`, "t0k").Result(); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown user: %d, want 404", resp.StatusCode)
	}
	if resp = call(http.MethodPost, "/admin/api/user/google:1/nope", "", "t0k").Result(); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown action: %d, want 400", resp.StatusCode)
	}
	if resp = call(http.MethodGet, "/admin/api/user/google:1/plan", "", "t0k").Result(); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET plan: %d, want 405", resp.StatusCode)
	}
	if resp = call(http.MethodPost, "/admin/api/user/google:1/plan", `{"days":0}`, "t0k").Result(); resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke: %d", resp.StatusCode)
	} else if plan, _ := decode(t, resp)["plan"].(map[string]any); plan["until"] != "0001-01-01T00:00:00Z" {
		t.Fatalf("plan after revoking = %v, want no end date", plan)
	}
}

func TestEnvInt(t *testing.T) {
	for _, c := range []struct {
		value string
		want  int
	}{{"", 7}, {"3", 3}, {" 0 ", 0}, {"junk", 7}, {"-4", 7}} {
		t.Setenv("CH_TEST_INT", c.value)
		if got := envInt("CH_TEST_INT", 7); got != c.want {
			t.Errorf("envInt(%q) = %d, want %d", c.value, got, c.want)
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
