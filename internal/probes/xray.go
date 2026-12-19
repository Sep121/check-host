package probes

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"

	"github.com/Sep121/check-host/internal/proto"
	"github.com/Sep121/check-host/internal/xray"
)

// xrayPathFlag lives here (not in cmd/client) so the client's -h shows it
// without touching main: cmd/client imports this package, so the flag
// registers at init. CH_XRAY_PATH seeds the default.
var xrayPathFlag = flag.String("xray-path", os.Getenv("CH_XRAY_PATH"), "path to the Xray-core binary (env: CH_XRAY_PATH)")

const (
	xrayMeasureURL   = "http://www.gstatic.com/generate_204"
	xrayMeasureTries = 2
	xrayHTTPTimeout  = 15 * time.Second
	xraySocksWait    = 10 * time.Second
	xrayStderrTail   = 400 // characters of stderr kept for error messages
)

// XrayProbe boots a throwaway local Xray-core with the task's share link and
// measures real latency through the tunnel — check-host.net style config
// testing. The node runs whatever target the dispatcher validated and sent,
// loopback included.
type XrayProbe struct{}

func (XrayProbe) Name() string { return proto.ProbeXray }

func (XrayProbe) Run(task proto.Task) (proto.ProbeData, error) {
	timeout := timeoutOf(task, 45*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// 1. locate the core (downloads the latest release on first use)
	core, err := xray.FindCore(ctx, *xrayPathFlag)
	if err != nil {
		return proto.ProbeData{}, err
	}

	// 2. grab a free loopback port for the throwaway SOCKS inbound
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return proto.ProbeData{}, err
	}
	socksPort := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	// 3. write the run config
	cfgFile, err := xray.WriteRunConfig(task.Target, socksPort)
	if err != nil {
		return proto.ProbeData{}, err
	}

	// 4. start Xray-core with buffered output for error messages
	cmd := exec.CommandContext(ctx, core, "run", "-c", cfgFile)
	stderr := &lockedBuffer{}
	cmd.Stdout = &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		os.Remove(cfgFile)
		return proto.ProbeData{}, fmt.Errorf("start %s: %v", core, err)
	}
	// The single cmd.Wait() result travels on waitErrCh (buffered, taken by
	// whoever needs the error message); exitCh is closed right after and
	// acts as a broadcast — selecting on a closed channel consumes nothing,
	// so any number of observers can watch for the exit without stealing the
	// one Wait result from each other. A single send-once channel here
	// deadlocked: waitSocks consumed the result, and the cleanup defer below
	// then blocked on it forever, wedging a task worker and leaking cfgFile.
	waitErrCh := make(chan error, 1)
	exitCh := make(chan struct{})
	go func() {
		waitErrCh <- cmd.Wait()
		close(exitCh)
	}()
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-exitCh // fires even when waitSocks already took the Wait error
		_ = os.Remove(cfgFile)
	}()

	// 5-6. wait until the SOCKS inbound accepts connections
	socksAddr := net.JoinHostPort("127.0.0.1", itoa(socksPort))
	if err := waitSocks(ctx, socksAddr, exitCh, waitErrCh, stderr); err != nil {
		return proto.ProbeData{}, err
	}

	// 7. measure real delay through the tunnel
	minMS, status, err := measureThroughTunnel(ctx, socksAddr)
	if err != nil {
		return proto.ProbeData{}, err
	}

	// 8. IP reports the config's server per the ProbeData contract; cheap
	// re-parse, no extra validation.
	host := ""
	if cfg, perr := xray.ParseShareLink(task.Target); perr == nil {
		host = cfg.Host
	}
	return proto.ProbeData{
		Method:     "xray",
		TimeMS:     minMS,
		StatusCode: status,
		IP:         host,
	}, nil
}

// waitSocks dials the SOCKS inbound until Xray-core has opened it, bailing
// out early if the process exited (with a stderr tail) or the task timed out.
// exitCh is a broadcast (closed after the single cmd.Wait() result is
// deposited on waitErrCh), so observing the exit here leaves the result
// intact for other waiters and never consumes it.
func waitSocks(ctx context.Context, socksAddr string, exitCh <-chan struct{}, waitErrCh <-chan error, stderr *lockedBuffer) error {
	exited := func(err error) error {
		return fmt.Errorf("xray exited before opening the socks port: %v; stderr tail: %s", err, stderr.tail(xrayStderrTail))
	}
	deadline := time.Now().Add(xraySocksWait)
	for {
		select {
		case <-exitCh:
			return exited(<-waitErrCh) // buffered before close; cannot block
		default:
		}
		conn, err := net.DialTimeout("tcp", socksAddr, 250*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("xray socks port %s did not open within %s; stderr tail: %s",
				socksAddr, xraySocksWait, stderr.tail(xrayStderrTail))
		}
		select {
		case <-exitCh:
			return exited(<-waitErrCh) // buffered before close; cannot block
		case <-ctx.Done():
			return fmt.Errorf("task timed out while waiting for the xray socks port; stderr tail: %s", stderr.tail(xrayStderrTail))
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// measureThroughTunnel does two generate_204 round trips through the tunnel
// and reports the faster one — the delay as really seen from the node.
func measureThroughTunnel(ctx context.Context, socksAddr string) (float64, int, error) {
	dialer, err := proxy.SOCKS5("tcp", socksAddr, nil, proxy.Direct)
	if err != nil {
		return 0, 0, err
	}
	// proxy.SOCKS5's return value implements ContextDialer
	contextDialer, ok := dialer.(proxy.ContextDialer)
	if !ok {
		return 0, 0, fmt.Errorf("socks5 dialer does not support DialContext")
	}
	client := &http.Client{
		Timeout:   xrayHTTPTimeout,
		Transport: &http.Transport{DialContext: contextDialer.DialContext},
	}

	minMS := math.MaxFloat64
	status := 0
	var lastErr error
	for i := 0; i < xrayMeasureTries; i++ {
		start := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, xrayMeasureURL, nil)
		if err != nil {
			return 0, 0, err
		}
		req.Header.Set("User-Agent", "check-host-node/1.0 (+https://github.com/Sep121/check-host)")
		resp, err := client.Do(req)
		elapsed := ms(time.Since(start))
		if err != nil {
			lastErr = err
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		if elapsed < minMS {
			minMS = elapsed
		}
		status = resp.StatusCode
	}
	if status == 0 {
		return 0, 0, fmt.Errorf("tunnel request failed %d times; last error: %v", xrayMeasureTries, lastErr)
	}
	return minMS, status, nil
}

// lockedBuffer is a concurrency-safe bytes.Buffer: os/exec streams process
// output from its own goroutines while the probe reads stderr tails.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// tail returns the last n characters, whitespace-trimmed.
func (b *lockedBuffer) tail(n int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := strings.TrimSpace(b.buf.String())
	if len(s) > n {
		s = s[len(s)-n:]
	}
	return s
}
