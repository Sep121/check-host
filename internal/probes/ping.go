package probes

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	probing "github.com/prometheus-community/pro-bing"

	"github.com/Sep121/check-host/internal/proto"
)

// PingProbe measures ICMP latency. Unprivileged (UDP) ICMP is tried first;
// when the OS refuses it but the process holds the rights (root on Linux,
// elevation on Windows), a privileged raw-socket retry runs — that is how
// donated nodes usually work — and only then does it fall back to timing
// TCP connects, so targets with closed ports still get honest ICMP results.
type PingProbe struct{}

func (PingProbe) Name() string { return proto.ProbePing }

func (PingProbe) Run(task proto.Task) (proto.ProbeData, error) {
	count := task.Count
	if count <= 0 || count > 10 {
		count = 4
	}
	timeout := timeoutOf(task, 15*time.Second)

	data, icmpErr := icmpPing(task.Target, count, timeout, false)
	if icmpErr == nil {
		data.Method = "icmp"
		return data, nil
	}
	// permission-style refusals are worth a privileged retry: nodes donate
	// their machine and very often run the agent as root (systemd units,
	// our installers, WSL root) — check-host.net nodes do the same.
	if looksLikePermissionDenied(icmpErr) {
		if data, err := icmpPing(task.Target, count, timeout, true); err == nil {
			data.Method = "icmp"
			return data, nil
		}
	}
	data, tcpErr := tcpPing(task.Target, count, timeout)
	if tcpErr == nil {
		data.Method = "tcp-ping"
		return data, nil
	}
	return proto.ProbeData{}, fmt.Errorf("icmp: %v; tcp fallback: %v", icmpErr, tcpErr)
}

// looksLikePermissionDenied matches the OS-level refusals that a privileged
// (raw-socket) retry could actually cure.
func looksLikePermissionDenied(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, marker := range []string{
		"permission denied",    // Linux / pro-bing UDP socket
		"not permitted",        // EPERM wording
		"operation not allowed", // EPERM wording (netlink)
		"access is denied",     // Windows
		"no implementation for it exists", // Windows: UDP ICMP sockets disabled
	} {
		if strings.Contains(strings.ToLower(msg), marker) {
			return true
		}
	}
	return false
}

func icmpPing(target string, count int, timeout time.Duration, privileged bool) (proto.ProbeData, error) {
	pinger := probing.New(target)
	pinger.Count = count
	pinger.Timeout = timeout
	pinger.SetPrivileged(privileged)
	pinger.Interval = 200 * time.Millisecond

	if err := pinger.Run(); err != nil {
		return proto.ProbeData{}, err
	}
	stats := pinger.Statistics()
	if stats.PacketsRecv == 0 {
		return proto.ProbeData{}, fmt.Errorf("all %d packets lost", stats.PacketsSent)
	}
	return proto.ProbeData{
		Received: stats.PacketsRecv,
		Total:    stats.PacketsSent,
		MinMS:    ms(stats.MinRtt),
		AvgMS:    ms(stats.AvgRtt),
		MaxMS:    ms(stats.MaxRtt),
		IP:       stats.IPAddr.String(),
	}, nil
}

// tcpPing times successful TCP connects; RTT of a connect approximates latency.
func tcpPing(target string, count int, timeout time.Duration) (proto.ProbeData, error) {
	ports := []string{"443", "80"}
	var (
		mu      sync.Mutex
		times   []float64
		ip      string
		lastErr error
	)
	var wg sync.WaitGroup
	// one series per port, keep whichever produced at least one success
	for _, port := range ports {
		wg.Add(1)
		go func(port string) {
			defer wg.Done()
			for i := 0; i < count; i++ {
				start := time.Now()
				conn, err := net.DialTimeout("tcp", net.JoinHostPort(target, port), timeout/2)
				elapsed := ms(time.Since(start))
				if err != nil {
					lastErr = err
					continue
				}
				mu.Lock()
				times = append(times, elapsed)
				if ip == "" {
					ip = remoteHost(conn)
				}
				mu.Unlock()
				conn.Close()
				time.Sleep(200 * time.Millisecond)
			}
		}(port)
	}
	wg.Wait()

	if len(times) == 0 {
		return proto.ProbeData{}, lastErr
	}
	sum := 0.0
	min, max := times[0], times[0]
	for _, t := range times {
		sum += t
		if t < min {
			min = t
		}
		if t > max {
			max = t
		}
	}
	return proto.ProbeData{
		Received: len(times),
		Total:    count,
		MinMS:    min,
		AvgMS:    sum / float64(len(times)),
		MaxMS:    max,
		IP:       ip,
	}, nil
}
