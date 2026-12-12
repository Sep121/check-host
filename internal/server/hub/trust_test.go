package hub

import (
	"path/filepath"
	"testing"

	"github.com/sinaspooler/check-host/internal/proto"
	"github.com/sinaspooler/check-host/internal/server/store"
)

func TestApprovedXrayNode(t *testing.T) {
	tests := []struct {
		name string
		id   string
		list string
		want bool
	}{
		{name: "listed", id: "node-a", list: "node-a,node-b", want: true},
		{name: "trims list entries", id: "node-b", list: " node-a, node-b ", want: true},
		{name: "not listed", id: "node-c", list: "node-a,node-b"},
		{name: "empty list", id: "node-a"},
		{name: "empty id cannot be approved", list: "node-a,,node-b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := approvedXrayNode(tt.id, tt.list); got != tt.want {
				t.Errorf("approvedXrayNode(%q, %q) = %t, want %t", tt.id, tt.list, got, tt.want)
			}
		})
	}
}

func TestPickNodesRestrictsXrayToTrustedIDs(t *testing.T) {
	t.Setenv("XRAY_TRUSTED_NODE_IDS", " trusted-xray ")

	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ids := []string{"trusted-xray", "untrusted-xray"}
	connections := make(map[string]*NodeConn, len(ids))
	for _, id := range ids {
		if err := st.PutNode(store.Node{ID: id, Status: "active"}); err != nil {
			t.Fatalf("put node %q: %v", id, err)
		}
		connections[id] = &NodeConn{ID: id, Capabilities: map[string]bool{proto.ProbeXray: true, "http": true}}
	}
	h := &Hub{conns: connections, store: st}

	got := h.PickNodes(proto.ProbeXray, len(ids), true)
	if len(got) != 1 || got[0].ID != "trusted-xray" {
		t.Fatalf("PickNodes(xray) returned %v, want only trusted-xray", nodeIDs(got))
	}

	// The trust list is specific to Xray; other probes retain normal selection.
	got = h.PickNodes("http", len(ids), true)
	if len(got) != len(ids) {
		t.Fatalf("PickNodes(http) returned %v, want both nodes", nodeIDs(got))
	}
}

func nodeIDs(nodes []*NodeConn) []string {
	ids := make([]string, len(nodes))
	for i, node := range nodes {
		ids[i] = node.ID
	}
	return ids
}
