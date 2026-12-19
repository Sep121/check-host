package probes

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Sep121/check-host/internal/proto"
)

// ---- HTTP ----

// HTTPProbe fetches the target URL and reports availability + total time,
// mirroring check-host.net's HTTP check semantics closely enough for demos.
type HTTPProbe struct{}

func (HTTPProbe) Name() string { return proto.ProbeHTTP }

func (HTTPProbe) Run(task proto.Task) (proto.ProbeData, error) {
	timeout := timeoutOf(task, 15*time.Second)
	target := strings.TrimSpace(task.Target)
	if !strings.Contains(target, "://") {
		target = "http://" + target
	}
	u, err := parseURL(target)
	if err != nil {
		return proto.ProbeData{}, err
	}

	start := time.Now()
	var resolvedIP string
	dialer := &net.Dialer{Timeout: timeout}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err == nil {
				resolvedIP = remoteHost(conn)
			}
			return conn, err
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: false},
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return proto.ProbeData{}, err
	}
	req.Header.Set("User-Agent", "check-host-node/1.0 (+https://github.com/Sep121/check-host)")

	resp, err := client.Do(req)
	elapsed := ms(time.Since(start))
	if err != nil {
		return proto.ProbeData{}, err
	}
	defer resp.Body.Close()

	return proto.ProbeData{
		Method:     "http",
		StatusCode: resp.StatusCode,
		TimeMS:     elapsed,
		IP:         resolvedIP,
	}, nil
}

func parseURL(raw string) (string, error) {
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return "", fmt.Errorf("unsupported url %q", raw)
	}
	return raw, nil
}

// ---- TCP ----

// TCPProbe checks whether a TCP connection to host:port succeeds.
type TCPProbe struct{}

func (TCPProbe) Name() string { return proto.ProbeTCP }

func (TCPProbe) Run(task proto.Task) (proto.ProbeData, error) {
	host, err := normalizeHost(task.Target)
	if err != nil {
		return proto.ProbeData{}, err
	}
	port := task.Port
	if port <= 0 || port > 65535 {
		return proto.ProbeData{}, fmt.Errorf("invalid port %d", task.Port)
	}
	timeout := timeoutOf(task, 10*time.Second)

	start := time.Now()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, itoa(port)), timeout)
	elapsed := ms(time.Since(start))
	if err != nil {
		return proto.ProbeData{}, err
	}
	defer conn.Close()
	return proto.ProbeData{
		Method: "tcp",
		TimeMS: elapsed,
		IP:     remoteHost(conn),
	}, nil
}

// ---- UDP ----

// UDPProbe sends a small datagram and waits for any reply. Many public hosts
// don't answer arbitrary UDP payloads, so like check-host.net the node also
// treats a successful dial + write as a "reachable" signal when no reply comes
// (reported via method "udp-dial" vs "udp-reply").
type UDPProbe struct{}

func (UDPProbe) Name() string { return proto.ProbeUDP }

func (UDPProbe) Run(task proto.Task) (proto.ProbeData, error) {
	host, err := normalizeHost(task.Target)
	if err != nil {
		return proto.ProbeData{}, err
	}
	port := task.Port
	if port <= 0 || port > 65535 {
		return proto.ProbeData{}, fmt.Errorf("invalid port %d", task.Port)
	}
	timeout := timeoutOf(task, 10*time.Second)

	start := time.Now()
	conn, err := net.DialTimeout("udp", net.JoinHostPort(host, itoa(port)), timeout)
	if err != nil {
		return proto.ProbeData{}, err
	}
	defer conn.Close()
	ip := remoteHost(conn)

	conn.SetDeadline(time.Now().Add(timeout))
	payload := []byte("check-host-udp-probe\r\n")
	if _, err := conn.Write(payload); err != nil {
		return proto.ProbeData{}, err
	}
	buf := make([]byte, 1024)
	n, err := conn.Read(buf)
	elapsed := ms(time.Since(start))
	if err != nil {
		// dial+write succeeded but no reply: still evidence the port is open
		return proto.ProbeData{
			Method: "udp-dial",
			TimeMS: elapsed,
			IP:     ip,
		}, nil
	}
	_ = n
	return proto.ProbeData{
		Method: "udp-reply",
		TimeMS: elapsed,
		IP:     ip,
	}, nil
}

// ---- DNS ----

// DNSProbe resolves A records for the target hostname.
type DNSProbe struct{}

func (DNSProbe) Name() string { return proto.ProbeDNS }

func (DNSProbe) Run(task proto.Task) (proto.ProbeData, error) {
	host, err := normalizeHost(task.Target)
	if err != nil {
		return proto.ProbeData{}, err
	}
	timeout := timeoutOf(task, 10*time.Second)
	resolver := &net.Resolver{PreferGo: true}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	start := time.Now()
	addrs, err := resolver.LookupHost(ctx, host)
	elapsed := ms(time.Since(start))
	if err != nil {
		return proto.ProbeData{}, err
	}
	// keep only IPv4-ish entries first, but include everything
	return proto.ProbeData{
		Method:  "dns",
		Records: addrs,
		TimeMS:  elapsed,
		IP:      firstIPv4(addrs),
	}, nil
}

func firstIPv4(addrs []string) string {
	for _, a := range addrs {
		ip := net.ParseIP(a)
		if ip != nil && ip.To4() != nil {
			return a
		}
	}
	if len(addrs) > 0 {
		return addrs[0]
	}
	return ""
}
