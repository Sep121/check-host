package probes

// xray_selftest_test.go proves the xray probe machinery end to end without
// any external server: the test boots a second Xray-core process as a local
// VLESS server (inbound vless+tcp, security none, outbound freedom — the
// simplest possible tunnel), hands probes.Run a vless:// share link pointing
// at it, and asserts a real delay measurement comes back.
//
// The probe's measure URL (xrayMeasureURL = http://www.gstatic.com/generate_204)
// is routed to a canned local responder by the server-side config's routing
// rules, so the whole round trip — SOCKS inbound -> vless outbound -> vless
// inbound -> http outbound -> canned 204 — stays on 127.0.0.1. No internet
// is needed for the measurement itself; the only network dependency is the
// one-time Xray-core binary download (FindCore/EnsureCore), which also
// reuses a previously downloaded binary from the node config folder.
//
// The same binary serves both roles (client core inside probes.Run and the
// test's server core), exactly like a donated node would run it.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sep121/check-host/internal/proto"
	"github.com/Sep121/check-host/internal/xray"
)

const selftestUUID = "b831381d-6324-4d53-ad4f-8cda48b30811"

func TestXraySelftestLoopback(t *testing.T) {
	// The first run may download the core from GitHub (up to ~30s on slow
	// links); 120s leaves room for download + tunnel boot + measurement.
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// register the built-in probes first — cmd/client does this in main,
	// and Run("xray") only resolves through the registry.
	Builtins()

	// 1. locate the core: pre-downloaded in the config folder, or download
	// the latest XTLS/Xray-core release (the production lookup, not a stub).
	core, err := xray.FindCore(ctx, *xrayPathFlag)
	if err != nil {
		// environment-dependent: needs a core binary (or GitHub reachability).
		// CI runners get rate-limited (403) on the releases API, so skip
		// instead of failing the whole suite.
		t.Skipf("xray core unavailable (GitHub download failed and no pre-downloaded binary in %s), skipping selftest: %v", xray.CoreDir(), err)
	}
	t.Logf("xray core: %s", core)

	proxyLn := startSelftest204Proxy(t)
	vlessPort := freeSelftestPort(t)
	startSelftestVLESSServer(t, ctx, core, vlessPort, proxyLn.Addr().(*net.TCPAddr).Port)

	// 2. the share link: plain vless over tcp, no security. encryption=none
	// must be explicit — Xray-core >= 26.11.9 rejects a vless outbound whose
	// users carry no encryption field ("please add/set encryption:none"),
	// and BuildOutboundFromConfig omits the field for links that lack the
	// encryption parameter.
	link := fmt.Sprintf("vless://%s@127.0.0.1:%d?security=none&type=tcp&encryption=none", selftestUUID, vlessPort)
	if _, err := xray.ParseShareLink(link); err != nil {
		t.Fatalf("selftest link does not parse: %v", err)
	}

	// 3. run the real probe, exactly as the dispatcher would call it
	data, err := Run(proto.Task{
		Type:      proto.TypeTask,
		TaskID:    "selftest",
		CheckID:   "selftest",
		Probe:     "xray",
		Target:    link,
		TimeoutMs: 90_000,
	})
	if err != nil {
		t.Fatalf("xray probe failed against a local vless tunnel: %v", err)
	}

	// OK=true (err==nil above), TimeMS>0 (real delay through the tunnel),
	// StatusCode>=200 (the 204 seen from inside the tunnel).
	if data.Method != proto.ProbeXray {
		t.Errorf("Method = %q, want %q", data.Method, proto.ProbeXray)
	}
	if data.TimeMS <= 0 {
		t.Errorf("TimeMS = %v, want > 0 (real delay measured through the tunnel)", data.TimeMS)
	}
	if data.StatusCode < 200 {
		t.Errorf("StatusCode = %d, want >= 200", data.StatusCode)
	}
	if data.IP != "127.0.0.1" {
		t.Errorf("IP = %q, want the config's server 127.0.0.1", data.IP)
	}
	t.Logf("xray selftest: TimeMS=%.3fms StatusCode=%d IP=%s", data.TimeMS, data.StatusCode, data.IP)
}

// freeSelftestPort grabs a free loopback port.
func freeSelftestPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find free port: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startSelftest204Proxy runs the canned responder the tunneled measure
// request lands on. Xray's http outbound either tunnels via CONNECT or sends
// the port-80 request in HTTP/1.1 absolute form — both are answered with a
// canned 204, so no internet host is ever contacted.
func startSelftest204Proxy(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for canned 204 responder: %v", err)
	}
	done := make(chan struct{})
	go func() {
		close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveSelftest204Conn(conn)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return ln
}

