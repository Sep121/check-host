// Package auth signs visitors in with Google or Telegram and keeps their
// sessions. Both providers speak OpenID Connect (authorization code + PKCE,
// RS256 identity tokens), so one client serves both; only the endpoints, the
// credentials and the claim names differ.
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
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Provider is one OpenID Connect identity provider.
type Provider struct {
	Name         string   // route segment and prefix of the user key
	Issuers      []string // accepted "iss" values
	AuthURL      string
	TokenURL     string
	JWKSURL      string
	ClientID     string
	ClientSecret string
	Scopes       []string
	// BasicAuth sends the client credentials in the Authorization header
	// (Telegram) rather than in the request body (Google).
	BasicAuth bool
	// Nonce asks the provider to echo a nonce in the identity token.
	Nonce bool
}

// enabled reports whether the provider is configured.
func (p *Provider) enabled() bool { return p != nil && p.ClientID != "" && p.ClientSecret != "" }

// Google returns the provider behind "Sign in with Google".
func Google(clientID, clientSecret string) *Provider {
	return &Provider{
		Name:         "google",
		Issuers:      []string{"https://accounts.google.com", "accounts.google.com"},
		AuthURL:      "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:     "https://oauth2.googleapis.com/token",
		JWKSURL:      "https://www.googleapis.com/oauth2/v3/certs",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Scopes:       []string{"openid", "email", "profile"},
		Nonce:        true,
	}
}

// Telegram returns the provider behind "Log in with Telegram".
func Telegram(clientID, clientSecret string) *Provider {
	return &Provider{
		Name:         "telegram",
		Issuers:      []string{"https://oauth.telegram.org"},
		AuthURL:      "https://oauth.telegram.org/auth",
		TokenURL:     "https://oauth.telegram.org/token",
		JWKSURL:      "https://oauth.telegram.org/.well-known/jwks.json",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Scopes:       []string{"openid", "profile"},
		BasicAuth:    true,
	}
}

// Claims is the identity information of a verified ID token.
type Claims struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Picture       string
	Username      string
}

// errBadToken marks every reason not to trust an identity token. It carries
// the detail for the log; the visitor only sees that the login failed.
var errBadToken = errors.New("identity token rejected")

const (
	// clockSkew tolerates a little drift between our clock and the provider's.
	clockSkew = 2 * time.Minute
	// jwksTTL is how long downloaded signing keys are used before a refresh.
	jwksTTL = time.Hour
	// jwksMinRefresh throttles refreshes triggered by an unknown key id, so a
	// flood of tokens naming random kids cannot make us hammer the provider.
	jwksMinRefresh = time.Minute
	// maxBody caps what is read from a provider's response.
	maxBody = 256 << 10
)

// randomHex returns n random bytes as hex.
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", b), nil
}

// newVerifier returns a PKCE code_verifier: 43 unreserved characters
// (RFC 7636 section 4.1) taken from 32 random bytes.
func newVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// pkceChallenge is the S256 code_challenge of a verifier.
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// b64 decodes base64url, with or without padding.
func b64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// oidcClient runs the protocol against one provider. Besides the cached
// signing keys it holds no state; every attempt lives in the store.
type oidcClient struct {
	p    *Provider
	http *http.Client
	now  func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey // by "kid"; "" when the JWK names none
	fetched   time.Time                 // when the keys were last downloaded
	lastFetch time.Time                 // start of the last download attempt
}

func newOIDCClient(p *Provider) *oidcClient {
	return &oidcClient{
		p:    p,
		http: &http.Client{Timeout: 10 * time.Second},
		now:  time.Now,
		keys: map[string]*rsa.PublicKey{},
	}
}

// authCodeURL is where the browser is sent to approve the login.
func (c *oidcClient) authCodeURL(state, verifier, redirectURI, nonce string) string {
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", c.p.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", strings.Join(c.p.Scopes, " "))
	q.Set("state", state)
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	if c.p.Nonce {
		q.Set("nonce", nonce)
	}
	return c.p.AuthURL + "?" + q.Encode()
}

