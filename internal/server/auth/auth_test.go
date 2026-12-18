package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sinaspooler/check-host/internal/server/clientip"
	"github.com/sinaspooler/check-host/internal/server/quota"
	"github.com/sinaspooler/check-host/internal/server/store"
)

var base = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

// fakeIDP is a minimal OpenID Connect provider: a token endpoint that checks
// how it is called, and a key set. It signs whatever claims a test asks for.
type fakeIDP struct {
	srv   *httptest.Server
	key   *rsa.PrivateKey
	other *rsa.PrivateKey
	third *rsa.PrivateKey

	mu        sync.Mutex
	clientID  string
	secret    string
	basic     bool
	challenge string
	redirect  string
	iss       string
	nonce     string
	claims    map[string]any
	now       time.Time
	serveK3   bool
	tokenHits int
	jwksHits  int
}

// testKeys are generated once for the whole package: key generation is by far
// the slowest thing these tests do.
var testKeys struct {
	once    sync.Once
	a, b, c *rsa.PrivateKey
}

func newFakeIDP(t *testing.T) *fakeIDP {
	t.Helper()
	testKeys.once.Do(func() {
		for _, kp := range []**rsa.PrivateKey{&testKeys.a, &testKeys.b, &testKeys.c} {
			k, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				t.Fatalf("rsa key: %v", err)
			}
			*kp = k
		}
	})
	f := &fakeIDP{now: base, key: testKeys.a, other: testKeys.b, third: testKeys.c}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", f.token)
	mux.HandleFunc("/jwks", f.jwks)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// expect tells the fake what a correct token request looks like and which
// claim overrides the next identity token carries.
func (f *fakeIDP) expect(challenge, redirect, iss, clientID, secret string, basic bool, nonce string, claims map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.challenge, f.redirect, f.iss = challenge, redirect, iss
	f.clientID, f.secret, f.basic = clientID, secret, basic
	f.nonce, f.claims = nonce, claims
}

func (f *fakeIDP) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenHits++
	reject := func(e, d string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": e, "error_description": d})
	}
	switch {
	case r.Form.Get("grant_type") != "authorization_code":
		reject("unsupported_grant_type", "want authorization_code")
		return
	case r.Form.Get("code") != "c0de":
		reject("invalid_grant", "unknown code")
		return
	case r.Form.Get("redirect_uri") != f.redirect:
		reject("invalid_grant", "redirect_uri differs from the one the code was issued for")
		return
	case pkceChallenge(r.Form.Get("code_verifier")) != f.challenge:
		reject("invalid_grant", "PKCE verifier does not match the challenge")
		return
	}
	if f.basic {
		if user, pass, ok := r.BasicAuth(); !ok || user != f.clientID || pass != f.secret {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			reject("invalid_client", "Basic authentication with the client credentials is required")
			return
		}
	} else if r.Form.Get("client_id") != f.clientID || r.Form.Get("client_secret") != f.secret {
		reject("invalid_client", "client credentials belong in the body")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "at-test", "token_type": "Bearer", "expires_in": 3600,
		"id_token": signRS256(f.key, "k1", f.defaultClaims(), f.claims),
	})
}

// defaultClaims are what a well-behaved provider sends for user-1.
func (f *fakeIDP) defaultClaims() map[string]any {
	return map[string]any{
		"iss": f.iss, "aud": f.clientID, "sub": "user-1",
		"iat": f.now.Unix(), "exp": f.now.Add(time.Hour).Unix(),
		"nonce": f.nonce,
		"name":  "Ada Lovelace", "picture": "https://cdn.example.org/ada.png",
	}
}