const selftest204Response = "HTTP/1.1 204 No Content\r\nConnection: keep-alive\r\n\r\n"

// selftestServerRTT delays the canned answer: a warm loopback tunnel round
// trip completes below the ~0.5-1ms granularity of the Windows clock, which
// would make the genuinely measured delay read as TimeMS=0. A 10ms server
// response time keeps the measured value (still really seen through the
// tunnel, end to end) above clock resolution on every platform.
const selftestServerRTT = 10 * time.Millisecond

func serveSelftest204Conn(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	for {
		if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
			return
		}
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "CONNECT"):
			if !drainSelftestHeaders(br) {
				return
			}
			if _, err := conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
				return
			}
		case strings.HasPrefix(upper, "GET "), strings.HasPrefix(upper, "HEAD "), strings.HasPrefix(upper, "POST "):
			if !drainSelftestHeaders(br) {
				return
			}
			time.Sleep(selftestServerRTT)
			if _, err := conn.Write([]byte(selftest204Response)); err != nil {
				return
			}
		default:
			return // not an HTTP request stream we understand
		}
	}
}

func drainSelftestHeaders(br *bufio.Reader) bool {
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return false
		}
		if line == "\r\n" || line == "\n" {
			return true
		}
	}
}

// startSelftestVLESSServer boots a second Xray-core process as the tunnel's
// server side: inbound vless+tcp (security none) on 127.0.0.1:vlessPort,
// freedom outbound as the default route, and routing rules that send the
// probe's measure target (gstatic.com / any port-80 destination) to the
// canned local responder instead of the internet.
func startSelftestVLESSServer(t *testing.T, ctx context.Context, core string, vlessPort, proxyPort int) {
	t.Helper()

	cfg := map[string]any{
		"log": map[string]any{"loglevel": "warning"},
		"inbounds": []any{map[string]any{
			"listen":   "127.0.0.1",
			"port":     vlessPort,
			"protocol": "vless",
			"settings": map[string]any{
				"decryption": "none",
				"clients":    []any{map[string]any{"id": selftestUUID, "level": 0}},
			},
		}},
		"outbounds": []any{
			map[string]any{
				"tag":      "selftest204",
				"protocol": "http",
				"settings": map[string]any{"servers": []any{map[string]any{
					"address": "127.0.0.1", "port": proxyPort,
				}}},
			},
			map[string]any{"protocol": "freedom", "tag": "direct"},
		},
		"routing": map[string]any{"rules": []any{
			map[string]any{"type": "field", "domain": []string{"gstatic.com"}, "outboundTag": "selftest204"},
			map[string]any{"type": "field", "port": "80", "outboundTag": "selftest204"},
		}},
	}
	buf, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal server config: %v", err)
	}
	cfgPath := filepath.Join(t.TempDir(), "xray-selftest-server.json")
	if err := os.WriteFile(cfgPath, buf, 0o600); err != nil {
		t.Fatalf("write server config: %v", err)
	}

	cmd := exec.CommandContext(ctx, core, "run", "-c", cfgPath)
	cmd.Stdout = &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start xray server core (%s): %v", core, err)
	}
	// Same broadcast pattern as the probe itself (internal/probes/xray.go):
	// the single cmd.Wait() result lands on waitErrCh, exitCh is closed after
	// it. A plain send-once channel consumed by the exit check below would
	// leave the cleanup's <-waitCh blocking forever when the server core dies
	// at startup.
	waitErrCh := make(chan error, 1)
	exitCh := make(chan struct{})
	go func() {
		waitErrCh <- cmd.Wait()
		close(exitCh)
	}()
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-exitCh
	})

	// wait until the vless inbound accepts connections; bail early if the
	// core exited (bad config, port conflict, ...)
	addr := net.JoinHostPort("127.0.0.1", fmt.Sprint(vlessPort))
	deadline := time.Now().Add(15 * time.Second)
	for {
		select {
		case <-exitCh:
			werr := <-waitErrCh // buffered before close; cannot block
			t.Fatalf("xray server core exited before opening the vless inbound: %v; stderr: %s", werr, tailSelftest(stderr, 800))
		default:
		}
		conn, derr := net.DialTimeout("tcp", addr, 250*time.Millisecond)
		if derr == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("vless inbound %s did not open; stderr: %s", addr, tailSelftest(stderr, 800))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func tailSelftest(buf *bytes.Buffer, n int) string {
	s := strings.TrimSpace(buf.String())
	if len(s) > n {
		s = s[len(s)-n:]
	}
	return s
}
