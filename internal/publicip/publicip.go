// Package publicip implements best-effort detection of the node's outbound
// public IP via public echo services. Callers must tolerate failure: an
// empty IP means "unknown", not "broken".
package publicip

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// probeTimeout bounds each echo service attempt; http.Client.Timeout covers
// dial, TLS handshake and body read together.
const probeTimeout = 4 * time.Second

// userAgent identifies the node client to the echo services.
const userAgent = "check-host-node (+https://github.com/Sep121/check-host)"

var client = &http.Client{Timeout: probeTimeout}

// source is one echo service and how to read the IP out of its response.
type source struct {
	name  string
	url   string
	parse func([]byte) (string, error)
}

// sources are tried in order; the first one reporting a valid public IP wins.
var sources = []source{
	{name: "ip-api.com", url: "http://ip-api.com/json/?fields=query", parse: parseIPAPI},
	{name: "api.ipify.org", url: "https://api.ipify.org", parse: parseText},
	{name: "icanhazip.com", url: "https://icanhazip.com", parse: parseText},
}

// Detect queries the echo services in order and returns the first valid
// public IP together with the service that reported it. If every source
// fails it returns an empty IP and an error wrapping the last failure.
func Detect() (ip, via string, err error) {
	var lastErr error
	for _, s := range sources {
		cand, err := probe(s)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", s.name, err)
			continue
		}
		return cand, s.name, nil
	}
	return "", "", fmt.Errorf("all %d sources failed; last: %w", len(sources), lastErr)
}

// probe fetches one echo service and validates the address it reports.
func probe(s source) (string, error) {
	req, err := http.NewRequest(http.MethodGet, s.url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}
	// responses are tiny; cap the read so a misbehaving server cannot
	// make us buffer gigabytes
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", err
	}
	text, err := s.parse(body)
	if err != nil {
		return "", err
	}
	if ip := publicIP(text); ip != "" {
		return ip, nil
	}
	return "", fmt.Errorf("not a public IP: %q", text)
}

// parseIPAPI reads the ip-api.com response {"query":"1.2.3.4"}.
func parseIPAPI(body []byte) (string, error) {
	var out struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	if out.Query == "" {
		return "", errors.New("empty query field")
	}
	return out.Query, nil
}

// parseText reads a plain-text response such as "1.2.3.4\n".
func parseText(body []byte) (string, error) {
	s := strings.TrimSpace(string(body))
	if s == "" {
		return "", errors.New("empty response")
	}
	return s, nil
}

// publicIP parses s and returns its canonical form if it is a usable public
// address, "" otherwise. The rejection list mirrors isPrivate in
// internal/server/geo (loopback, RFC 1918 / RFC 4193 ULA, link-local,
// unspecified) and additionally rejects multicast.
func publicIP(s string) string {
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4 // canonicalize IPv4-mapped addresses
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return ""
	}
	return ip.String()
}
