// Package geo resolves the geography of a node's exit IP via public geo-IP
// APIs with a fallback chain and an in-memory cache. Failures degrade
// gracefully to "unknown".
//
// The lookup client honours the standard proxy environment variables
// (HTTP_PROXY / HTTPS_PROXY / NO_PROXY). CH_GEO_PROXY overrides them for
// geo lookups only, e.g. CH_GEO_PROXY=socks5://127.0.0.1:10808 — useful on
// servers whose direct egress to the geo APIs is DNS-poisoned or blocked.
// CH_GEO_PROVIDERS (comma-separated names) reorders or restricts the
// fallback chain. A provider that succeeds is promoted to the front of the
// chain so later lookups skip the dead ones.
package geo

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Sep121/check-host/internal/proto"
)

const (
	// cacheTTL bounds how long a successful lookup is remembered.
	cacheTTL = 24 * time.Hour
	// failedTTL bounds how long a failed lookup is remembered; failures
	// are retried sooner than successes.
	failedTTL = time.Hour
	// lookupTimeout bounds each provider attempt (dial + TLS + body read).
	lookupTimeout = 5 * time.Second
	// maxBody caps the response a provider may send.
	maxBody = 16 << 10

	userAgent = "check-host-server (+https://github.com/Sep121/check-host)"
)

type entry struct {
	loc   proto.Location
	fetch time.Time
	ttl   time.Duration
}

// provider is one geo-IP HTTP API: url builds the request URL for ip and
// parse turns the response body into a Location.
type provider struct {
	name  string
	url   func(ip string) string
	parse func(body []byte) (proto.Location, error)
}

// defaultProviders is the fallback chain, best first. ip-api.com keeps its
// historical place; the HTTPS providers behind it stay reachable from
// networks where ip-api.com is DNS-poisoned or plain HTTP is tampered with.
var defaultProviders = []provider{
	{
		name:  "ip-api.com",
		url:   func(ip string) string { return "http://ip-api.com/json/" + url.PathEscape(ip) + "?fields=status,country,countryCode,city,as,isp" },
		parse: parseIPAPI,
	},
	{
		name:  "ipwho.is",
		url:   func(ip string) string { return "https://ipwho.is/" + url.PathEscape(ip) },
		parse: parseIPWhoIs,
	},
	{
		name:  "ipapi.co",
		url:   func(ip string) string { return "https://ipapi.co/" + url.PathEscape(ip) + "/json/" },
		parse: parseIPAPICo,
	},
}

// inFlight deduplicates concurrent lookups of the same IP: two donated
// nodes often reconnect from one machine in the same instant.
type inFlight struct {
	done chan struct{}
	loc  proto.Location
}

// Resolver looks up locations, caching results per IP.
type Resolver struct {
	mu     sync.RWMutex
	cache  map[string]entry
	client *http.Client

	pmu   sync.Mutex // guards the provs order
	provs []provider

	fmu    sync.Mutex // guards flight
	flight map[string]*inFlight
}

// New creates a resolver with the default provider chain.
func New() *Resolver {
	tr := http.DefaultTransport.(*http.Transport).Clone() // keeps HTTP/2 and sane defaults
	tr.Proxy = proxyFunc()
	return &Resolver{
		cache:  map[string]entry{},
		client: &http.Client{Timeout: lookupTimeout, Transport: tr},
		provs:  providersFromEnv(),
		flight: map[string]*inFlight{},
	}
}

// newResolver assembles a resolver from explicit parts (used by tests).
func newResolver(provs []provider, client *http.Client) *Resolver {
	return &Resolver{
		cache:  map[string]entry{},
		client: client,
		provs:  provs,
		flight: map[string]*inFlight{},
	}
}

