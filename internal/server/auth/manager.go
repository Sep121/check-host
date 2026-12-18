package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/sinaspooler/check-host/internal/server/clientip"
	"github.com/sinaspooler/check-host/internal/server/quota"
	"github.com/sinaspooler/check-host/internal/server/store"
)

const (
	cookieSession = "ch_session"
	cookieOAuth   = "ch_oauth"

	defaultSessionTTL = 30 * 24 * time.Hour
	// stateTTL is how long a sign-in may take between start and callback.
	stateTTL = 10 * time.Minute
	// sessionTokenHex is the length of a session token (24 random bytes).
	sessionTokenHex = 48
)

// Credentials are one provider's OAuth client settings.
type Credentials struct {
	ClientID     string
	ClientSecret string
}

// Config configures the login manager. Without a BaseURL no login can be
// started, and a provider stays off until both of its credentials are set.
type Config struct {
	BaseURL    string // public origin of the site, e.g. https://check-host.cv
	Google     Credentials
	Telegram   Credentials
	SessionTTL time.Duration // zero = 30 days
	PlanDays   int           // days one payment adds (shown to the user)
	// Quota and IPs decide what a request is counted on.
	Quota *quota.Limiter
	IPs   *clientip.Resolver
	// ProContact tells unpaid users how to upgrade; it is shown in the UI.
	ProContact string
}

// Manager owns accounts, sessions and the sign-in flow.
type Manager struct {
	st         *store.Store
	baseURL    string
	secure     bool
	sessionTTL time.Duration
	planDays   int
	proContact string
	providers  map[string]*Provider
	clients    map[string]*oidcClient
	q          *quota.Limiter
	ips        *clientip.Resolver
	now        func() time.Time
}

