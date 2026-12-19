package geo

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sep121/check-host/internal/proto"
)

const sampleIPAPI = `{"status":"success","country":"Iran","countryCode":"IR","city":"Tehran","as":"AS43754 Asiatech Data Transmission company","isp":"Asiatech Data Transmission company"}`

// testClient never proxies: the provider servers are loopback httptest.
func testClient() *http.Client {
	return &http.Client{Timeout: lookupTimeout, Transport: &http.Transport{}}
}

func ipAPIProvider(name, baseURL string) provider {
	return provider{name: name, url: func(string) string { return baseURL }, parse: parseIPAPI}
}

func countingServer(t *testing.T, hits *atomic.Int64, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if status != http.StatusOK {
			w.WriteHeader(status)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestLookupFallsBackAndPromotes(t *testing.T) {
	var badHits, goodHits atomic.Int64
	bad := countingServer(t, &badHits, http.StatusInternalServerError, "")
	good := countingServer(t, &goodHits, http.StatusOK, sampleIPAPI)

	r := newResolver([]provider{
		ipAPIProvider("bad", bad.URL),
		ipAPIProvider("good", good.URL),
	}, testClient())

	loc := r.Resolve("8.8.8.8")
	want := proto.Location{
		CountryCode: "ir",
		Country:     "Iran",
		City:        "Tehran",
		ASN:         "AS43754",
		ISP:         "Asiatech Data Transmission company",
	}
	if loc != want {
		t.Fatalf("location = %+v, want %+v", loc, want)
	}
	if badHits.Load() != 1 || goodHits.Load() != 1 {
		t.Fatalf("hits after first lookup: bad=%d good=%d, want 1/1", badHits.Load(), goodHits.Load())
	}

	// a different IP misses the cache; the promoted provider must be tried first
	if loc := r.Resolve("1.1.1.1"); loc != want {
		t.Fatalf("second location = %+v, want %+v", loc, want)
	}
	if badHits.Load() != 1 || goodHits.Load() != 2 {
		t.Fatalf("hits after second lookup: bad=%d good=%d, want 1/2 (sticky promotion)", badHits.Load(), goodHits.Load())
	}
}

func TestFailurePlaceholderIsCachedShort(t *testing.T) {
	var hits atomic.Int64
	srv := countingServer(t, &hits, http.StatusInternalServerError, "")
	r := newResolver([]provider{ipAPIProvider("bad", srv.URL)}, testClient())

	want := proto.Location{CountryCode: "xx", Country: "Unknown", City: "Unknown"}
	if loc := r.Resolve("8.8.8.8"); loc != want {
		t.Fatalf("location = %+v, want placeholder %+v", loc, want)
	}
	if loc := r.Resolve("8.8.8.8"); loc != want { // served from the failure cache
		t.Fatalf("cached location = %+v, want %+v", loc, want)
	}
	if hits.Load() != 1 {
		t.Fatalf("provider hit %d times, want 1 (failure must be cached)", hits.Load())
	}
	r.mu.RLock()
	e := r.cache["8.8.8.8"]
	r.mu.RUnlock()
	if e.ttl != failedTTL {
		t.Fatalf("failure cache ttl = %s, want %s", e.ttl, failedTTL)
	}
}

func TestPrivateIPsShortCircuit(t *testing.T) {
	var hits atomic.Int64
	srv := countingServer(t, &hits, http.StatusOK, sampleIPAPI)
	r := newResolver([]provider{ipAPIProvider("s", srv.URL)}, testClient())

	want := proto.Location{CountryCode: "xx", Country: "Local Network", City: "Local"}
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.0.9", "172.16.5.4", "::1", "169.254.1.2"} {
		if loc := r.Resolve(ip); loc != want {
			t.Fatalf("Resolve(%q) = %+v, want %+v", ip, loc, want)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("provider hit %d times, want 0 for private IPs", hits.Load())
	}
}

func TestConcurrentLookupsOfSameIPAreShared(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		time.Sleep(150 * time.Millisecond) // keep the leader in flight
		_, _ = w.Write([]byte(sampleIPAPI))
	}))
	defer srv.Close()

	r := newResolver([]provider{ipAPIProvider("good", srv.URL)}, testClient())

	const n = 4
	var wg sync.WaitGroup
	locs := make([]proto.Location, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			time.Sleep(time.Duration(i) * 25 * time.Millisecond) // stagger starts
			locs[i] = r.Resolve("8.8.8.8")
		}(i)
	}
	wg.Wait()

	if hits.Load() != 1 {
		t.Fatalf("provider hit %d times, want 1 (singleflight)", hits.Load())
	}
	for i, loc := range locs {
		if loc.CountryCode != "ir" || loc.City != "Tehran" {
			t.Fatalf("goroutine %d got %+v", i, loc)
		}
	}
}

