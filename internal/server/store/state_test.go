package store

import (
	"encoding/json"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestResultTransitionExactlyOnceAndRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.PutNode(Node{ID: "node", Status: "trial"}))
	must(s.PutCheck(Check{ID: "check", Status: "in-progress"}))
	must(s.PutTask("check", "node", TaskRow{NodeID: "node", TaskID: "task", Status: "sent"}))
	if ok, err := s.TransitionTask("check", "node", "forged", "done", nil, true); err != nil || ok {
		t.Fatalf("forged result: %v %v", ok, err)
	}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.TransitionTask("check", "node", "task", "done", json.RawMessage(`{"ok":true}`), true)
			if err != nil {
				t.Error(err)
			}
			if ok {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("accepted %d", accepted.Load())
	}
	n, err := s.GetNode("node")
	must(err)
	if n.TasksDone != 1 {
		t.Fatalf("credit %d", n.TasksDone)
	}
	must(s.PutCheck(Check{ID: "interrupted", Status: "in-progress"}))
	must(s.PutTask("interrupted", "node", TaskRow{NodeID: "node", TaskID: "late", Status: "sent"}))
	must(s.Close())
	s, err = Open(path)
	must(err)
	defer s.Close()
	must(s.RecoverChecks())
	c, err := s.GetCheck("interrupted")
	must(err)
	if c.Status != "done" {
		t.Fatal(c.Status)
	}
	rows, err := s.GetTasks("interrupted")
	must(err)
	if rows[0].Status != "timeout" {
		t.Fatal(rows)
	}
	if ok, err := s.TransitionTask("interrupted", "node", "late", "done", nil, true); err != nil || ok {
		t.Fatalf("late result %v %v", ok, err)
	}
}

func TestResultRacesExpiry(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "race.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 30; i++ {
		if err := s.PutCheck(Check{ID: "check", Status: "in-progress"}); err != nil {
			t.Fatal(err)
		}
		if err := s.PutTask("check", "node", TaskRow{NodeID: "node", TaskID: "task", Status: "sent"}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := s.TransitionTask("check", "node", "task", "done", nil, false)
			if err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			_, err := s.FinishCheck("check", true)
			if err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		rows, err := s.GetTasks("check")
		if err != nil {
			t.Fatal(err)
		}
		if rows[0].Status != "done" && rows[0].Status != "timeout" {
			t.Fatal(rows)
		}
	}
}