// New wires the manager to the store. It fails only on a malformed BaseURL.
func New(st *store.Store, cfg Config) (*Manager, error) {
	ips, err := clientip.New(nil)
	if err != nil {
		return nil, err
	}
	if cfg.IPs != nil {
		ips = cfg.IPs
	}
	if cfg.Quota == nil {
		cfg.Quota = quota.New(st, 0, 0)
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	m := &Manager{
		st:         st,
		baseURL:    base,
		sessionTTL: cfg.SessionTTL,
		planDays:   cfg.PlanDays,
		proContact: strings.TrimSpace(cfg.ProContact),
		providers:  map[string]*Provider{},
		clients:    map[string]*oidcClient{},
		q:          cfg.Quota,
		ips:        ips,
		now:        time.Now,
	}
	if m.sessionTTL <= 0 {
		m.sessionTTL = defaultSessionTTL
	}
	if base == "" {
		return m, nil
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" ||
		u.RawQuery != "" || u.User != nil {
		return nil, fmt.Errorf("auth: base URL %q is not an origin like https://example.org", cfg.BaseURL)
	}
	m.secure = u.Scheme == "https"
	for _, p := range []*Provider{Google(cfg.Google.ClientID, cfg.Google.ClientSecret),
		Telegram(cfg.Telegram.ClientID, cfg.Telegram.ClientSecret)} {
		if p.enabled() {
			m.providers[p.Name] = p
			m.clients[p.Name] = newOIDCClient(p)
		}
	}
	return m, nil
}

// Identity is who a request acts as, and the allowance that applies to it.
type Identity struct {
	IP       string     // visitor address as the proxy reported it
	User     store.User // set when SignedIn
	SignedIn bool
	Paid     bool
	Subject  string // what the daily counter is kept on
	Limit    int    // daily limit; 0 or less = no limit
}

// Identify resolves a request's identity. An unknown, expired or suspended
// session simply means "anonymous": nothing here fails.
func (m *Manager) Identify(r *http.Request) Identity {
	now := m.now()
	id := Identity{IP: m.ips.From(r)}
	if u, ok := m.session(r, now); ok {
		id.User, id.SignedIn, id.Paid = u, true, u.HasPlan(now)
		id.Subject, id.Limit = "user:"+u.Key, m.q.LimitFor(id.Paid)
		return id
	}
	id.Subject, id.Limit = clientip.Key(id.IP), m.q.LimitFor(false)
	return id
}

// session loads the signed-in user behind a request, if the session is valid.
func (m *Manager) session(r *http.Request, now time.Time) (store.User, bool) {
	ck, err := r.Cookie(cookieSession)
	if err != nil || len(ck.Value) != sessionTokenHex {
		return store.User{}, false
	}
	x, err := m.st.GetSession(hashToken(ck.Value))
	if err != nil {
		return store.User{}, false
	}
	u, err := m.st.GetUser(x.UserKey)
	if err != nil || u.Banned || !x.ExpiresAt.After(now) {
		_ = m.st.DeleteSession(x.TokenHash)
		return store.User{}, false
	}
	return u, true
}

// ---- HTTP ----

// HandleAuth serves /auth/{provider}/start, /auth/{provider}/callback and
// /auth/logout (register it under "/auth/").
func (m *Manager) HandleAuth(w http.ResponseWriter, r *http.Request) {
	provider, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/auth/"), "/")
	switch {
	case action == "start" && m.providers[provider].enabled():
		m.start(w, r, m.providers[provider])
	case action == "callback" && m.providers[provider].enabled():
		m.callback(w, r, m.providers[provider])
	case provider == "logout" && action == "":
		m.logout(w, r)
	default:
		http.NotFound(w, r)
	}
}

// start begins a sign-in: it records the attempt, ties it to this browser and
// sends the browser to the provider.
func (m *Manager) start(w http.ResponseWriter, r *http.Request, p *Provider) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	state, err := randomHex(32)
	if err != nil {
		m.authError(w, http.StatusInternalServerError, "The login could not be started. Please try again.")
		return
	}
	verifier, err := newVerifier()
	if err != nil {
		m.authError(w, http.StatusInternalServerError, "The login could not be started. Please try again.")
		return
	}
	nonce, _ := randomHex(16)
	now := m.now()
	attempt := store.OAuthState{
		State:     state,
		Provider:  p.Name,
		Verifier:  verifier,
		Nonce:     nonce,
		Redirect:  m.baseURL + "/auth/" + p.Name + "/callback",
		CreatedAt: now,
		ExpiresAt: now.Add(stateTTL),
	}
	if err := m.st.PutOAuthState(attempt); err != nil {
		log.Printf("auth: %s: cannot record login attempt: %v", p.Name, err)
		m.authError(w, http.StatusInternalServerError, "The login could not be started. Please try again.")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieOAuth,
		Value:    state,
		Path:     "/auth",
		MaxAge:   int(stateTTL.Seconds()),
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, m.clients[p.Name].authCodeURL(state, verifier, attempt.Redirect, nonce), http.StatusFound)
}

// callback finishes a sign-in the provider sent the browser back from.
func (m *Manager) callback(w http.ResponseWriter, r *http.Request, p *Provider) {
	q := r.URL.Query()
	if q.Get("error") != "" {
		log.Printf("auth: %s: provider returned an error: %s", p.Name, truncate(q.Get("error"), 120))
		m.authError(w, http.StatusBadRequest, "The login was not completed. Please try again.")
		return
	}
	state, code := q.Get("state"), q.Get("code")
	if code == "" || !m.stateMatches(r, state) {
		m.authError(w, http.StatusBadRequest, "This login link has expired or was already used. Please start again.")
		return
	}
	attempt, err := m.st.TakeOAuthState(state, m.now()) // single use
	if err != nil || attempt.Provider != p.Name {
		m.authError(w, http.StatusBadRequest, "This login link has expired or was already used. Please start again.")
		return
	}
	m.expireCookie(w, cookieOAuth, "/auth")

	idToken, err := m.clients[p.Name].exchange(r.Context(), code, attempt.Verifier, attempt.Redirect)
	if err != nil {
		log.Printf("auth: %s: code exchange failed: %v", p.Name, err)
		m.authError(w, http.StatusBadGateway, "The login provider did not confirm the login. Please try again.")
		return
	}
	claims, err := m.clients[p.Name].verifyIDToken(r.Context(), idToken, attempt.Nonce, m.now())
	if err != nil {
		log.Printf("auth: %s: %v", p.Name, err)
		m.authError(w, http.StatusBadGateway, "The login provider did not confirm the login. Please try again.")
		return
	}
	u, err := m.upsertUser(p, claims)
	if err != nil {
		log.Printf("auth: %s: cannot save user: %v", p.Name, err)
		m.authError(w, http.StatusInternalServerError, "The login could not be saved. Please try again.")
		return
	}
	if u.Banned {
		log.Printf("auth: %s login refused for suspended user %s", p.Name, u.Key)
		m.authError(w, http.StatusForbidden, "This account is suspended.")
		return
	}
	if err := m.openSession(w, r, u); err != nil {
		log.Printf("auth: cannot open session for %s: %v", u.Key, err)
		m.authError(w, http.StatusInternalServerError, "The login could not be saved. Please try again.")
		return
	}
	log.Printf("auth: %s login ok for user %s", p.Name, u.Key)
	http.Redirect(w, r, "/", http.StatusFound)
}

// stateMatches requires the browser to present the state it was given when
// the login started. Without it an attacker could push a login of their own
// making through a victim's browser; the single-use store entry and PKCE
// cover the other direction.
func (m *Manager) stateMatches(r *http.Request, state string) bool {
	ck, err := r.Cookie(cookieOAuth)
	return err == nil && state != "" && subtle.ConstantTimeCompare([]byte(ck.Value), []byte(state)) == 1
}

// logout ends the current session. POST only: the session cookie is
// SameSite=Lax, so browsers do not attach it to cross-site POSTs, and the
// Fetch Metadata header is checked on top of that.
func (m *Manager) logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		http.Error(w, "cross-site request refused", http.StatusForbidden)
		return
	}
	if ck, err := r.Cookie(cookieSession); err == nil {
		_ = m.st.DeleteSession(hashToken(ck.Value))
	}
	m.expireCookie(w, cookieSession, "/")
	w.WriteHeader(http.StatusNoContent)
}