// proxyFunc returns the proxy resolver for geo lookups: CH_GEO_PROXY wins,
// otherwise the standard HTTP_PROXY / HTTPS_PROXY / NO_PROXY variables
// apply (none set means direct connection).
func proxyFunc() func(*http.Request) (*url.URL, error) {
	if p := strings.TrimSpace(os.Getenv("CH_GEO_PROXY")); p != "" {
		u, err := url.Parse(p)
		if err != nil || u.Scheme == "" || u.Host == "" {
			log.Printf("geo: ignoring invalid CH_GEO_PROXY %q: %v", p, err)
		} else {
			log.Printf("geo: routing lookups via proxy %s", u.Redacted())
			return http.ProxyURL(u)
		}
	}
	return http.ProxyFromEnvironment
}

// providersFromEnv honours CH_GEO_PROVIDERS ("a,b,c", matched by name,
// duplicates and unknown names dropped); an empty or unusable value falls
// back to the default chain.
func providersFromEnv() []provider {
	spec := strings.TrimSpace(os.Getenv("CH_GEO_PROVIDERS"))
	if spec == "" {
		return defaultProviders
	}
	var out []provider
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(strings.ToLower(name))
		for _, p := range defaultProviders {
			if p.name == name && !containsProvider(out, name) {
				out = append(out, p)
			}
		}
	}
	if len(out) == 0 {
		log.Printf("geo: CH_GEO_PROVIDERS=%q matched no known provider, using defaults", spec)
		return defaultProviders
	}
	log.Printf("geo: provider order overridden via CH_GEO_PROVIDERS: %s", providerNames(out))
	return out
}

// Resolve returns the location of ip (private/unknown IPs get placeholders).
func (r *Resolver) Resolve(ip string) proto.Location {
	if isPrivate(ip) {
		return proto.Location{CountryCode: "xx", Country: "Local Network", City: "Local"}
	}
	r.mu.RLock()
	e, ok := r.cache[ip]
	r.mu.RUnlock()
	if ok && time.Since(e.fetch) < e.ttl {
		return e.loc
	}

	c, leader := r.begin(ip)
	if !leader {
		<-c.done // another goroutine is already resolving this IP
		return c.loc
	}
	defer func() {
		close(c.done)
		r.end(ip)
	}()

	loc := r.lookup(ip)
	if loc.CountryCode == "" {
		loc = proto.Location{CountryCode: "xx", Country: "Unknown", City: "Unknown"}
		e = entry{loc: loc, fetch: time.Now(), ttl: failedTTL}
	} else {
		e = entry{loc: loc, fetch: time.Now(), ttl: cacheTTL}
	}
	r.mu.Lock()
	r.cache[ip] = e
	r.mu.Unlock()

	c.loc = loc
	return loc
}

// lookup walks the provider chain, first success wins. The provider that
// succeeds is promoted to the front of the chain for subsequent lookups.
func (r *Resolver) lookup(ip string) proto.Location {
	provs := r.snapshot()
	for i, p := range provs {
		loc, err := r.tryProvider(p, ip)
		if err != nil {
			log.Printf("geo: %s lookup %s failed: %v", p.name, ip, err)
			continue
		}
		if i > 0 {
			r.promote(p.name)
		}
		return loc
	}
	log.Printf("geo: all %d providers failed for %s", len(provs), ip)
	return proto.Location{}
}