// exchange turns the one-time code for tokens (RFC 6749 section 3.2) and
// proves with the PKCE verifier that this server requested the code
// (RFC 7636 section 4.6). It returns the identity token.
func (c *oidcClient) exchange(ctx context.Context, code, verifier, redirectURI string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", c.p.ClientID)
	form.Set("code_verifier", verifier)
	if !c.p.BasicAuth {
		form.Set("client_secret", c.p.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.p.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if c.p.BasicAuth {
		req.SetBasicAuth(c.p.ClientID, c.p.ClientSecret)
	}
	body, status, err := c.do(req)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("token endpoint answered %d: %s", status, providerError(body))
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return "", fmt.Errorf("token response: %w", err)
	}
	if tok.IDToken == "" {
		return "", errors.New("token response has no id_token")
	}
	return tok.IDToken, nil
}

// verifyIDToken checks the signature and the standard claims of an ID token
// and returns its identity information.
func (c *oidcClient) verifyIDToken(ctx context.Context, raw, nonce string, now time.Time) (*Claims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("%w: %d parts", errBadToken, len(parts))
	}
	rawHdr, err := b64(parts[0])
	if err != nil {
		return nil, fmt.Errorf("%w: header: %v", errBadToken, err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(rawHdr, &hdr); err != nil {
		return nil, fmt.Errorf("%w: header: %v", errBadToken, err)
	}
	if hdr.Alg != "RS256" {
		return nil, fmt.Errorf("%w: alg %q", errBadToken, hdr.Alg)
	}
	sig, err := b64(parts[2])
	if err != nil {
		return nil, fmt.Errorf("%w: signature: %v", errBadToken, err)
	}
	key, err := c.signingKey(ctx, hdr.Kid)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return nil, fmt.Errorf("%w: signature: %v", errBadToken, err)
	}

	rawClaims, err := b64(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: payload: %v", errBadToken, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(rawClaims)))
	dec.UseNumber() // "aud" may arrive as a string or as a number
	var vals map[string]any
	if err := dec.Decode(&vals); err != nil {
		return nil, fmt.Errorf("%w: payload: %v", errBadToken, err)
	}
	if iss, _ := vals["iss"].(string); !contains(c.p.Issuers, iss) {
		return nil, fmt.Errorf("%w: issuer %q", errBadToken, iss)
	}
	if !audienceMatches(vals["aud"], c.p.ClientID) {
		return nil, fmt.Errorf("%w: audience", errBadToken)
	}
	exp, ok := unixTime(vals["exp"])
	if !ok || now.After(exp.Add(clockSkew)) {
		return nil, fmt.Errorf("%w: expired", errBadToken)
	}
	if iat, ok := unixTime(vals["iat"]); ok && iat.After(now.Add(clockSkew)) {
		return nil, fmt.Errorf("%w: issued in the future", errBadToken)
	}
	if c.p.Nonce {
		if got, _ := vals["nonce"].(string); got == "" || got != nonce {
			return nil, fmt.Errorf("%w: nonce", errBadToken)
		}
	}

	out := &Claims{Subject: stringField(vals, "sub")}
	if out.Subject == "" {
		return nil, fmt.Errorf("%w: no subject", errBadToken)
	}
	out.Name = stringField(vals, "name")
	out.Username = stringField(vals, "preferred_username")
	out.Picture = stringField(vals, "picture")
	out.Email = stringField(vals, "email")
	out.EmailVerified, _ = vals["email_verified"].(bool)
	return out, nil
}

// signingKey returns the provider's key named by kid, downloading the key set
// when the cache is empty, stale or does not know the kid (a provider may
// rotate its keys at any time, so an unknown kid always triggers a refresh).
func (c *oidcClient) signingKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	c.mu.Lock()
	cached := c.pickKey(kid)
	fresh := c.now().Sub(c.fetched) < jwksTTL
	if cached != nil && fresh {
		c.mu.Unlock()
		return cached, nil
	}
	if c.now().Sub(c.lastFetch) < jwksMinRefresh {
		c.mu.Unlock()
		if cached != nil {
			return cached, nil // stale, but a refresh was just attempted: let the signature decide
		}
		return nil, fmt.Errorf("%w: unknown signing key %q", errBadToken, kid)
	}
	c.lastFetch = c.now()
	c.mu.Unlock()

	if err := c.fetchKeys(ctx); err != nil {
		c.mu.Lock()
		c.lastFetch = time.Time{} // a failed download must not hold logins back
		c.mu.Unlock()
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if key := c.pickKey(kid); key != nil {
		return key, nil
	}
	return nil, fmt.Errorf("%w: unknown signing key %q", errBadToken, kid)
}

// pickKey returns the cached key for kid, or the only cached key when the
// token names none or the key set does not label its keys. Callers hold mu.
func (c *oidcClient) pickKey(kid string) *rsa.PublicKey {
	if key, ok := c.keys[kid]; ok {
		return key
	}
	if len(c.keys) == 1 {
		for _, key := range c.keys {
			return key
		}
	}
	return nil
}

// fetchKeys downloads the provider's signing keys and replaces the cache.
func (c *oidcClient) fetchKeys(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.p.JWKSURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	body, status, err := c.do(req)
	if err != nil {
		return fmt.Errorf("signing keys: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("signing keys: endpoint answered %d", status)
	}
	var doc struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			Use string `json:"use"`
			Alg string `json:"alg"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return fmt.Errorf("signing keys: %w", err)
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") {
			continue
		}
		n, errN := b64(k.N)
		e, errE := b64(k.E)
		if errN != nil || errE != nil || len(n) == 0 || len(e) == 0 {
			continue
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if pub.E < 3 || pub.N.BitLen() < 1024 {
			continue
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return errors.New("signing keys: the key set has no usable RSA key")
	}
	c.mu.Lock()
	c.keys, c.fetched = keys, c.now()
	c.mu.Unlock()
	return nil
}

// do sends req and returns the (bounded) response body and status.
func (c *oidcClient) do(req *http.Request) ([]byte, int, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

// providerError names the provider's own error in an OAuth error response.
func providerError(body []byte) string {
	var e struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &e); err == nil && e.Error != "" {
		if e.ErrorDescription != "" {
			return e.Error + ": " + e.ErrorDescription
		}
		return e.Error
	}
	if s := strings.TrimSpace(string(body)); s != "" {
		return s
	}
	return "no body"
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// audienceMatches reports whether aud names this client, as a string, as a
// number or as a list of either.
func audienceMatches(aud any, clientID string) bool {
	switch v := aud.(type) {
	case string:
		return v == clientID
	case json.Number:
		return v.String() == clientID
	case []any:
		for _, item := range v {
			if audienceMatches(item, clientID) {
				return true
			}
		}
	}
	return false
}

// unixTime reads a numeric Unix timestamp field.
func unixTime(v any) (time.Time, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return time.Time{}, false
	}
	secs, err := n.Int64()
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(secs, 0), true
}

func stringField(vals map[string]any, key string) string {
	s, _ := vals[key].(string)
	return s
}
