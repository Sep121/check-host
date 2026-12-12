// Package store persists nodes, checks and per-node task results in a
// single bbolt database file. Pure Go, no CGO, no external services.
package store

import (
	"encoding/json"
	"errors"
	"strconv"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/sinaspooler/check-host/internal/proto"
)

var (
	bucketNodes = []byte("nodes")
	bucketCheck = []byte("checks")
)

// ErrNotFound is returned when a key is missing.
var ErrNotFound = errors.New("not found")

// Node is the persisted state of a donated node.
type Node struct {
	ID        string         `json:"id"`
	TokenHash string         `json:"token_hash"`
	IP        string         `json:"ip"`
	Location  proto.Location `json:"location"`
	Status    string         `json:"status"` // trial | active | banned
	TasksDone int            `json:"tasks_done"`
	Version   string         `json:"version"`
	OS        string         `json:"os"`
	Arch      string         `json:"arch"`
	FirstSeen time.Time      `json:"first_seen"`
	LastSeen  time.Time      `json:"last_seen"`
}

// Check is one user-requested check (e.g. ping 116.203.198.13).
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
		for _, b := range [][]byte{bucketNodes, bucketCheck} {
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

// TransitionTask applies a task result once, matching both its owner and identity.
// Successful node credit is committed in the same transaction as the result.
func (s *Store) TransitionTask(checkID, nodeID, taskID, status string, result json.RawMessage, credit bool) (bool, error) {
	accepted := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		checks := tx.Bucket(bucketCheck)
		var c Check
		raw := checks.Get([]byte(checkID))
		if raw == nil {
			return nil
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			return err
		}
		if c.Status != "in-progress" {
			return nil
		}
		b := checks.Bucket([]byte(checkID + ".tasks"))
		if b == nil {
			return nil
		}
		var task TaskRow
		raw = b.Get([]byte(nodeID))
		if raw == nil {
			return nil
		}
		if err := json.Unmarshal(raw, &task); err != nil {
			return err
		}
		if task.TaskID != taskID || (task.Status != "pending" && task.Status != "sent") {
			return nil
		}
		task.Status, task.ResultJSON = status, result
		buf, err := json.Marshal(task)
		if err != nil {
			return err
		}
		if err := b.Put([]byte(nodeID), buf); err != nil {
			return err
		}
		if credit {
			nodes := tx.Bucket(bucketNodes)
			if raw := nodes.Get([]byte(nodeID)); raw != nil {
				var n Node
				if err := json.Unmarshal(raw, &n); err != nil {
					return err
				}
				n.TasksDone++
				if n.Status == "trial" && n.TasksDone >= 3 {
					n.Status = "active"
				}
				n.LastSeen = time.Now().UTC()
				buf, err := json.Marshal(n)
				if err != nil {
					return err
				}
				if err := nodes.Put([]byte(nodeID), buf); err != nil {
					return err
				}
			}
		}
		accepted = true
		return nil
	})
	return accepted && err == nil, err
}

// FinishCheck atomically finishes a check when all tasks are terminal. With
// expire, outstanding tasks are timed out and returned for capacity release.
func (s *Store) FinishCheck(id string, expire bool) ([]TaskRow, error) {
	var released []TaskRow
	err := s.db.Update(func(tx *bolt.Tx) error {
		checks := tx.Bucket(bucketCheck)
		raw := checks.Get([]byte(id))
		if raw == nil {
			return ErrNotFound
		}
		var c Check
		if err := json.Unmarshal(raw, &c); err != nil {
			return err
		}
		if c.Status != "in-progress" {
			return nil
		}
		pending := false
		b := checks.Bucket([]byte(id + ".tasks"))
		if b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				var task TaskRow
				if err := json.Unmarshal(v, &task); err != nil {
					return err
				}
				if task.Status != "pending" && task.Status != "sent" {
					return nil
				}
				pending = true
				if !expire {
					return nil
				}
				task.Status = "timeout"
				released = append(released, task)
				return nil
			}); err != nil {
				return err
			}
			for _, task := range released {
				buf, err := json.Marshal(task)
				if err != nil {
					return err
				}
				if err := b.Put([]byte(task.NodeID), buf); err != nil {
					return err
				}
			}
		}
		if pending && !expire {
			return nil
		}
		c.Status = "done"
		buf, err := json.Marshal(c)
		if err != nil {
			return err
		}
		return checks.Put([]byte(id), buf)
	})
	if err != nil {
		return nil, err
	}
	return released, nil
}

// RecoverChecks finalizes work interrupted by a server restart. No old socket
// remains to deliver these tasks, so retaining in-progress rows is misleading.
func (s *Store) RecoverChecks() error {
	var ids []string
	if err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketCheck).ForEach(func(k, v []byte) error {
			if v == nil {
				return nil
			}
			var c Check
			if err := json.Unmarshal(v, &c); err != nil {
				return err
			}
			if c.Status == "in-progress" {
				ids = append(ids, string(k))
			}
			return nil
		})
	}); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.FinishCheck(id, true); err != nil {
			return err
		}
	}
	return nil
}

// NodeTokenKey derives the deterministic admin-facing key used to hash tokens.
// Tokens are hashed with a salted SHA-256 before storage (see nodes.go).
func ShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return strconv.Itoa(len(id))
}