// signRS256 builds an ID token: defaults overlaid with overrides (a nil
// override removes the claim).
func signRS256(key *rsa.PrivateKey, kid string, defaults, overrides map[string]any) string {
	claims := map[string]any{}
	for k, v := range defaults {
		claims[k] = v
	}
	for k, v := range overrides {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	return mintJWT(key, kid, "RS256", claims)
}

// mintJWT is a hand-built JWT, so tests can also produce broken ones.
func mintJWT(key *rsa.PrivateKey, kid, alg string, claims map[string]any) string {
	hdr, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid})
	payload, _ := json.Marshal(claims)
	in := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(payload)
	if key == nil {
		return in + "."
	}
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func jwk(kid string, key *rsa.PublicKey) map[string]string {
	return map[string]string{
		"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}
}

func (f *fakeIDP) jwks(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jwksHits++
	keys := []map[string]string{jwk("k1", &f.key.PublicKey), jwk("k2", &f.other.PublicKey)}
	if f.serveK3 {
		keys = append(keys, jwk("k3", &f.third.PublicKey))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
}

// ---- manager fixture ----

type fixture struct {
	st  *store.Store
	m   *Manager
	idp *fakeIDP
	now time.Time
}

func newFixture(t *testing.T, provider string) *fixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ips, err := clientip.New([]string{"127.0.0.1", "::1"})
	if err != nil {
		t.Fatalf("clientip: %v", err)
	}
	f := &fixture{st: st, idp: newFakeIDP(t), now: base}
	m, err := New(st, Config{
		BaseURL:    "https://check-host.test",
		Google:     Credentials{ClientID: "client-123", ClientSecret: "secret"},
		Telegram:   Credentials{ClientID: "123456789", ClientSecret: "tg-secret"},
		SessionTTL: time.Hour,
		PlanDays:   30,
		Quota:      quota.New(st, 5, 500),
		IPs:        ips,
		ProContact: "pay the site owner",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	f.m = m
	m.now = func() time.Time { return f.now }
	for _, c := range m.clients {
		c.now = m.now
	}
	p := m.providers[provider]
	p.AuthURL, p.TokenURL, p.JWKSURL = f.idp.srv.URL+"/auth", f.idp.srv.URL+"/token", f.idp.srv.URL+"/jwks"
	return f
}

func (f *fixture) tick(d time.Duration) {
	f.now = f.now.Add(d)
	f.idp.mu.Lock()
	f.idp.now = f.now
	f.idp.mu.Unlock()
}

// get builds a request as it arrives through the proxy on this machine.
func (f *fixture) get(path string, cookies ...*http.Cookie) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "https://check-host.test"+path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	req.RemoteAddr = "127.0.0.1:5000"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	req.Header.Set("User-Agent", "test-browser")
	return req
}

func cookieOf(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// start begins a sign-in and returns the redirect the browser would follow
// and the cookie it was given.
func (f *fixture) start(t *testing.T, provider string) (*url.URL, *http.Cookie) {
	t.Helper()
	w := httptest.NewRecorder()
	f.m.HandleAuth(w, f.get("/auth/"+provider+"/start"))
	resp := w.Result()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("start: status %d, want 302", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || loc.Host == "" {
		t.Fatalf("start: Location %q: %v", resp.Header.Get("Location"), err)
	}
	return loc, cookieOf(resp, cookieOAuth)
}

// arm tells the fake what a correct token request for this sign-in looks
// like, and which claim overrides the identity token carries.
func (f *fixture) arm(p *Provider, loc *url.URL, claims map[string]any) {
	f.idp.expect(loc.Query().Get("code_challenge"), loc.Query().Get("redirect_uri"), p.Issuers[0],
		p.ClientID, p.ClientSecret, p.BasicAuth, loc.Query().Get("nonce"), claims)
}

// login drives one complete sign-in and returns the callback's response
// together with a request that carries whatever cookies it set.
func (f *fixture) login(t *testing.T, provider string, claims map[string]any) (*http.Response, *http.Request) {
	t.Helper()
	loc, oauth := f.start(t, provider)
	f.arm(f.m.providers[provider], loc, claims)
	q := url.Values{"code": {"c0de"}, "state": {loc.Query().Get("state")}}
	w := httptest.NewRecorder()
	f.m.HandleAuth(w, f.get("/auth/"+provider+"/callback?"+q.Encode(), oauth))
	resp := w.Result()
	req := f.get("/api/me")
	for _, c := range resp.Cookies() {
		if c.MaxAge > 0 {
			req.AddCookie(c)
		}
	}
	return resp, req
}

func meOf(t *testing.T, m *Manager, req *http.Request) Me {
	t.Helper()
	w := httptest.NewRecorder()
	m.HandleMe(w, req)
	resp := w.Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me: status %d", resp.StatusCode)
	}
	var me Me
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil {
		t.Fatalf("me: decode: %v", err)
	}
	return me
}

func (f *fixture) users(t *testing.T) []store.User {
	t.Helper()
	all, err := f.st.AllUsers()
	if err != nil {
		t.Fatalf("AllUsers: %v", err)
	}
	return all
}

func TestAuthorizationRequestAndSession(t *testing.T) {
	for _, p := range []string{"google", "telegram"} {
		t.Run(p, func(t *testing.T) {
			f := newFixture(t, p)
			prov := f.m.providers[p]
			loc, oauth := f.start(t, p)
			q := loc.Query()
			if loc.Host != f.idp.srv.Listener.Addr().String() || loc.Path != "/auth" {
				t.Fatalf("redirected to %s, want the provider's authorization endpoint", loc)
			}
			if q.Get("response_type") != "code" || q.Get("client_id") != prov.ClientID ||
				q.Get("redirect_uri") != "https://check-host.test/auth/"+p+"/callback" ||
				q.Get("code_challenge_method") != "S256" || len(q.Get("state")) != 64 || len(q.Get("code_challenge")) != 43 {
				t.Fatalf("authorization request = %s", loc.RawQuery)
			}
			for _, scope := range prov.Scopes {
				if !strings.Contains(q.Get("scope"), scope) {
					t.Fatalf("scope %q missing from %q", scope, q.Get("scope"))
				}
			}
			if got := q.Get("nonce") != ""; got != prov.Nonce {
				t.Fatalf("nonce present = %v, want %v", got, prov.Nonce)
			}
			if oauth == nil || oauth.Value != q.Get("state") || oauth.Path != "/auth" || !oauth.HttpOnly ||
				!oauth.Secure || oauth.SameSite != http.SameSiteLaxMode || oauth.MaxAge != int(stateTTL.Seconds()) {
				t.Fatalf("sign-in cookie = %+v, want the state in a Secure HttpOnly Lax cookie scoped to /auth", oauth)
			}

			// the provider sends the browser back with its code and our state
			f.arm(prov, loc, nil)
			cb := url.Values{"code": {"c0de"}, "state": {q.Get("state")}}
			w := httptest.NewRecorder()
			f.m.HandleAuth(w, f.get("/auth/"+p+"/callback?"+cb.Encode(), oauth))
			resp := w.Result()
			if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
				t.Fatalf("callback: status %d -> %q, want 302 to /", resp.StatusCode, resp.Header.Get("Location"))
			}
			sess := cookieOf(resp, cookieSession)
			if sess == nil || len(sess.Value) != sessionTokenHex || !sess.HttpOnly || !sess.Secure ||
				sess.SameSite != http.SameSiteLaxMode || sess.Path != "/" || sess.MaxAge != 3600 {
				t.Fatalf("session cookie = %+v, want a 48-hex Secure HttpOnly Lax cookie for 1h", sess)
			}
			if c := cookieOf(resp, cookieOAuth); c == nil || c.MaxAge >= 0 {
				t.Fatal("the sign-in cookie must be expired on the way out")
			}
			users := f.users(t)
			if len(users) != 1 || users[0].Key != p+":user-1" || users[0].Name != "Ada Lovelace" ||
				users[0].Picture != "https://cdn.example.org/ada.png" || !users[0].LastSeen.Equal(base) {
				t.Fatalf("stored users = %+v, want one %s:user-1 named Ada Lovelace", users, p)
			}
			stored, err := f.st.GetSession(hashToken(sess.Value))
			if err != nil || stored.UserKey != users[0].Key || stored.IP != "203.0.113.7" || stored.UserAgent != "test-browser" ||
				!stored.ExpiresAt.Equal(base.Add(time.Hour)) {
				t.Fatalf("stored session = %+v, %v; want the hash of the cookie value, bound to the user", stored, err)
			}

			req := f.get("/api/me", sess)
			me := meOf(t, f.m, req)
			if !me.Authenticated || me.User == nil || me.User.Account != p+":user-1" || me.User.Provider != p ||
				me.User.Name != "Ada Lovelace" || me.Plan.Paid || !me.Login[p] {
				t.Fatalf("me after login = %+v", me)
			}
			if me.Quota.Limit != 5 || me.Quota.Used != 0 || me.Quota.Remaining != 5 || me.IP != "203.0.113.7" {
				t.Fatalf("me.quota = %+v, want 0 of 5 free", me.Quota)
			}
			if me.Limits != (MeLimits{Free: 5, Paid: 500, PlanDays: 30}) || me.ProContact != "pay the site owner" {
				t.Fatalf("me.limits/pro = %+v / %q", me.Limits, me.ProContact)
			}

			// a second sign-in of the same identity reuses the account, and the
			// provider's keys are fetched once and then reused
			if resp, _ := f.login(t, p, nil); resp.StatusCode != http.StatusFound {
				t.Fatalf("second login: %d", resp.StatusCode)
			}
			if len(f.users(t)) != 1 {
				t.Fatalf("users = %+v, want the same account reused", f.users(t))
			}
			f.idp.mu.Lock()
			defer f.idp.mu.Unlock()
			if f.idp.tokenHits != 2 || f.idp.jwksHits != 1 {
				t.Fatalf("provider saw %d token and %d key requests, want 2 and 1", f.idp.tokenHits, f.idp.jwksHits)
			}
		})
	}
}

func TestProfileClaimsAreStoredSafely(t *testing.T) {
	g := newFixture(t, "google")
	if resp, _ := g.login(t, "google", map[string]any{"email": "ada@example.org", "email_verified": true}); resp.StatusCode != http.StatusFound {
		t.Fatalf("google callback: %d", resp.StatusCode)
	}
	if resp, _ := g.login(t, "google", map[string]any{"email": "unconfirmed@example.org", "email_verified": false}); resp.StatusCode != http.StatusFound {
		t.Fatalf("google callback: %d", resp.StatusCode)
	}
	if users := g.users(t); len(users) != 1 || users[0].Email != "ada@example.org" {
		t.Fatalf("users = %+v, want one account keeping only the verified email", users)
	}

	tg := newFixture(t, "telegram")
	// Telegram's tokens carry no email; and an unverified one is never stored.
	claims := map[string]any{
		"name": strings.Repeat("n", 300), "preferred_username": "ada", "picture": "javascript:alert(1)",
		"email": "unconfirmed@example.org", "email_verified": false,
	}
	if resp, _ := tg.login(t, "telegram", claims); resp.StatusCode != http.StatusFound {
		t.Fatalf("telegram callback: %d", resp.StatusCode)
	}
	if users := tg.users(t); len(users) != 1 || users[0].Email != "" || users[0].Username != "ada" ||
		users[0].Picture != "" || len(users[0].Name) != 200 {
		t.Fatalf("users = %+v, want the username kept, a non-http picture dropped, no email, the name capped", users)
	}
}

func TestAudienceForms(t *testing.T) {
	for _, c := range []struct {
		name   string
		aud    any
		accept bool
	}{
		{"plain string", "123456789", true},
		{"number", json.Number("123456789"), true},
		{"list naming us", []any{"someone-else", "123456789"}, true},
		{"list without us", []any{"someone-else", "another"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, "telegram")
			f.m.providers["telegram"].ClientID = "123456789"
			resp, _ := f.login(t, "telegram", map[string]any{"aud": c.aud})
			if got := resp.StatusCode == http.StatusFound; got != c.accept {
				t.Fatalf("callback status %d, accepted = %v, want %v", resp.StatusCode, got, c.accept)
			}
		})
	}
}

func TestCallbackRefusesForgedOrReplayedState(t *testing.T) {
	f := newFixture(t, "google")
	loc, oauth := f.start(t, "google")
	state := loc.Query().Get("state")
	cbURL := func(values url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f.m.HandleAuth(w, f.get("/auth/google/callback?"+values.Encode(), cookies...))
		return w
	}
	good := url.Values{"code": {"c0de"}, "state": {state}}
	f.arm(f.m.providers["google"], loc, nil)
	foreign := &http.Cookie{Name: cookieOAuth, Value: strings.Repeat("ab", 32)}
	for _, c := range []struct {
		name string
		q    url.Values
		ck   []*http.Cookie
	}{
		{"no sign-in cookie", good, nil},
		{"another browser's cookie", good, []*http.Cookie{foreign}},
		{"another state in the query", url.Values{"code": {"c0de"}, "state": {strings.Repeat("cd", 32)}}, []*http.Cookie{oauth}},
		{"missing state", url.Values{"code": {"c0de"}}, []*http.Cookie{oauth}},
		{"missing code", url.Values{"state": {state}}, []*http.Cookie{oauth}},
		{"the provider reported an error", url.Values{"error": {"access_denied"}, "state": {state}}, []*http.Cookie{oauth}},
		{"a state that was never started", url.Values{"code": {"c0de"}, "state": {strings.Repeat("ef", 32)}}, []*http.Cookie{{Name: cookieOAuth, Value: strings.Repeat("ef", 32)}}},
	} {
		if resp := cbURL(c.q, c.ck...).Result(); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", c.name, resp.StatusCode)
		}
	}
	f.idp.mu.Lock()
	hits := f.idp.tokenHits
	f.idp.mu.Unlock()
	if hits != 0 {
		t.Fatalf("the provider's token endpoint was called %d times for refused callbacks", hits)
	}
	if resp := cbURL(good, oauth).Result(); resp.StatusCode != http.StatusFound {
		t.Fatalf("first use of the state: %d, want 302", resp.StatusCode)
	}
	if resp := cbURL(good, oauth).Result(); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("replayed state: %d, want 400", resp.StatusCode)
	}
	if len(f.users(t)) != 1 {
		t.Fatalf("users = %+v, want exactly one account", f.users(t))
	}
}

