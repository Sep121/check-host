// Package probes implements the check types a donated node can execute.
// Every probe follows the same interface so new probe kinds (xray config
// testing in the next release) plug in without touching the transport code.
package probes

import (
	"fmt"
	"sort"
	"sync"

	"github.com/Sep121/check-host/internal/proto"
)

// Probe executes one task and returns its result data.
type Probe interface {
	// Name is the probe identifier used in tasks ("ping", "http", ...).
	Name() string
	// Run executes the task. It must honour task.TimeoutMs and never panic.
	Run(task proto.Task) (proto.ProbeData, error)
}

var (
	registryMu sync.RWMutex
	registry   = map[string]Probe{}
)

// Register installs a probe implementation under its name.
func Register(p Probe) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[p.Name()] = p
}

// Get returns the probe registered under name, or nil.
func Get(name string) Probe {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return registry[name]
}

// Names lists registered probe names in stable order (for capabilities).
func Names() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Run executes the probe named task.Probe, wrapping errors in the ProbeData.
func Run(task proto.Task) (proto.ProbeData, error) {
	p := Get(task.Probe)
	if p == nil {
		return proto.ProbeData{}, fmt.Errorf("unsupported probe %q", task.Probe)
	}
	return p.Run(task)
}

// Builtins registers every probe shipped with the client.
func Builtins() {
	Register(&PingProbe{})
	Register(&HTTPProbe{})
	Register(&TCPProbe{})
	Register(&UDPProbe{})
	Register(&DNSProbe{})
	Register(&XrayProbe{})
}
