// Package validate screens check targets before they reach donated nodes.
// Donated machines run our code, so we owe them: never let a user probe
// private networks, loopback, or link-local addresses (SSRF hygiene).
package validate

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/Sep121/check-host/internal/xray"
)

// ErrPrivateTarget is returned for targets inside private networks.
var ErrPrivateTarget = errors.New("target resolves to a private/loopback address, which donated nodes refuse to probe")

// shareLinkSchemes are the Xray/share-link schemes. Pasting one into a
// host-based check is a user mistake with an easy fix: use the Xray check.
var shareLinkSchemes = []string{"vless://", "vmess://", "trojan://", "ss://"}

// shareLinkTarget reports whether target opens with a share-link scheme.
func shareLinkTarget(target string) bool {
	lower := strings.ToLower(target)
	for _, s := range shareLinkSchemes {
		if strings.HasPrefix(lower, s) {
			return true
		}
	}
	return false
}

// SupportedProbes lists the probes this release accepts.
var SupportedProbes = map[string]bool{
	"ping": true,
	"http": true,
	"tcp":  true,
	"udp":  true,
	"dns":  true,
	"xray": true,
}

// Check validates probe + target + port. host may be a hostname or IP.
func Check(probe, target string, port int) error {
	if probe == "xray" {
		return checkXray(target)
	}
	if !SupportedProbes[probe] {
		return fmt.Errorf("unsupported probe %q", probe)
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return errors.New("empty target")
	}
	if port < 0 || port > 65535 {
		return errors.New("invalid port")
	}
	if shareLinkTarget(target) {
		return fmt.Errorf("this looks like an Xray share link — pick the Xray check instead of %q", probe)
	}

	host := target
	switch probe {
	case "http":
		if !strings.Contains(target, "://") {
			target = "http://" + target
		}
		u, err := url.Parse(target)
		if err != nil || u.Host == "" {
			return fmt.Errorf("bad url %q", target)
		}
		if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
			return fmt.Errorf("HTTP check needs an http:// or https:// URL, got %q", scheme+"://")
		}
		host = u.Host
		if h, _, err := net.SplitHostPort(host); err == nil && h != "" {
			host = h
		}
	case "tcp", "udp":
		if port == 0 {
			return errors.New("port required for tcp/udp checks")
		}
		if h, _, err := net.SplitHostPort(target); err == nil && h != "" {
			host = h
		}
	}

	return checkHost(host)
}

// checkXray screens a share-link target: parse it, then run the same host
// screening as every other probe on the config's server endpoint.
func checkXray(target string) error {
	cfg, err := xray.ParseShareLink(target)
	if err != nil {
		return fmt.Errorf("invalid share link: %v", err)
	}
	if cfg.Host == "" {
		return errors.New("share link has no server host")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return errors.New("share link port must be 1-65535")
	}
	return checkHost(cfg.Host)
}

func checkHost(host string) error {
	if ip := net.ParseIP(host); ip != nil {
		return rejectIfPrivate(ip)
	}
	// hostname: resolve and screen every answer
	addrs, err := net.LookupHost(host)
	if err != nil {
		return fmt.Errorf("cannot resolve %q: %v", host, err)
	}
	for _, a := range addrs {
		ip := net.ParseIP(a)
		if ip == nil {
			continue
		}
		if err := rejectIfPrivate(ip); err != nil {
			return err
		}
	}
	return nil
}

func rejectIfPrivate(ip net.IP) error {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() ||
		isUniqueLocal(ip) {
		return ErrPrivateTarget
	}
	return nil
}

func isUniqueLocal(ip net.IP) bool {
	// IPv6 unique-local fc00::/7
	if ip.To4() == nil && len(ip) == 16 {
		return ip[0]&0xfe == 0xfc
	}
	return false
}