func TestCallbackRefusesUntrustedIdentityTokens(t *testing.T) {
	ours := func(f *fakeIDP, extra map[string]any) string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return signRS256(f.key, "k1", f.defaultClaims(), extra)
	}
	plain := func(key *rsa.PrivateKey, kid, alg string) func(f *fakeIDP) string {
		return func(f *fakeIDP) string {
			return mintJWT(key, kid, alg, map[string]any{
				"iss": "https://accounts.google.com", "aud": "client-123", "sub": "user-1",
				"exp": f.now.Add(time.Hour).Unix(),
			})
		}
	}
	for _, c := range []struct {
		name string
		mint func(f *fakeIDP) string
	}{
		{"another issuer", func(f *fakeIDP) string { return ours(f, map[string]any{"iss": "https://evil.example.org"}) }},
		{"another audience", func(f *fakeIDP) string { return ours(f, map[string]any{"aud": "someone-elses-client"}) }},
		{"expired", func(f *fakeIDP) string { return ours(f, map[string]any{"exp": base.Add(-time.Hour).Unix()}) }},
		{"issued in the future", func(f *fakeIDP) string { return ours(f, map[string]any{"iat": base.Add(time.Hour).Unix()}) }},
		{"no subject", func(f *fakeIDP) string { return ours(f, map[string]any{"sub": nil}) }},
		{"no expiry", func(f *fakeIDP) string { return ours(f, map[string]any{"exp": nil}) }},
		{"another nonce", func(f *fakeIDP) string { return ours(f, map[string]any{"nonce": "not-the-one-we-sent"}) }},
		{"no nonce", func(f *fakeIDP) string { return ours(f, map[string]any{"nonce": nil}) }},
		{"numeric expiry that is not a number", func(f *fakeIDP) string { return ours(f, map[string]any{"exp": "soon"}) }},
		{"key of another provider", func(f *fakeIDP) string { return plain(f.other, "k2", "RS256")(f) }},
		{"unknown key", func(f *fakeIDP) string { return plain(f.key, "k9", "RS256")(f) }},
		{"unsigned token", plain(nil, "k1", "none")},
		{"garbage", func(*fakeIDP) string { return "not.a.token" }},
		{"two parts", func(f *fakeIDP) string {
			s := plain(f.key, "k1", "RS256")(f)
			return s[:strings.LastIndex(s, ".")]
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, "google")
			token := c.mint(f.idp)
			// the fake hands out the prepared token whatever it is asked
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"id_token": token})
			}))
			defer srv.Close()
			f.m.providers["google"].TokenURL = srv.URL
			loc, oauth := f.start(t, "google")
			w := httptest.NewRecorder()
			f.m.HandleAuth(w, f.get("/auth/google/callback?"+url.Values{"code": {"c0de"}, "state": {loc.Query().Get("state")}}.Encode(), oauth))
			if got := w.Result().StatusCode; got != http.StatusBadGateway {
				t.Fatalf("callback: status %d, want 502", got)
			}
			if users := f.users(t); len(users) != 0 {
				t.Fatalf("users = %+v, want none created", users)
			}
			if body := w.Body.String(); strings.Contains(body, "nonce") || strings.Contains(body, "signature") {
				t.Fatalf("the error page leaks token details: %q", body)
			}
		})
	}
}

