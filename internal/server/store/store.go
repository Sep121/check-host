// Package store persists nodes, checks and per-node task results, and the
// accounts, daily counters and payment orders around them, in a single bbolt
// database file. Pure Go, no CGO, no external services.
package store

import (
	"encoding/json"
	"errors"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/Sep121/check-host/internal/proto"
)

var (
	bucketNodes    = []byte("nodes")
	bucketCheck    = []byte("checks")
	bucketUsers    = []byte("users")
	bucketSessions = []byte("sessions")
	bucketOAuth    = []byte("oauth_states")
	bucketQuota    = []byte("quota")
	bucketOrders   = []byte("orders")
)

// ErrNotFound is returned when a key is missing.
var ErrNotFound = errors.New("not found")

// Node is the persisted state of a donated node.
type Node struct {
	ID         string `json:"id"`
	TokenHash  string `json:"token_hash"`
	IP         string `json:"ip"`
	Location   proto.Location `json:"location"`
	Status     string `json:"status"` // trial | active | banned
	TasksDone  int    `json:"tasks_done"`
	Version    string `json:"version"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	FirstSeen  time.Time `json:"first_seen"`
	LastSeen   time.Time `json:"last_seen"`
}

// Check is one user-requested check (e.g. ping 1.1.1.1).
type Check struct {
	ID        string      `json:"id"`
	Probe     string      `json:"probe"`
	Target    string      `json:"target"`
	MaxNodes  int         `json:"max_nodes"`
	Status    string      `json:"status"` // in-progress | done
	CreatedAt time.Time   `json:"created_at"`
	Xray      *XrayServer `json:"xray,omitempty"`
}

// XrayServer holds the share-link metadata shown on xray check reports:
// the config's server endpoint (never its UUID/password) plus resolved
// server IP and location.
type XrayServer struct {
	Protocol string         `json:"protocol"`
	Host     string         `json:"host"`
	Port     int            `json:"port"`
	IP       string         `json:"ip,omitempty"`
	Location proto.Location `json:"location,omitempty"`
	Remark   string         `json:"remark,omitempty"`
}

// TaskRow is one node's slice of a check.
type TaskRow struct {
	NodeID     string          `json:"node_id"`
	TaskID     string          `json:"task_id"`
	Status     string          `json:"status"` // pending | sent | done | error | timeout
	ResultJSON json.RawMessage `json:"result,omitempty"`
}

// Store wraps the bbolt database.
type Store struct {
	db *bolt.DB
}

// Open creates/opens the database file.
func Open(path string) (*Store, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bucketNodes, bucketCheck, bucketUsers, bucketSessions, bucketOAuth, bucketQuota, bucketOrders} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close releases the database file.
func (s *Store) Close() error { return s.db.Close() }

// deleteWhere removes every entry of a bucket for which match returns true.
// Keys are collected first and deleted afterwards: removing entries through a
// live cursor makes the following Next() skip an entry.
func deleteWhere(tx *bolt.Tx, bucket []byte, match func(k, v []byte) bool) (int, error) {
	b := tx.Bucket(bucket)
	var doomed [][]byte
	if err := b.ForEach(func(k, v []byte) error {
		if match(k, v) {
			doomed = append(doomed, append([]byte(nil), k...))
		}
		return nil
	}); err != nil {
		return 0, err
	}
	for _, k := range doomed {
		if err := b.Delete(k); err != nil {
			return 0, err
		}
	}
	return len(doomed), nil
}

// ---- nodes ----

// PutNode stores a node (create or update).
func (s *Store) PutNode(n Node) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketNodes)
		buf, err := json.Marshal(n)
		if err != nil {
			return err
		}
		return b.Put([]byte(n.ID), buf)
	})
}

// GetNode loads a node by id.
func (s *Store) GetNode(id string) (Node, error) {
	var n Node
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketNodes).Get([]byte(id))
		if raw == nil {
			return ErrNotFound
		}
		return json.Unmarshal(raw, &n)
	})
	return n, err
}

// AllNodes returns every stored node.
func (s *Store) AllNodes() ([]Node, error) {
	var out []Node
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketNodes).ForEach(func(_, v []byte) error {
			var n Node
			if err := json.Unmarshal(v, &n); err != nil {
				return err
			}
			out = append(out, n)
			return nil
		})
	})
	return out, err
}

// CountNodesByStatus returns how many nodes sit in each status.
func (s *Store) CountNodesByStatus() (map[string]int, error) {
	all, err := s.AllNodes()
	if err != nil {
		return nil, err
	}
	m := map[string]int{}
	for _, n := range all {
		m[n.Status]++
	}
	return m, nil
}

// ---- checks ----

// PutCheck stores a check header.
func (s *Store) PutCheck(c Check) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		buf, err := json.Marshal(c)
		if err != nil {
			return err
		}
		return tx.Bucket(bucketCheck).Put([]byte(c.ID), buf)
	})
}

// GetCheck loads a check header.
func (s *Store) GetCheck(id string) (Check, error) {
	var c Check
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketCheck).Get([]byte(id))
		if raw == nil {
			return ErrNotFound
		}
		return json.Unmarshal(raw, &c)
	})
	return c, err
}

// PutTask stores/updates one task row (bucket keyed check|node).
func (s *Store) PutTask(checkID, nodeID string, t TaskRow) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.Bucket(bucketCheck).CreateBucketIfNotExists([]byte(checkID + ".tasks"))
		if err != nil {
			return err
		}
		buf, err := json.Marshal(t)
		if err != nil {
			return err
		}
		return b.Put([]byte(nodeID), buf)
	})
}

// GetTasks returns every task row of a check.
func (s *Store) GetTasks(checkID string) ([]TaskRow, error) {
	var out []TaskRow
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketCheck).Bucket([]byte(checkID + ".tasks"))
		if b == nil {
			return nil
		}
		return b.ForEach(func(_, v []byte) error {
			var t TaskRow
			if err := json.Unmarshal(v, &t); err != nil {
				return err
			}
			out = append(out, t)
			return nil
		})
	})
	return out, err
}

// NodeTokenKey derives the deterministic admin-facing key used to hash tokens.
// Tokens are hashed with a salted SHA-256 before storage (see nodes.go).
func ShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return strconv.Itoa(len(id))
}
