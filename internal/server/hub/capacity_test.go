package hub

import (
	"github.com/sinaspooler/check-host/internal/proto"
	"testing"
)

func TestCapacityUsesTaskIdentityAndOriginalConnection(t *testing.T) {
	old := &NodeConn{ID: "node", send: make(chan []byte, 10)}
	h := &Hub{conns: map[string]*NodeConn{"node": old}}
	for _, id := range []string{"a", "b", "c", "d"} {
		if !h.SendTask(old, proto.Task{TaskID: id}) {
			t.Fatal("send", id)
		}
	}
	if h.SendTask(old, proto.Task{TaskID: "e"}) {
		t.Fatal("exceeded capacity")
	}
	h.ReleaseTask("node", "forged")
	if old.Busy != 4 {
		t.Fatal("forged result freed capacity")
	}
	h.ReleaseTask("node", "a")
	h.ReleaseTask("node", "a")
	if old.Busy != 3 {
		t.Fatalf("duplicate release: %d", old.Busy)
	}
	fresh := &NodeConn{ID: "node", send: make(chan []byte, 10)}
	h.conns["node"] = fresh
	if h.SendTask(old, proto.Task{TaskID: "stale"}) {
		t.Fatal("sent to stale socket")
	}
	if !h.SendTask(fresh, proto.Task{TaskID: "fresh"}) {
		t.Fatal("fresh send failed")
	}
	h.ReleaseTask("node", "b")
	if fresh.Busy != 1 || old.Busy != 2 {
		t.Fatalf("old=%d fresh=%d", old.Busy, fresh.Busy)
	}
}