func TestCallbackRefusesATamperedToken(t *testing.T) {
	f := newFixture(t, "google")
	loc, oauth := f.start(t, "google")
	// a real token whose payload is swapped for another identity, keeping the signature
	f.idp.mu.Lock()
	token := signRS256(f.idp.key, "k1", f.idp.defaultClaims(), nil)
	f.idp.mu.Unlock()
	parts := strings.Split(token, ".")
	evil, _ := json.Marshal(map[string]any{"iss": "https://accounts.google.com", "aud": "client-123", "sub": "victim"})
	parts[1] = base64.RawURLEncoding.EncodeToString(evil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": strings.Join(parts, ".")})
	}))
	defer srv.Close()
	f.m.providers["google"].TokenURL = srv.URL
	w := httptest.NewRecorder()
	f.m.HandleAuth(w, f.get("/auth/google/callback?"+url.Values{"code": {"c0de"}, "state": {loc.Query().Get("state")}}.Encode(), oauth))
	if got := w.Result().StatusCode; got != http.StatusBadGateway {
		t.Fatalf("callback: %d, want 502", got)
	}
	if users := f.users(t); len(users) != 0 {
		t.Fatalf("users = %+v, want none", users)
	}
}

func TestPKCEVerifierMustMatchTheChallenge(t *testing.T) {
	f := newFixture(t, "google")
	loc, oauth := f.start(t, "google")
	state := loc.Query().Get("state")
	f.arm(f.m.providers["google"], loc, nil)
	// someone swaps the stored verifier for one the challenge was not made from
	stored, err := f.st.TakeOAuthState(state, f.now)
	if err != nil {
		t.Fatalf("take state: %v", err)
	}
	stored.Verifier = strings.Repeat("x", 43)
	if err := f.st.PutOAuthState(stored); err != nil {
		t.Fatalf("put state: %v", err)
	}
	w := httptest.NewRecorder()
	f.m.HandleAuth(w, f.get("/auth/google/callback?"+url.Values{"code": {"c0de"}, "state": {state}}.Encode(), oauth))
	if got := w.Result().StatusCode; got != http.StatusBadGateway {
		t.Fatalf("callback with a wrong verifier: %d, want 502", got)
	}
	if len(f.users(t)) != 0 {
		t.Fatal("no account may be created when the provider rejects the code")
	}
}