func TestParsers(t *testing.T) {
	t.Run("ip-api.com", func(t *testing.T) {
		loc, err := parseIPAPI([]byte(sampleIPAPI))
		if err != nil {
			t.Fatal(err)
		}
		if loc.CountryCode != "ir" || loc.Country != "Iran" || loc.City != "Tehran" ||
			loc.ASN != "AS43754" || loc.ISP != "Asiatech Data Transmission company" {
			t.Fatalf("location = %+v", loc)
		}
	})
	t.Run("ip-api.com failure", func(t *testing.T) {
		if _, err := parseIPAPI([]byte(`{"status":"fail","message":"reserved range"}`)); err == nil {
			t.Fatal("want error for status=fail")
		}
	})
	t.Run("ipwho.is", func(t *testing.T) {
		body := `{"success":true,"country":"Iran","country_code":"IR","city":"Tehran",` +
			`"connection":{"asn":43754,"org":"Fanava Group","isp":"Asiatech Data Transmission company"}}`
		loc, err := parseIPWhoIs([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if loc.CountryCode != "ir" || loc.Country != "Iran" || loc.City != "Tehran" ||
			loc.ASN != "AS43754" || loc.ISP != "Asiatech Data Transmission company" {
			t.Fatalf("location = %+v", loc)
		}
	})
	t.Run("ipwho.is failure", func(t *testing.T) {
		if _, err := parseIPWhoIs([]byte(`{"ip":"1.2.3.4","success":false,"message":"Invalid IP"}`)); err == nil {
			t.Fatal("want error for success=false")
		}
	})
	t.Run("ipapi.co", func(t *testing.T) {
		body := `{"city":"Tehran","country_name":"Iran","country_code":"IR","asn":"AS43754","org":"Asiatech Data Transmission company"}`
		loc, err := parseIPAPICo([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if loc.CountryCode != "ir" || loc.Country != "Iran" || loc.City != "Tehran" ||
			loc.ASN != "AS43754" || loc.ISP != "Asiatech Data Transmission company" {
			t.Fatalf("location = %+v", loc)
		}
	})
	t.Run("ipapi.co rate limited", func(t *testing.T) {
		_, err := parseIPAPICo([]byte(`{"reason":"RateLimited","message":"Please wait a few seconds before trying again."}`))
		if err == nil || !strings.Contains(err.Error(), "RateLimited") {
			t.Fatalf("err = %v, want RateLimited", err)
		}
	})
}

func TestProvidersFromEnv(t *testing.T) {
	t.Setenv("CH_GEO_PROVIDERS", "ipwho.is, ip-api.com,bogus,ipwho.is")
	if got := providerNames(providersFromEnv()); got != "ipwho.is, ip-api.com" {
		t.Fatalf("providers = %q, want %q", got, "ipwho.is, ip-api.com")
	}

	t.Setenv("CH_GEO_PROVIDERS", "bogus-only")
	got := providersFromEnv()
	if len(got) != len(defaultProviders) || got[0].name != "ip-api.com" {
		t.Fatalf("unknown names must fall back to defaults, got %q", providerNames(got))
	}

	t.Setenv("CH_GEO_PROVIDERS", "")
	if got := providersFromEnv(); providerNames(got) != providerNames(defaultProviders) {
		t.Fatalf("empty value must fall back to defaults, got %q", providerNames(got))
	}
}

func TestCHGeoProxyIsUsed(t *testing.T) {
	var hits atomic.Int64
	srv := countingServer(t, &hits, http.StatusOK, sampleIPAPI)
	provs := []provider{ipAPIProvider("local", srv.URL)}

	// without the proxy variable the loopback provider is reachable
	t.Setenv("CH_GEO_PROXY", "")
	r := New()
	r.provs = provs
	if loc := r.Resolve("8.8.8.8"); loc.CountryCode != "ir" {
		t.Fatalf("direct lookup = %+v, want ir", loc)
	}

	// with a dead proxy the lookup must fail: proof the traffic is routed
	// through CH_GEO_PROXY instead of reaching the provider directly
	t.Setenv("CH_GEO_PROXY", "socks5://127.0.0.1:1")
	r2 := New()
	r2.provs = provs
	if loc := r2.Resolve("8.8.8.8"); loc.CountryCode != "xx" {
		t.Fatalf("proxied lookup = %+v, want xx placeholder", loc)
	}
	if hits.Load() != 1 {
		t.Fatalf("provider hit %d times, want 1 (proxied attempt must not reach the server)", hits.Load())
	}
}

func TestDefaultProvidersSanity(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range defaultProviders {
		if p.name == "" || p.url == nil || p.parse == nil {
			t.Fatalf("incomplete provider %+v", p)
		}
		if seen[p.name] {
			t.Fatalf("duplicate provider %q", p.name)
		}
		seen[p.name] = true
		u := p.url("1.2.3.4")
		if !strings.Contains(u, "1.2.3.4") {
			t.Fatalf("url %q does not embed the IP", u)
		}
		if _, err := url.Parse(u); err != nil {
			t.Fatalf("url %q: %v", u, err)
		}
	}
	if len(defaultProviders) < 2 {
		t.Fatal("want a fallback chain of at least two providers")
	}
}
