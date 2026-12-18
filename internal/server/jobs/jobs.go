// Package jobs creates checks, fans tasks out to connected nodes and
// aggregates their results into a stored report.
package jobs

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sinaspooler/check-host/internal/proto"
	"github.com/sinaspooler/check-host/internal/server/geo"
	"github.com/sinaspooler/check-host/internal/server/hub"
	"github.com/sinaspooler/check-host/internal/server/store"
	"github.com/sinaspooler/check-host/internal/server/validate"
	"github.com/sinaspooler/check-host/internal/xray"
)

const (
	defaultMaxNodes = 30
	checkDeadline   = 45 * time.Second
	// xrayDeadline is longer: a tunneled request may include TLS + proxy
	// handshakes on slow donated nodes.
	xrayDeadline   = 120 * time.Second
	trialPromotion = 3 // successful tasks before a trial node goes public
)

// ErrNoNodes is returned when no live node can serve a check.
var ErrNoNodes = errors.New("no connected nodes can run this check right now — ask people to donate nodes!")

// Dispatcher owns the check lifecycle.
type Dispatcher struct {
	store *store.Store
	hub   *hub.Hub
	gr    *geo.Resolver

	mu      sync.Mutex
	watched map[string]bool // checks whose deadline timer is armed
}

// New wires a dispatcher to hub, store and the geo resolver.
func New(st *store.Store, h *hub.Hub, gr *geo.Resolver) *Dispatcher {
	d := &Dispatcher{store: st, hub: h, gr: gr, watched: map[string]bool{}}
	h.SetResultHandler(d.onResult)
	return d
}

// Create runs a new check across the fleet and returns its id plus the
// assigned nodes. includeTrial lets fresh nodes participate too.
func (d *Dispatcher) Create(probe, target string, port, maxNodes int, includeTrial bool) (store.Check, []string, error) {
	// tcp/udp accept the port embedded in the target ("host:port") when no
	// explicit port was given — the UI sends `1.1.1.1:22` this way.
	if port == 0 && (probe == proto.ProbeTCP || probe == proto.ProbeUDP) {
		if h, p, err := net.SplitHostPort(strings.TrimSpace(target)); err == nil && h != "" {
			if pp, perr := strconv.Atoi(p); perr == nil && pp > 0 && pp <= 65535 {
				target, port = h, pp
			}
		}
	}
	if err := validate.Check(probe, target, port); err != nil {
		return store.Check{}, nil, err
	}
	deadline, timeoutMs := checkDeadline, 30000
	if probe == proto.ProbeXray {
		deadline, timeoutMs = xrayDeadline, 60000
	}
	if maxNodes <= 0 || maxNodes > defaultMaxNodes {
		maxNodes = defaultMaxNodes
	}

	nodes := d.hub.PickNodes(probe, maxNodes, includeTrial)
	if len(nodes) == 0 {
		return store.Check{}, nil, ErrNoNodes
	}

	id := newID()
	check := store.Check{
		ID:        id,
		Probe:     probe,
		Target:    target,
		MaxNodes:  maxNodes,
		Status:    "in-progress",
		CreatedAt: time.Now().UTC(),
	}
	if probe == proto.ProbeXray {
		d.attachXrayMeta(&check, target)
	}
	if err := d.store.PutCheck(check); err != nil {
		return check, nil, err
	}

	assigned := make([]string, 0, len(nodes))
	for _, c := range nodes {
		task := proto.Task{
			Type:      proto.TypeTask,
			TaskID:    newID(),
			CheckID:   id,
			Probe:     probe,
			Target:    target,
			Port:      port,
			Count:     4,
			TimeoutMs: timeoutMs,
		}
		if err := d.store.PutTask(id, c.ID, store.TaskRow{NodeID: c.ID, TaskID: task.TaskID, Status: "pending"}); err != nil {
			log.Printf("jobs: put task failed: %v", err)
			continue
		}
		if !d.hub.SendTask(c, task) {
			d.store.PutTask(id, c.ID, store.TaskRow{NodeID: c.ID, TaskID: task.TaskID, Status: "error"})
			continue
		}
		_ = d.store.PutTask(id, c.ID, store.TaskRow{NodeID: c.ID, TaskID: task.TaskID, Status: "sent"})
		assigned = append(assigned, c.ID)
	}

	d.armDeadline(id, deadline)
	return check, assigned, nil
}

// attachXrayMeta parses the share link and stores its display metadata
// (endpoint, resolved server IP, location) on the check. Metadata is
// best-effort: a failure here must never fail the check itself.
func (d *Dispatcher) attachXrayMeta(check *store.Check, target string) {
	cfg, err := xray.ParseShareLink(target)
	if err != nil {
		log.Printf("jobs: xray meta parse failed: %v", err)
		return
	}
	ip := ""
	addrs, err := net.LookupHost(cfg.Host)
	if err != nil {
		log.Printf("jobs: xray meta lookup %s failed: %v", cfg.Host, err)
	} else {
		ip = firstIPv4(addrs)
	}
	loc := d.gr.Resolve(ip)
	check.Xray = &store.XrayServer{
		Protocol: cfg.Protocol,
		Host:     cfg.Host,
		Port:     cfg.Port,
		IP:       ip,
		Location: loc,
		Remark:   cfg.Remark,
	}
}

// firstIPv4 picks the first IPv4 address, falling back to the first entry
// (same pattern as internal/probes).
func firstIPv4(addrs []string) string {
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
			return a
		}
	}
	if len(addrs) > 0 {
		return addrs[0]
	}
	return ""
}

// DisplayTarget is the log-safe display form of a check target: xray share
// links carry credentials (UUID/password) and must never hit the logs
// verbatim, so they render as protocol://host:port#remark.
func DisplayTarget(c store.Check) string {
	if c.Probe == proto.ProbeXray {
		return xrayDisplay(c.Xray, c.Target)
	}
	return c.Target
}

