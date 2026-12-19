package hub

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Sep121/check-host/internal/proto"
	"github.com/Sep121/check-host/internal/server/geo"
	"github.com/Sep121/check-host/internal/server/store"
)

func wsTestURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// TestEffectiveIPTrustsClaimsOnlyFromLocalPeers pins down the trust policy
// for client-supplied geo candidates: a node whose socket peer is already
// public cannot prove a different public IP, so its claim (and any XFF)
// must be ignored; behind NAT or on the server's own host the peer is
// loopback/private and the echo-detected claim is what makes geo work.
func TestEffectiveIPTrustsClaimsOnlyFromLocalPeers(t *testing.T) {
	const publicClaim = "198.51.100.9" // RFC 5737 documentation range

	tests := []struct {
		name       string
		peer       string // RemoteAddr host part
		publicIP   string // hello.PublicIP
		xff        string
		wantIP     string
		wantSource string
	}{
		{
			name:       "direct public peer ignores client-reported claim",
			peer:       "203.0.113.7",
			publicIP:   publicClaim,
			wantIP:     "203.0.113.7",
			wantSource: "conn",
		},
		{
			name:       "loopback peer accepts client-reported claim",
			peer:       "127.0.0.1",
			publicIP:   publicClaim,
			wantIP:     publicClaim,
			wantSource: "client-reported",
		},
		{
			name:       "private peer accepts client-reported claim",
			peer:       "10.20.30.40",
			publicIP:   publicClaim,
			wantIP:     publicClaim,
			wantSource: "client-reported",
		},
		{
			name:       "private claim falls through to XFF on loopback",
			peer:       "127.0.0.1",
			publicIP:   "192.168.1.5",
			xff:        publicClaim + ", 10.0.0.1",
			wantIP:     publicClaim,
			wantSource: "proxy-header",
		},
		{
			name:       "no usable claim on loopback falls back to conn",
			peer:       "127.0.0.1",
			publicIP:   "not-an-ip",
			wantIP:     "127.0.0.1",
			wantSource: "conn",
		},
		{
			name:       "public peer rejects both claim and XFF",
			peer:       "203.0.113.7",
			publicIP:   publicClaim,
			xff:        publicClaim,
			wantIP:     "203.0.113.7",
			wantSource: "conn",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/ws/node", nil)
			r.RemoteAddr = tt.peer + ":52344"
			if tt.xff != "" {
				r.Header.Set("X-Forwarded-For", tt.xff)
			}

			gotIP, gotSource := effectiveIP(proto.Hello{PublicIP: tt.publicIP}, r)
			if gotIP != tt.wantIP || gotSource != tt.wantSource {
				t.Errorf("effectiveIP() = (%q, %q), want (%q, %q)", gotIP, gotSource, tt.wantIP, tt.wantSource)
			}
		})
	}
}

// TestUnregisterKeepsReplacedConnection covers the fast-reconnect race: the
// deferred unregister of a dying connection must not evict the fresh one
// that already took its place in the live map.
func TestUnregisterKeepsReplacedConnection(t *testing.T) {
	h := &Hub{conns: map[string]*NodeConn{}}
	const id = "0123456789abcdef" // long enough for the log's [:8] slice
	old := &NodeConn{ID: id}
	fresh := &NodeConn{ID: id}

	// ordinary disconnect: the entry belongs to the caller
	h.conns[id] = old
	h.unregister(old)
	if _, ok := h.conns[id]; ok {
		t.Fatal("unregister(old) left the stale entry in the map")
	}

	// fast reconnect: fresh connection already replaced old; the old
	// handler's unregister must keep it
	h.conns[id] = fresh
	h.unregister(old)
	if h.conns[id] != fresh {
		t.Fatal("unregister(old) removed the replacement connection")
	}

	h.unregister(fresh)
	if _, ok := h.conns[id]; ok {
		t.Fatal("unregister(fresh) left the entry in the map")
	}
}

func isTimeoutErr(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) {
		return ne.Timeout()
	}
	return errors.Is(err, os.ErrDeadlineExceeded)
}