func TestLogoutEndsOnlyTheCallingSession(t *testing.T) {
	f := newFixture(t, "google")
	_, ada := f.login(t, "google", nil)
	_, bob := f.login(t, "google", map[string]any{"sub": "user-2"})
	do := func(req *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f.m.HandleAuth(w, req)
		return w
	}
	if resp := do(f.get("/auth/logout")).Result(); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET logout: %d, want 405", resp.StatusCode)
	}
	for _, c := range []struct {
		site string
		want int
	}{{"cross-site", http.StatusForbidden}, {"same-site", http.StatusForbidden}} {
		req := f.get("/auth/logout")
		req.Method = http.MethodPost
		req.Header.Set("Sec-Fetch-Site", c.site)
		if resp := do(req).Result(); resp.StatusCode != c.want {
			t.Fatalf("%s logout: %d, want %d", c.site, resp.StatusCode, c.want)
		}
	}
	var adaSession *http.Cookie
	for _, c := range ada.Cookies() {
		if c.Name == cookieSession {
			adaSession = c
		}
	}
	out := f.get("/auth/logout", adaSession)
	out.Method = http.MethodPost
	out.Header.Set("Sec-Fetch-Site", "same-origin")
	resp := do(out).Result()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout: %d, want 204", resp.StatusCode)
	}
	if c := cookieOf(resp, cookieSession); c == nil || c.MaxAge >= 0 {
		t.Fatal("the session cookie must be expired on logout")
	}
	ada.Method = http.MethodGet
	if me := meOf(t, f.m, ada); me.Authenticated {
		t.Fatal("still signed in after logout")
	}
	if me := meOf(t, f.m, bob); !me.Authenticated || me.User.Account != "google:user-2" {
		t.Fatalf("the other user's session = %+v, want untouched", me)
	}
	if len(f.users(t)) != 2 {
		t.Fatalf("users = %+v, want both accounts kept", f.users(t))
	}
}