// xrayDisplay renders a safe display target for xray checks: the config's
// protocol://host:port plus remark, never the link's UUID/password. The
// full share link stays only in the stored check and is not exposed via
// the public GET report.
func xrayDisplay(meta *store.XrayServer, fallback string) string {
	if meta == nil || meta.Host == "" {
		return fallback
	}
	out := fmt.Sprintf("%s://%s:%d", meta.Protocol, meta.Host, meta.Port)
	if meta.Remark != "" {
		out += "#" + meta.Remark
	}
	return out
}

// onResult consumes one node result.
func (d *Dispatcher) onResult(nodeID string, res proto.TaskResult) {
	tasks, err := d.store.GetTasks(res.CheckID)
	if err != nil {
		return
	}
	var existing *store.TaskRow
	for i := range tasks {
		if tasks[i].NodeID == nodeID {
			existing = &tasks[i]
			break
		}
	}
	if existing == nil {
		return // unknown/stale task (node reconnected mid-check, ...)
	}

	status := "done"
	if !res.OK {
		status = "error"
	}
	buf, _ := json.Marshal(res)
	existing.Status = status
	existing.ResultJSON = buf
	_ = d.store.PutTask(res.CheckID, nodeID, *existing)

	d.bumpNode(nodeID, res.OK)
	d.maybeFinish(res.CheckID)
}

// bumpNode counts successful tasks and promotes trial nodes to active.
func (d *Dispatcher) bumpNode(nodeID string, ok bool) {
	if !ok {
		return
	}
	n, err := d.store.GetNode(nodeID)
	if err != nil {
		return
	}
	n.TasksDone++
	if n.Status == "trial" && n.TasksDone >= trialPromotion {
		n.Status = "active"
		log.Printf("jobs: node %s promoted to active", nodeID[:8])
	}
	n.LastSeen = time.Now().UTC()
	_ = d.store.PutNode(n)
}

func (d *Dispatcher) maybeFinish(checkID string) {
	check, err := d.store.GetCheck(checkID)
	if err != nil || check.Status != "in-progress" {
		return
	}
	tasks, err := d.store.GetTasks(checkID)
	if err != nil {
		return
	}
	for _, t := range tasks {
		if t.Status == "pending" || t.Status == "sent" {
			return
		}
	}
	check.Status = "done"
	_ = d.store.PutCheck(check)
	log.Printf("jobs: check %s done (%d node results)", checkID[:8], len(tasks))
}

func (d *Dispatcher) armDeadline(checkID string, deadline time.Duration) {
	d.mu.Lock()
	if d.watched[checkID] {
		d.mu.Unlock()
		return
	}
	d.watched[checkID] = true
	d.mu.Unlock()

	time.AfterFunc(deadline, func() {
		check, err := d.store.GetCheck(checkID)
		if err != nil || check.Status != "in-progress" {
			d.mu.Lock()
			delete(d.watched, checkID)
			d.mu.Unlock()
			return
		}
		tasks, _ := d.store.GetTasks(checkID)
		for _, t := range tasks {
			if t.Status == "pending" || t.Status == "sent" {
				t.Status = "timeout"
				_ = d.store.PutTask(checkID, t.NodeID, t)
				d.hub.ReleaseTask(t.NodeID)
			}
		}
		check.Status = "done"
		_ = d.store.PutCheck(check)
		log.Printf("jobs: check %s deadline reached, marked done", checkID[:8])
		d.mu.Lock()
		delete(d.watched, checkID)
		d.mu.Unlock()
	})
}

// Get returns the full report for one check.
func (d *Dispatcher) Get(checkID string) (*Report, error) {
	check, err := d.store.GetCheck(checkID)
	if err != nil {
		return nil, err
	}
	if check.Probe == proto.ProbeXray {
		// the GET report is public (permalink): show the config's server
		// endpoint, not the share link with its credentials
		check.Target = xrayDisplay(check.Xray, check.Target)
	}
	tasks, err := d.store.GetTasks(checkID)
	if err != nil {
		return nil, err
	}

	rep := &Report{
		Check: check,
		Nodes: make([]NodeResult, 0, len(tasks)),
	}
	for _, t := range tasks {
		nr := NodeResult{NodeID: t.NodeID, Status: t.Status}
		if t.ResultJSON != nil {
			var res proto.TaskResult
			if json.Unmarshal(t.ResultJSON, &res) == nil {
				nr.OK = res.OK
				nr.Error = res.Error
				nr.Data = res.Data
			}
		}
		if n, err := d.store.GetNode(t.NodeID); err == nil {
			nr.Location = n.Location
			nr.NodeStatus = n.Status
		}
		rep.Nodes = append(rep.Nodes, nr)
	}
	sort.Slice(rep.Nodes, func(i, j int) bool {
		a := rep.Nodes[i].Location.Country + ", " + rep.Nodes[i].Location.City
		b := rep.Nodes[j].Location.Country + ", " + rep.Nodes[j].Location.City
		return a < b
	})
	return rep, nil
}

// Report is the API payload for one check.
type Report struct {
	Check store.Check   `json:"check"`
	Nodes []NodeResult  `json:"nodes"`
}

// NodeResult is one node's contribution to a report.
type NodeResult struct {
	NodeID     string          `json:"node_id"`
	Status     string          `json:"status"` // pending | sent | done | error | timeout
	NodeStatus string          `json:"node_status,omitempty"`
	OK         bool            `json:"ok"`
	Error      string          `json:"error,omitempty"`
	Location   proto.Location  `json:"location"`
	Data       proto.ProbeData `json:"data"`
}

func newID() string {
	buf := make([]byte, 5)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
