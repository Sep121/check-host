// Command client is the donated-node agent: it stays connected to the
// check-host server, receives probe tasks and reports results back.
// The same binary runs on Windows, Linux, macOS and Android (packaged in the
// companion APK as libclient.so).
package main

import (
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Sep121/check-host/internal/proto"
	"github.com/Sep121/check-host/internal/probes"
	"github.com/Sep121/check-host/internal/publicip"
)

// defaultServerURL can be baked at build time:
//   go build -ldflags "-X main.defaultServerURL=wss://your-host/ws/node"
var defaultServerURL = "ws://127.0.0.1:8437/ws/node"

var (
	version  = "dev"
	addr     = flag.String("server", "", "server WebSocket URL (default: baked URL or $CH_SERVER)")
	name     = flag.String("name", "", "optional display name for this node")
	insecure = flag.Bool("insecure", false, "skip TLS verification (self-signed servers)")
)

func main() {
	flag.Parse()
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[node] ")

	probes.Builtins()

	server := *addr
	if server == "" {
		server = os.Getenv("CH_SERVER")
	}
	if server == "" {
		server = defaultServerURL
	}

	cfg := loadConfig(server)
	log.Printf("check-host node client %s (%s/%s)", version, runtime.GOOS, runtime.GOARCH)
	log.Printf("connecting to %s", server)
	if cfg.NodeID != "" {
		log.Printf("node id: %s", cfg.NodeID[:8]+"...")
	} else {
		log.Printf("first run: a new node id + token will be created and saved")
	}

	runForever(server, cfg, *insecure)
}

// ---- config persistence ----

type nodeConfig struct {
	Server string `json:"server"`
	NodeID string `json:"node_id,omitempty"`
	Token  string `json:"token,omitempty"`
	Name   string `json:"name,omitempty"`
}

func configPath() string {
	// CH_CONFIG_DIR lets testers/containers run several nodes on one machine
	if custom := os.Getenv("CH_CONFIG_DIR"); custom != "" {
		_ = os.MkdirAll(custom, 0o700)
		return filepath.Join(custom, "config.json")
	}
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	dir := filepath.Join(base, "check-host-node")
	_ = os.MkdirAll(dir, 0o700)
	return filepath.Join(dir, "config.json")
}

func loadConfig(server string) *nodeConfig {
	cfg := &nodeConfig{Server: server, Name: *name}
	if buf, err := os.ReadFile(configPath()); err == nil {
		_ = json.Unmarshal(buf, cfg)
	}
	if cfg.Server == "" || *addr != "" {
		cfg.Server = server
	}
	if *name != "" {
		cfg.Name = *name
	}
	return cfg
}

func saveConfig(cfg *nodeConfig) {
	buf, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(configPath(), buf, 0o600); err != nil {
		log.Printf("warning: cannot save config: %v", err)
	}
}

// ---- connection loop ----

func runForever(server string, cfg *nodeConfig, insecureTLS bool) {
	backoff := 2 * time.Second
	const maxBackoff = 2 * time.Minute

	for {
		err := runOnce(server, cfg, insecureTLS)
		if err != nil {
			log.Printf("connection lost: %v — retrying in %s", err, backoff)
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func dialerFor(insecureTLS bool) *websocket.Dialer {
	d := &websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	if insecureTLS {
		d.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return d
}

// wsConn serializes all writes to the shared websocket connection.
// gorilla/websocket permits exactly one concurrent writer per connection:
// overlapping WriteJSON calls panic ("concurrent write to websocket
// connection") or corrupt frames, so every write — handshake and task
// results alike — goes through this mutex.
type wsConn struct {
	mu sync.Mutex
	c  *websocket.Conn
}

func (w *wsConn) writeJSON(v any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.c.WriteJSON(v)
}

// readJSON forwards to the underlying connection; reads stay on the single
// read-loop goroutine, so unlike writes they need no lock.
func (w *wsConn) readJSON(v any) error {
	return w.c.ReadJSON(v)
}

func runOnce(server string, cfg *nodeConfig, insecureTLS bool) error {
	rawConn, _, err := dialerFor(insecureTLS).Dial(server, nil)
	if err != nil {
		return err
	}
	defer rawConn.Close()
	conn := &wsConn{c: rawConn}
	log.Printf("connected")

	// Best-effort public IP detection, deliberately after Dial: echo
	// services being down or slow only leaves the field empty instead of
	// breaking the connection.
	publicIP := ""
	if ip, via, err := publicip.Detect(); err != nil {
		log.Printf("warning: public IP detection failed: %v", err)
	} else {
		publicIP = ip
		log.Printf("public IP: %s (via %s)", ip, via)
	}

	// handshake
	hello := proto.Hello{
		Type:         proto.TypeHello,
		Version:      version,
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		NodeID:       cfg.NodeID,
		Token:        cfg.Token,
		PublicIP:     publicIP,
		Capabilities: probes.Names(),
	}
	if err := conn.writeJSON(hello); err != nil {
		return err
	}

	var welcome proto.Welcome
	if err := conn.readJSON(&welcome); err != nil {
		return err
	}
	if welcome.Type != proto.TypeWelcome {
		return fmt.Errorf("registration refused: %s", welcome.Status)
	}
	if welcome.NodeID != cfg.NodeID || welcome.Token != cfg.Token {
		cfg.NodeID = welcome.NodeID
		cfg.Token = welcome.Token
		saveConfig(cfg)
		log.Printf("credentials saved (%s)", configPath())
	}
	log.Printf("registered as node %s [%s] — location: %s, %s (%s)",
		welcome.NodeID[:8]+"...", welcome.Status, welcome.Location.Country, welcome.Location.City, welcome.Location.CountryCode)

	// task workers with bounded concurrency
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)

	// server pushes tasks; read them all
	for {
		var task proto.Task
		if err := conn.readJSON(&task); err != nil {
			wg.Wait()
			return err
		}
		if task.Type != proto.TypeTask || task.TaskID == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(t proto.Task) {
			defer func() { <-sem; wg.Done() }()
			res := execute(t)
			if err := conn.writeJSON(res); err != nil {
				log.Printf("send result failed: %v", err)
			}
		}(task)
	}
}

func execute(task proto.Task) proto.TaskResult {
	start := time.Now()
	data, err := probes.Run(task)
	res := proto.TaskResult{
		Type:    proto.TypeResult,
		TaskID:  task.TaskID,
		CheckID: task.CheckID,
		Data:    data,
	}
	if err != nil {
		res.OK = false
		res.Error = err.Error()
	} else {
		res.OK = true
	}
	log.Printf("task %s probe=%s target=%s ok=%v took=%s", task.TaskID[:8], task.Probe, task.Target, res.OK, time.Since(start).Round(time.Millisecond))
	return res
}