func TestSessionRules(t *testing.T) {
	f := newFixture(t, "google")
	_, req := f.login(t, "google", nil)
	if me := meOf(t, f.m, req); !me.Authenticated {
		t.Fatal("not signed in right after login")
	}
	f.tick(2 * time.Hour)
	if me := meOf(t, f.m, req); me.Authenticated {
		t.Fatal("still signed in after the session expired")
	}

	_, req = f.login(t, "google", nil)
	const key = "google:user-1"
	if _, err := f.m.SetBanned(key, true); err != nil {
		t.Fatalf("ban: %v", err)
	}
	if me := meOf(t, f.m, req); me.Authenticated {
		t.Fatal("a suspended account must not be signed in")
	}
	if resp, _ := f.login(t, "google", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("login of a suspended account: %d, want 403", resp.StatusCode)
	}
	if _, err := f.m.SetBanned(key, false); err != nil {
		t.Fatalf("unban: %v", err)
	}
	if resp, _ := f.login(t, "google", nil); resp.StatusCode != http.StatusFound {
		t.Fatalf("login after unbanning: %d, want 302", resp.StatusCode)
	}
	if _, err := f.m.SetBanned("google:nobody", true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ban unknown user: err = %v, want ErrNotFound", err)
	}
}

func TestIdentifyCountsAnonymousPerAddressAndPaidPerAccount(t *testing.T) {
	f := newFixture(t, "telegram")
	anon := f.m.Identify(f.get("/api/me"))
	if anon.SignedIn || anon.Subject != "ip:203.0.113.7" || anon.Limit != 5 || anon.IP != "203.0.113.7" {
		t.Fatalf("anonymous identity = %+v", anon)
	}
	direct := f.get("/api/me")
	direct.RemoteAddr = "198.51.100.4:4000" // not the proxy: the header is only a client's claim
	if id := f.m.Identify(direct); id.Subject != "ip:198.51.100.4" {
		t.Fatalf("identity from an untrusted peer = %+v, want the peer address", id)
	}
	odd := f.get("/api/me", &http.Cookie{Name: cookieSession, Value: "short"})
	if id := f.m.Identify(odd); id.SignedIn {
		t.Fatal("a malformed session cookie signed someone in")
	}

	_, req := f.login(t, "telegram", nil)
	if id := f.m.Identify(req); !id.SignedIn || id.Subject != "user:telegram:user-1" || id.Limit != 5 || id.Paid {
		t.Fatalf("signed-in identity = %+v", id)
	}
	u, err := f.m.GrantPlan("telegram:user-1", 30)
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if !u.PlanUntil.Equal(f.now.Add(30 * 24 * time.Hour)) {
		t.Fatalf("plan until %v", u.PlanUntil)
	}
	if id := f.m.Identify(req); !id.Paid || id.Limit != 500 {
		t.Fatalf("paid identity = %+v", id)
	}
	if me := meOf(t, f.m, req); !me.Plan.Paid || !me.Plan.Until.Equal(base.Add(30*24*time.Hour)) {
		t.Fatalf("me.plan = %+v", me.Plan)
	}
	// a second payment extends from the current end, not from today
	f.tick(10 * 24 * time.Hour)
	if u, _ = f.m.GrantPlan("telegram:user-1", 30); !u.PlanUntil.Equal(base.Add(60 * 24 * time.Hour)) {
		t.Fatalf("extended plan until %v, want 60 days after the first payment", u.PlanUntil)
	}
	if u, _ = f.m.GrantPlan("telegram:user-1", 0); u.HasPlan(f.now) {
		t.Fatal("a grant of 0 days must take the plan away")
	}
	if _, err := f.m.GrantPlan("telegram:nobody", 30); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("grant to an unknown user: err = %v, want ErrNotFound", err)
	}
}