// TestKeepaliveSurvivesBeyondPongWaitOnPong reproduces the reported
// disconnect loop: a node that runs no task sends no results, only the
// automatic pongs answering the server's pings. Its read deadline must be
// refreshed by every pong, or it dies after pongWait despite healthy
// keepalives.
func TestKeepaliveSurvivesBeyondPongWaitOnPong(t *testing.T) {
	oldWait := pongWait
	pongWait = 700 * time.Millisecond
	defer func() { pongWait = oldWait }()

	errc := make(chan error, 1)
	up := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			errc <- err
			return
		}
		defer conn.Close()
		setKeepalive(conn) // the production wiring under test
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				errc <- err
				return
			}
		}
	}))
	defer srv.Close()

	c, _, err := websocket.DefaultDialer.Dial(wsTestURL(srv), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	// the idle node: no results, only pongs, written by one goroutine so
	// every client-side write stays serialized
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				_ = c.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
				c.Close()
				return
			case <-time.After(pongWait / 4):
				_ = c.WriteControl(websocket.PongMessage, nil, time.Now().Add(time.Second))
			}
		}
	}()

	time.Sleep(3 * pongWait) // well past pongWait
	close(stop)
	wg.Wait()

	select {
	case err := <-errc:
		if isTimeoutErr(err) {
			t.Fatalf("connection died of read timeout despite healthy pongs: %v", err)
		}
		if !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
			t.Fatalf("unexpected read error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("server handler never reported back")
	}
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

// TestHandleWSReconnectKeepsNewestConnection walks the reported scenario
// end to end through HandleWS: the same node reconnects before the old
// connection's handler has finished, then the old socket drops. The fresh
// connection must stay registered.
func TestHandleWSReconnectKeepsNewestConnection(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hubtest.db"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer st.Close()

	// every connection in this test arrives from loopback, so
	// geo.Resolver.Resolve stays on its private-IP placeholder path and
	// never touches the network
	h := New(st, geo.New())
	srv := httptest.NewServer(http.HandlerFunc(h.HandleWS))
	defer srv.Close()

	dial := func(hello proto.Hello) (*websocket.Conn, *proto.Welcome, error) {
		c, _, err := websocket.DefaultDialer.Dial(wsTestURL(srv), nil)
		if err != nil {
			return nil, nil, err
		}
		if err := c.WriteJSON(hello); err != nil {
			c.Close()
			return nil, nil, err
		}
		var w proto.Welcome
		if err := c.ReadJSON(&w); err != nil {
			c.Close()
			return nil, nil, err
		}
		return c, &w, nil
	}

	c1, w1, err := dial(proto.Hello{
		Type: proto.TypeHello, Version: "test", OS: "first-conn",
		Capabilities: []string{proto.ProbePing},
	})
	if err != nil {
		t.Fatalf("first dial: %v", err)
	}
	defer c1.Close()
	if w1.NodeID == "" {
		t.Fatalf("first welcome has no node id: %+v", w1)
	}

	// fast reconnect with the same node id (flaky-network scenario)
	c2, w2, err := dial(proto.Hello{
		Type: proto.TypeHello, Version: "test", OS: "second-conn",
		NodeID: w1.NodeID, Token: w1.Token,
		Capabilities: []string{proto.ProbePing},
	})
	if err != nil {
		t.Fatalf("second dial: %v", err)
	}
	defer c2.Close()
	if w2.NodeID != w1.NodeID {
		t.Fatalf("second welcome node id %q, want %q", w2.NodeID, w1.NodeID)
	}

	// the map holds the second connection only after its handler finished
	// the handshake (welcome is written before the map insert)
	waitFor(t, 2*time.Second, func() bool {
		for _, n := range h.LiveNodes() {
			if n.ID == w1.NodeID && n.OS == "second-conn" {
				return true
			}
		}
		return false
	})

	// old socket drops: its deferred unregister must not evict the fresh one
	c1.Close()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if h.ConnectedCount() == 0 {
			t.Fatal("closing the old connection dropped the fresh connection from the live map")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := h.ConnectedCount(); got != 1 {
		t.Fatalf("ConnectedCount = %d after old connection dropped, want 1", got)
	}

	// the fresh one still unregisters when it drops
	c2.Close()
	waitFor(t, 2*time.Second, func() bool { return h.ConnectedCount() == 0 })
}
