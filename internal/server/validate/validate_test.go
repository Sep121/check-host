package validate

import (
	"strings"
	"testing"
)

// Regression: a pasted Xray share link used to pass validation for
// host-based probes and explode on the node with a cryptic
// `unsupported url "vless://…"` — it must redirect the user to the Xray
// check instead (issue reported from the live WSL2 deployment).
func TestShareLinkTargetsRedirectToXray(t *testing.T) {
	link := "vless://0386324c-ece3-4e31-8ec0-c71fe7da791c@sg1.best-antiaging-reviews.com:2142?encryption=mlkem768x25519plus.native.0rtt.CZBEeO15IRI-nEjmQBmWakpfs3gC4tbVRexiPXO7nTs&security=tls&fp=chrome&type=tcp&headerType=none#Germany"
	for _, probe := range []string{"ping", "http", "tcp", "udp", "dns"} {
		err := Check(probe, link, 443)
		if err == nil {
			t.Fatalf("probe %q accepted a share link", probe)
		}
		if !strings.Contains(err.Error(), "Xray share link") {
			t.Fatalf("probe %q: wrong error %q, want guidance to the Xray check", probe, err.Error())
		}
	}
	// the xray probe itself must still accept the very same link
	if err := Check("xray", link, 0); err != nil {
		t.Fatalf("xray probe rejected its own share link: %v", err)
	}
}

// Regression: url.Parse accepts every scheme, so `ftp://` (and anything
// else) sailed through and hit the node's `unsupported url` error.
func TestHTTPCheckRequiresHTTPOrHTTPS(t *testing.T) {
	err := Check("http", "ftp://93.184.216.34/file", 0)
	if err == nil || !strings.Contains(err.Error(), "http:// or https://") {
		t.Fatalf("ftp url accepted: %v", err)
	}
}

// Positive: plain host targets keep working (public IP literal, no DNS).
func TestPlainTargetsStillValid(t *testing.T) {
	if err := Check("http", "93.184.216.34", 0); err != nil {
		t.Fatalf("http with plain IP rejected: %v", err)
	}
	if err := Check("tcp", "93.184.216.34", 443); err != nil {
		t.Fatalf("tcp with plain IP rejected: %v", err)
	}
}

// tcp/udp targets may carry the port inline ("host:port") — jobs strips it
// before calling Check, but Check itself must not reject the combined form
// when the port is passed through.
func TestTCPPortEmbeddedInTarget(t *testing.T) {
	if err := Check("tcp", "1.1.1.1", 22); err != nil {
		t.Fatalf("tcp host+port param rejected: %v", err)
	}
}