// Me is the payload of GET /api/me: who is signed in, what the plan allows,
// and which logins the site offers.
type Me struct {
	Authenticated bool            `json:"authenticated"`
	User          *MeUser         `json:"user,omitempty"`
	Plan          MePlan          `json:"plan"`
	Quota         quota.Status    `json:"quota"`
	IP            string          `json:"ip"`
	Login         map[string]bool `json:"login"`
	Limits        MeLimits        `json:"limits"`
	ProContact    string          `json:"pro_contact,omitempty"`
}

// MeUser is what a signed-in visitor is shown about themselves. Account is
// the reference to quote when paying for a plan by hand.
type MeUser struct {
	Account  string `json:"account"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Email    string `json:"email,omitempty"`
	Username string `json:"username,omitempty"`
	Picture  string `json:"picture,omitempty"`
}

// MePlan is the state of the user's paid plan.
type MePlan struct {
	Paid  bool      `json:"paid"`
	Until time.Time `json:"until"`
}

// MeLimits are the site's daily limits, for the messages in the UI.
type MeLimits struct {
	Free     int `json:"free"`
	Paid     int `json:"paid"`
	PlanDays int `json:"plan_days"`
}

// HandleMe serves GET /api/me.
func (m *Manager) HandleMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, m.Me(m.Identify(r)))
}

// Me builds the /api/me payload for an identity.
func (m *Manager) Me(id Identity) Me {
	out := Me{
		Quota:      m.q.Status(id.Subject, id.Limit),
		IP:         id.IP,
		Login:      map[string]bool{"google": false, "telegram": false},
		Limits:     MeLimits{Free: m.q.LimitFor(false), Paid: m.q.LimitFor(true), PlanDays: m.planDays},
		ProContact: m.proContact,
	}
	for name := range m.providers {
		out.Login[name] = true
	}
	if id.SignedIn {
		u := id.User
		out.Authenticated = true
		out.User = &MeUser{
			Account:  u.Key,
			Provider: u.Provider,
			Name:     u.Name,
			Email:    u.Email,
			Username: u.Username,
			Picture:  u.Picture,
		}
		out.Plan = MePlan{Paid: id.Paid, Until: u.PlanUntil}
	}
	return out
}

// ---- accounts ----

// upsertUser finds the account behind an identity or creates it.
func (m *Manager) upsertUser(p *Provider, c *Claims) (store.User, error) {
	if c.Subject == "" {
		return store.User{}, errors.New("identity has no subject")
	}
	key := p.Name + ":" + c.Subject
	u, err := m.st.GetUser(key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		u = store.User{Key: key, Provider: p.Name, Subject: c.Subject, CreatedAt: m.now()}
	case err != nil:
		return store.User{}, err
	}
	// Only a verified email replaces the stored one: an unconfirmed address
	// is not identity information.
	if c.EmailVerified && c.Email != "" {
		u.Email = truncate(c.Email, 320)
	}
	u.Name, u.Username, u.Picture = truncate(c.Name, 200), truncate(c.Username, 100), safePicture(c.Picture)
	u.LastSeen = m.now()
	return u, m.st.PutUser(u)
}

// openSession creates a session for u and hands its token to the browser.
func (m *Manager) openSession(w http.ResponseWriter, r *http.Request, u store.User) error {
	token, err := randomHex(24)
	if err != nil {
		return err
	}
	now := m.now()
	x := store.Session{
		TokenHash: hashToken(token),
		UserKey:   u.Key,
		IP:        m.ips.From(r),
		UserAgent: truncate(r.UserAgent(), 200),
		CreatedAt: now,
		ExpiresAt: now.Add(m.sessionTTL),
	}
	if err := m.st.PutSession(x); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieSession,
		Value:    token,
		Path:     "/",
		MaxAge:   int(m.sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

// GrantPlan adds days to a user's paid plan, counted from now or from the
// current end of the plan, whichever is later. days of 0 or less takes the
// plan away.
func (m *Manager) GrantPlan(key string, days int) (store.User, error) {
	u, err := m.st.GetUser(key)
	if err != nil {
		return u, err
	}
	if days <= 0 {
		u.PlanUntil = time.Time{}
	} else {
		from := m.now()
		if u.PlanUntil.After(from) {
			from = u.PlanUntil
		}
		u.PlanUntil = from.Add(time.Duration(days) * 24 * time.Hour)
	}
	return u, m.st.PutUser(u)
}

// SetBanned suspends or restores a user; suspending ends their sessions.
func (m *Manager) SetBanned(key string, banned bool) (store.User, error) {
	u, err := m.st.GetUser(key)
	if err != nil {
		return u, err
	}
	u.Banned = banned
	if err := m.st.PutUser(u); err != nil {
		return u, err
	}
	if banned {
		if _, err := m.st.DeleteUserSessions(key); err != nil {
			return u, err
		}
	}
	return u, nil
}

// ---- housekeeping ----

// Cleanup removes ended sessions, expired sign-in attempts and the counters
// of days before yesterday.
func (m *Manager) Cleanup() error {
	now := m.now()
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	_, err := m.st.DeleteExpiredSessions(now)
	note(err)
	_, err = m.st.DeleteExpiredOAuthStates(now)
	note(err)
	_, err = m.q.Cleanup()
	note(err)
	return firstErr
}

// StartJanitor runs Cleanup once and then every hour until ctx is done.
func (m *Manager) StartJanitor(ctx context.Context) {
	if err := m.Cleanup(); err != nil {
		log.Printf("auth: cleanup: %v", err)
	}
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := m.Cleanup(); err != nil {
					log.Printf("auth: cleanup: %v", err)
				}
			}
		}
	}()
}

// ---- helpers ----

// hashToken is what is stored for a session token: the same split hub uses
// for node credentials, with its own prefix so the two cannot collide.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte("check-host-session:" + token))
	return hex.EncodeToString(sum[:])
}

// expireCookie asks the browser to drop a cookie.
func (m *Manager) expireCookie(w http.ResponseWriter, name, path string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Path: path, MaxAge: -1, HttpOnly: true, Secure: m.secure, SameSite: http.SameSiteLaxMode,
	})
}

// authError shows a short, safe page: the reason is phrased for the visitor,
// never taken from a provider or a token.
func (m *Manager) authError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>Sign in</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>body{font-family:system-ui,sans-serif;max-width:34rem;margin:14vh auto;padding:0 1rem;line-height:1.5;color:#1f1f1f}a{color:#1d4ed8}</style>
</head><body><h2>Sign in</h2><p>%s</p><p><a href="/">Back to the site</a></p></body></html>`,
		html.EscapeString(msg))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// truncate shortens s to at most n bytes.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// safePicture keeps a profile picture URL only when it is a plain http(s)
// URL of a sane length; anything else is dropped before it reaches an <img>.
func safePicture(s string) string {
	if s == "" || len(s) > 2000 {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	return s
}
