package probes

// xray_deadlock_test.go is the regression test for the waitCh deadlock: when
// Xray-core exits before opening the SOCKS inbound (e.g. a share link the
// core rejects at startup), waitSocks consumed the single cmd.Wait() result
// and the run-defer's <-waitCh blocked forever — probes.Run never returned,
// wedging a task worker (cmd/client/main.go's 4-slot semaphore) and leaking
// the credentials-bearing run-*.json config.
//
// The poison link (empty vless UUID) is verified against real Xray-core to
// fail config load at startup: "common/uuid: invalid UUID: " — the core exits
// before ever opening the socks port, so waitSocks takes the exit branch.
//
// The whole test runs against an isolated CH_CONFIG_DIR (t.TempDir), so even
// a failing run cannot leak run configs into the node's real config folder.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sep121/check-host/internal/proto"
	"github.com/Sep121/check-host/internal/xray"
)

// TestXrayCoreEarlyExitDoesNotDeadlock runs the probe against a share link
// that parses fine but makes Xray-core exit at startup, and asserts Run
// returns promptly with the exit error and removes its run config.
func TestXrayCoreEarlyExitDoesNotDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	Builtins()

	// The poison link: empty vless UUID. ParseShareLink accepts it (the node
	// runs whatever the dispatcher sends; validation is server-side), but
	// Xray-core rejects the generated outbound at startup — verified against
	// Xray 26.11.9: "Failed to start: ... common/uuid: invalid UUID: ".
	link := "vless://@127.0.0.1:1?security=none&type=tcp"
	if _, err := xray.ParseShareLink(link); err != nil {
		t.Fatalf("poison link does not parse: %v", err)
	}

	// Isolate the config dir before resolving the core, so WriteRunConfig
	// lands in a throwaway folder that t.TempDir removes even on failure.
	// A core resolved before the override must then be copied into the
	// isolated CoreDir, or FindCore inside Run would download it again.
	isolated := t.TempDir()
	if *xrayPathFlag == "" {
		core, err := xray.FindCore(ctx, "") // real config dir / one-time download
		if err != nil {
			// environment-dependent: needs a core binary (or GitHub reachability).
			// CI runners get rate-limited (403) on the releases API, so skip
			// instead of failing the whole suite.
			t.Skipf("xray core unavailable, skipping deadlock regression test: %v", err)
		}
		coreDir := filepath.Join(isolated, "xray")
		if err := os.MkdirAll(coreDir, 0o700); err != nil {
			t.Fatalf("mkdir isolated core dir: %v", err)
		}
		dst := filepath.Join(coreDir, filepath.Base(core))
		buf, rerr := os.ReadFile(core)
		if rerr != nil {
			t.Fatalf("read core binary: %v", rerr)
		}
		if werr := os.WriteFile(dst, buf, 0o755); werr != nil {
			t.Fatalf("copy core into isolated dir: %v", werr)
		}
	}
	t.Setenv("CH_CONFIG_DIR", isolated)

	// Sanity: no run configs in the isolated dir before the call.
	runConfigsBefore, err := filepath.Glob(filepath.Join(isolated, "xray", "run-*.json"))
	if err != nil {
		t.Fatalf("glob run configs: %v", err)
	}
	if len(runConfigsBefore) != 0 {
		t.Fatalf("isolated CoreDir not empty: %v", runConfigsBefore)
	}

	// Run the probe with a watchdog: on the pre-fix code Run never returned
	// (the defer's <-waitCh blocked on the channel waitSocks had drained),
	// so this select is what turns the deadlock into a test failure.
	type runResult struct {
		data    proto.ProbeData
		err     error
		elapsed time.Duration
	}
	done := make(chan runResult, 1)
	watchdog := 45 * time.Second
	start := time.Now()
	go func() {
		data, err := Run(proto.Task{
			Type:      proto.TypeTask,
			TaskID:    "deadlock-regression",
			CheckID:   "deadlock-regression",
			Probe:     "xray",
			Target:    link,
			TimeoutMs: 30_000,
		})
		done <- runResult{data, err, time.Since(start)}
	}()

	var res runResult
	select {
	case res = <-done:
	case <-time.After(watchdog):
		t.Fatalf("DEADLOCK: probes.Run did not return within %s (task timeout 30s): "+
			"the cleanup still waits on a cmd.Wait result waitSocks already consumed", watchdog)
	}

	if res.err == nil {
		t.Fatalf("probe succeeded against a config Xray-core rejects at startup; want an error")
	}
	if res.elapsed > 20*time.Second {
		t.Errorf("Run took %s to return; should return as soon as the core exits", res.elapsed)
	}
	// waitSocks must have taken the process-exit branch, not the 10s socks
	// deadline or the task timeout.
	if !strings.Contains(res.err.Error(), "exited before opening the socks port") {
		t.Errorf("error = %q, want the core-exit error from waitSocks", res.err)
	}

	// The credentials-bearing run config must be gone after Run returns.
	runConfigsAfter, err := filepath.Glob(filepath.Join(isolated, "xray", "run-*.json"))
	if err != nil {
		t.Fatalf("glob run configs: %v", err)
	}
	if len(runConfigsAfter) != 0 {
		t.Errorf("run config leaked in CoreDir: %v (os.Remove skipped by the cleanup path)", runConfigsAfter)
	}
	t.Logf("ok: Run returned in %s with error: %s", res.elapsed, firstLine(res.err.Error()))
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return fmt.Sprintf("%s", s)
}