func TestCleanupKeepsWhatIsStillValid(t *testing.T) {
	f := newFixture(t, "google")
	_, live := f.login(t, "google", nil)
	if err := f.st.PutSession(store.Session{TokenHash: "old", UserKey: "google:user-1", ExpiresAt: f.now.Add(-time.Minute)}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := f.st.PutOAuthState(store.OAuthState{State: "stale", Provider: "google", ExpiresAt: f.now.Add(-time.Minute)}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for _, day := range []string{"20261216", "20261217", "20261218"} {
		if _, err := f.st.QuotaReserve(day+"|ip:203.0.113.7", 9); err != nil {
			t.Fatalf("seed quota: %v", err)
		}
	}
	if err := f.m.Cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if n, _ := f.st.DeleteExpiredSessions(f.now); n != 0 {
		t.Fatalf("%d expired sessions left", n)
	}
	if n, _ := f.st.DeleteExpiredOAuthStates(f.now); n != 0 {
		t.Fatalf("%d expired sign-in attempts left after cleanup, want 0", n)
	}
	if got := f.st.QuotaUsed("20261216|ip:203.0.113.7"); got != 0 {
		t.Fatalf("counter of two days ago = %d, want removed", got)
	}
	for _, k := range []string{"20261217|ip:203.0.113.7", "20261218|ip:203.0.113.7"} {
		if got := f.st.QuotaUsed(k); got != 1 {
			t.Fatalf("%s = %d, want kept", k, got)
		}
	}
	if me := meOf(t, f.m, live); !me.Authenticated {
		t.Fatal("cleanup ended a valid session")
	}
}

func TestNewWithoutBaseURLOrCredentialsKeepsLoginsOff(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m, err := New(st, Config{})
	if err != nil {
		t.Fatalf("New without base URL: %v", err)
	}
	if len(m.providers) != 0 {
		t.Fatalf("providers = %v without a base URL, want none", m.providers)
	}
	w := httptest.NewRecorder()
	m.HandleAuth(w, httptest.NewRequest(http.MethodGet, "/auth/google/start", nil))
	if w.Result().StatusCode != http.StatusNotFound {
		t.Fatal("a login must be a 404 while the provider is off")
	}
	for _, path := range []string{"/auth/nope/start", "/auth/google/other", "/auth/"} {
		w := httptest.NewRecorder()
		m.HandleAuth(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Result().StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, w.Result().StatusCode)
		}
	}
	if me := m.Me(m.Identify(httptest.NewRequest(http.MethodGet, "/", nil))); me.Login["google"] || me.Login["telegram"] || me.Authenticated {
		t.Fatalf("me with logins off = %+v", me)
	}
	for _, bad := range []string{"check-host.test", "https://check-host.test/some/path", "https://user@check-host.test", "ftp://check-host.test"} {
		if _, err := New(st, Config{BaseURL: bad}); err == nil {
			t.Errorf("New accepted base URL %q", bad)
		}
	}
	// one credential alone is not a configured provider
	half, err := New(st, Config{BaseURL: "https://check-host.test", Google: Credentials{ClientID: "id-only"}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if len(half.providers) != 0 {
		t.Fatalf("providers = %v, want none while a secret is missing", half.providers)
	}
}

func TestUnknownKeyTriggersAKeyRefresh(t *testing.T) {
	f := newFakeIDP(t)
	c := newOIDCClient(Google("client-123", "secret"))
	now := base
	c.now = func() time.Time { return now }
	c.p.JWKSURL = f.srv.URL + "/jwks"
	ctx := context.Background()
	good := map[string]any{"iss": "https://accounts.google.com", "aud": "client-123", "sub": "user-1", "exp": now.Add(time.Hour).Unix(), "nonce": "n-1"}
	verify := func(token string) error {
		_, err := c.verifyIDToken(ctx, token, "n-1", now)
		return err
	}

	if err := verify(signRS256(f.key, "k1", good, nil)); err != nil {
		t.Fatalf("token signed with a known key: %v", err)
	}
	// the provider rotated to a key the cache has not seen
	rotated := signRS256(f.third, "k3", good, nil)
	if err := verify(rotated); err == nil {
		t.Fatal("a token signed by an unknown key was accepted before the key was published")
	}
	f.mu.Lock()
	f.serveK3 = true
	f.mu.Unlock()
	now = now.Add(2 * time.Minute) // past the refresh throttle
	if err := verify(rotated); err != nil {
		t.Fatalf("after the provider published the new key: %v", err)
	}
	if err := verify(rotated); err != nil {
		t.Fatalf("same token again (served from the cache): %v", err)
	}
}

func TestExchangeSurfacesProviderErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client","error_description":"bad secret"}`))
	}))
	defer srv.Close()
	c := newOIDCClient(Google("id", "secret"))
	c.p.TokenURL = srv.URL
	_, err := c.exchange(context.Background(), "code", strings.Repeat("v", 43), "https://check-host.test/auth/google/callback")
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "invalid_client: bad secret") {
		t.Fatalf("exchange against a refusing provider: err = %v", err)
	}
}

func TestVerifierAndChallengeFollowRFC7636(t *testing.T) {
	// the test vector of RFC 7636 appendix B
	const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	if got := pkceChallenge(verifier); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge of the RFC vector = %q", got)
	}
	for i := 0; i < 20; i++ {
		if v, err := newVerifier(); err != nil || len(v) != 43 {
			t.Fatalf("verifier = %q, %v; want 43 characters", v, err)
		}
	}
	a, _ := randomHex(32)
	b, _ := randomHex(32)
	if len(a) != 64 || a == b {
		t.Fatalf("states %q and %q", a, b)
	}
}
