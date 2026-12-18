// Package clientip resolves the public address of the visitor in front of
// the reverse proxy. It is what anonymous usage is counted on.
package clientip

import (
	"fmt"
	"net"
	"net/http"
	"strings"
)

// Resolver decides which connections may vouch for a visitor address.
type Resolver struct {
	trusted []*net.IPNet
}

// New parses the trusted proxies, given as IPs or CIDRs. An empty list trusts
// loopback only, which is the right default behind a reverse proxy on the
// same machine.
func New(trusted []string) (*Resolver, error) {
	if len(trusted) == 0 {
		trusted = []string{"127.0.0.0/8", "::1/128"}
	}
	r := &Resolver{}
	for _, s := range trusted {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !strings.Contains(s, "/") {
			if strings.Contains(s, ":") {
				s += "/128"
			} else {
				s += "/32"
			}
		}
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: %w", s, err)
		}
		r.trusted = append(r.trusted, n)
	}
	return r, nil
}

// From returns the visitor's address for req.
//
// The server listens on loopback and is reached through a reverse proxy that
// puts the address it saw into X-Forwarded-For. The header is therefore only
// meaningful on a connection from a trusted proxy; anywhere else a client
// could name any address, and with it any usage allowance. The right-most
// entry is used: it is the one the closest trusted hop wrote.
func (r *Resolver) From(req *http.Request) string {
	peer := remoteHost(req.RemoteAddr)
	if !r.isTrusted(peer) {
		return peer
	}
	entries := strings.Split(req.Header.Get("X-Forwarded-For"), ",")
	for i := len(entries) - 1; i >= 0; i-- {
		if ip := normalize(entries[i]); ip != "" {
			return ip
		}
	}
	return peer
}

func (r *Resolver) isTrusted(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, n := range r.trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func remoteHost(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return strings.TrimSpace(addr)
	}
	return host
}

// normalize parses s and returns it in canonical form, or "" if it is not an
// IP address. IPv4-mapped IPv6 is written as plain IPv4.
func normalize(s string) string {
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

// Key turns an address into the subject a usage limit is counted on. IPv6
// visitors count as a whole /64: a single device rotates through many
// addresses inside its own prefix.
func Key(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return "ip:" + ip
	}
	if v4 := parsed.To4(); v4 != nil {
		return "ip:" + v4.String()
	}
	return "ip:" + parsed.Mask(net.CIDRMask(64, 128)).String()
}
