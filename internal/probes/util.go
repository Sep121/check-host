package probes

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/Sep121/check-host/internal/proto"
)

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000.0 }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func timeoutOf(task proto.Task, def time.Duration) time.Duration {
	if task.TimeoutMs > 0 {
		return time.Duration(task.TimeoutMs) * time.Millisecond
	}
	return def
}

func remoteHost(conn net.Conn) string {
	if addr, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		return addr.IP.String()
	}
	host, _, err := net.SplitHostPort(conn.RemoteAddr().String())
	if err != nil {
		return ""
	}
	return host
}

// normalizeHost cleans a hostname/IP target.
func normalizeHost(target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", errors.New("empty target")
	}
	// strip a scheme if the caller included one
	if strings.Contains(target, "://") {
		u, err := url.Parse(target)
		if err == nil && u.Host != "" {
			host := u.Host
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			return host, nil
		}
		return "", fmt.Errorf("bad host %q", target)
	}
	// strip a trailing :port for tcp/udp style targets when present
	if h, _, err := net.SplitHostPort(target); err == nil && h != "" {
		return h, nil
	}
	return target, nil
}
