package clientip

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFromTrustsForwardedForOnlyFromTrustedProxy(t *testing.T) {
	r, err := New([]string{"127.0.0.1", "::1"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cases := []struct {
		name, peer, xff, want string
	}{
		{"proxy names the visitor", "127.0.0.1:40000", "203.0.113.7", "203.0.113.7"},
		{"proxy appends behind another hop", "127.0.0.1:40000", "198.51.100.9, 203.0.113.7", "203.0.113.7"},
		{"trailing empty entries are skipped", "127.0.0.1:40000", "203.0.113.7, ,", "203.0.113.7"},
		{"ipv6 visitor", "[::1]:40000", "2001:db8:1:2:3:4:5:6", "2001:db8:1:2:3:4:5:6"},
		{"ipv4-mapped visitor", "127.0.0.1:40000", "::ffff:203.0.113.7", "203.0.113.7"},
		{"proxy without the header", "127.0.0.1:40000", "", "127.0.0.1"},
		{"proxy with a malformed header", "127.0.0.1:40000", "not-an-ip, ", "127.0.0.1"},
		{"direct visitor ignores the header", "203.0.113.99:40000", "1.2.3.4", "203.0.113.99"},
		{"direct visitor with no header", "203.0.113.99:40000", "", "203.0.113.99"},
		{"private but untrusted peer ignores the header", "10.0.0.5:40000", "1.2.3.4", "10.0.0.5"},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = c.peer
		if c.xff != "" {
			req.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := r.From(req); got != c.want {
			t.Errorf("%s: From = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestNewDefaultsAndErrors(t *testing.T) {
	r, err := New(nil)
	if err != nil {
		t.Fatalf("New(nil): %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	if got := r.From(req); got != "203.0.113.7" {
		t.Fatalf("default resolver: From = %q, want the header (loopback is trusted by default)", got)
	}

	if _, err := New([]string{"127.0.0.1", "not a cidr"}); err == nil || !strings.Contains(err.Error(), "not a cidr") {
		t.Fatalf("New with a bad entry: err = %v, want an error naming the entry", err)
	}
}

func TestKeyGroupsIPv6PerPrefix(t *testing.T) {
	cases := map[string]string{
		"203.0.113.7":                      "ip:203.0.113.7",
		"::ffff:203.0.113.7":               "ip:203.0.113.7",
		"2001:db8:1:2:3:4:5:6":             "ip:2001:db8:1:2::",
		"2001:db8:1:2:ffff:ffff:ffff:ffff": "ip:2001:db8:1:2::",
		"weird":                            "ip:weird",
	}
	for in, want := range cases {
		if got := Key(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}