// tryProvider queries one provider and parses its answer.
func (r *Resolver) tryProvider(p provider, ip string) (proto.Location, error) {
	req, err := http.NewRequest(http.MethodGet, p.url(ip), nil)
	if err != nil {
		return proto.Location{}, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := r.client.Do(req)
	if err != nil {
		return proto.Location{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return proto.Location{}, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return proto.Location{}, err
	}
	loc, err := p.parse(body)
	if err != nil {
		return proto.Location{}, err
	}
	if loc.CountryCode == "" {
		return proto.Location{}, errors.New("response carries no country code")
	}
	return loc, nil
}

func (r *Resolver) snapshot() []provider {
	r.pmu.Lock()
	defer r.pmu.Unlock()
	return r.provs
}

// promote moves the named provider to the front of the chain.
func (r *Resolver) promote(name string) {
	r.pmu.Lock()
	defer r.pmu.Unlock()
	if len(r.provs) > 1 && r.provs[0].name != name {
		r.provs = reordered(r.provs, name)
	}
}

func reordered(provs []provider, first string) []provider {
	out := make([]provider, 0, len(provs))
	for _, p := range provs { // the one that worked goes first
		if p.name == first {
			out = append(out, p)
		}
	}
	for _, p := range provs {
		if p.name != first {
			out = append(out, p)
		}
	}
	return out
}

// begin returns the in-flight lookup for ip, creating one when none exists;
// the boolean tells whether the caller owns the lookup.
func (r *Resolver) begin(ip string) (*inFlight, bool) {
	r.fmu.Lock()
	defer r.fmu.Unlock()
	if c, ok := r.flight[ip]; ok {
		return c, false
	}
	c := &inFlight{done: make(chan struct{})}
	r.flight[ip] = c
	return c, true
}

func (r *Resolver) end(ip string) {
	r.fmu.Lock()
	delete(r.flight, ip)
	r.fmu.Unlock()
}

// parseIPAPI reads the ip-api.com response.
func parseIPAPI(body []byte) (proto.Location, error) {
	var out struct {
		Status      string `json:"status"`
		Country     string `json:"country"`
		CountryCode string `json:"countryCode"`
		City        string `json:"city"`
		AS          string `json:"as"`
		ISP         string `json:"isp"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return proto.Location{}, err
	}
	if out.Status != "success" {
		return proto.Location{}, fmt.Errorf("status field %q", out.Status)
	}
	return proto.Location{
		CountryCode: strings.ToLower(out.CountryCode),
		Country:     out.Country,
		City:        out.City,
		ASN:         asNumber(out.AS),
		ISP:         out.ISP,
	}, nil
}

// parseIPWhoIs reads the ipwho.is response.
func parseIPWhoIs(body []byte) (proto.Location, error) {
	var out struct {
		Success     bool   `json:"success"`
		Country     string `json:"country"`
		CountryCode string `json:"country_code"`
		City        string `json:"city"`
		Connection  struct {
			ASN int    `json:"asn"`
			ISP string `json:"isp"`
			Org string `json:"org"`
		} `json:"connection"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return proto.Location{}, err
	}
	if !out.Success {
		return proto.Location{}, errors.New("success=false")
	}
	loc := proto.Location{
		CountryCode: strings.ToLower(out.CountryCode),
		Country:     out.Country,
		City:        out.City,
		ISP:         firstNonEmpty(out.Connection.ISP, out.Connection.Org),
	}
	if out.Connection.ASN > 0 {
		loc.ASN = fmt.Sprintf("AS%d", out.Connection.ASN)
	}
	return loc, nil
}

// parseIPAPICo reads the ipapi.co response.
func parseIPAPICo(body []byte) (proto.Location, error) {
	var out struct {
		CountryName string `json:"country_name"`
		CountryCode string `json:"country_code"`
		City        string `json:"city"`
		ASN         string `json:"asn"`
		Org         string `json:"org"`
		Reason      string `json:"reason"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return proto.Location{}, err
	}
	if out.CountryCode == "" {
		if out.Reason != "" {
			return proto.Location{}, errors.New(out.Reason)
		}
		return proto.Location{}, errors.New("missing country_code")
	}
	return proto.Location{
		CountryCode: strings.ToLower(out.CountryCode),
		Country:     out.CountryName,
		City:        out.City,
		ASN:         out.ASN,
		ISP:         out.Org,
	}, nil
}

func asNumber(as string) string {
	// "AS24940 Hetzner Online GmbH" -> "AS24940"
	if i := strings.IndexByte(as, ' '); i > 0 {
		return as[:i]
	}
	return as
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func containsProvider(provs []provider, name string) bool {
	for _, p := range provs {
		if p.name == name {
			return true
		}
	}
	return false
}

func providerNames(provs []provider) string {
	names := make([]string, len(provs))
	for i, p := range provs {
		names[i] = p.name
	}
	return strings.Join(names, ", ")
}

func isPrivate(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
}
