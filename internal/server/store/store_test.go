package store

import (
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "storetest.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestQuotaReserveNeverOvershoots(t *testing.T) {
	st := testStore(t)
	const limit = 5
	key := "20261218|ip:203.0.113.7"

	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := st.QuotaReserve(key, limit); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := ok.Load(); got != limit {
		t.Fatalf("%d of 20 concurrent reservations succeeded, want exactly %d", got, limit)
	}
	if _, err := st.QuotaReserve(key, limit); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("21st reservation: err = %v, want ErrQuotaExceeded", err)
	}
}

func TestQuotaReleaseAndSeparateSubjects(t *testing.T) {
	st := testStore(t)
	const limit = 2
	a, b := "20261218|user:google:1", "20261218|ip:203.0.113.7"

	for i := 0; i < limit; i++ {
		if _, err := st.QuotaReserve(a, limit); err != nil {
			t.Fatalf("reserve %d: %v", i+1, err)
		}
	}
	if _, err := st.QuotaReserve(a, limit); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("full counter: err = %v, want ErrQuotaExceeded", err)
	}
	// another subject is counted on its own
	if _, err := st.QuotaReserve(b, limit); err != nil {
		t.Fatalf("second subject reserve: %v", err)
	}
	// a returned unit frees exactly one slot
	if err := st.QuotaRelease(a); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := st.QuotaReserve(a, limit); err != nil {
		t.Fatalf("reserve after release: %v", err)
	}
	if _, err := st.QuotaReserve(a, limit); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("after refill: err = %v, want ErrQuotaExceeded", err)
	}
	// releasing an empty counter stays at zero
	if err := st.QuotaRelease(b); err != nil {
		t.Fatalf("release b: %v", err)
	}
	if err := st.QuotaRelease(b); err != nil {
		t.Fatalf("release b again: %v", err)
	}
	if got := st.QuotaUsed(b); got != 0 {
		t.Fatalf("b used = %d, want 0", got)
	}
}

func TestQuotaDeleteBeforeRemovesWholeDays(t *testing.T) {
	st := testStore(t)
	subjects := []string{"ip:203.0.113.1", "ip:203.0.113.2", "ip:203.0.113.3", "user:google:1", "user:telegram:2"}
	for _, day := range []string{"20261216", "20261217", "20261218"} {
		for _, s := range subjects {
			if _, err := st.QuotaReserve(day+"|"+s, 10); err != nil {
				t.Fatalf("reserve %s|%s: %v", day, s, err)
			}
		}
	}
	n, err := st.QuotaDeleteBefore("20261218")
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if want := 2 * len(subjects); n != want {
		t.Fatalf("deleted %d counters, want %d", n, want)
	}
	for _, s := range subjects {
		for _, day := range []string{"20261216", "20261217"} {
			if got := st.QuotaUsed(day + "|" + s); got != 0 {
				t.Fatalf("%s|%s still used %d, want removed", day, s, got)
			}
		}
		if got := st.QuotaUsed("20261218|" + s); got != 1 {
			t.Fatalf("today's counter for %s = %d, want 1 (kept)", s, got)
		}
	}
}

func TestOAuthStateIsSingleUse(t *testing.T) {
	st := testStore(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	live := OAuthState{State: "live", Provider: "google", Verifier: "v1", ExpiresAt: now.Add(10 * time.Minute)}
	stale := OAuthState{State: "stale", Provider: "telegram", Verifier: "v2", ExpiresAt: now.Add(-time.Second)}
	for _, s := range []OAuthState{live, stale} {
		if err := st.PutOAuthState(s); err != nil {
			t.Fatalf("put %s: %v", s.State, err)
		}
	}

	got, err := st.TakeOAuthState("live", now)
	if err != nil {
		t.Fatalf("take live: %v", err)
	}
	if got.Verifier != "v1" || got.Provider != "google" {
		t.Fatalf("took %+v, want the stored attempt", got)
	}
	if _, err := st.TakeOAuthState("live", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second take of the same state: err = %v, want ErrNotFound", err)
	}
	if _, err := st.TakeOAuthState("stale", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("take expired: err = %v, want ErrNotFound", err)
	}
	if _, err := st.TakeOAuthState("never-stored", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("take unknown: err = %v, want ErrNotFound", err)
	}

	// An expired attempt is only reported as not found; the transaction that
	// noticed it rolls back, so the janitor is what actually removes it.
	if err := st.PutOAuthState(OAuthState{State: "stale2", Provider: "google", ExpiresAt: now.Add(-time.Hour)}); err != nil {
		t.Fatalf("put stale2: %v", err)
	}
	n, err := st.DeleteExpiredOAuthStates(now)
	if err != nil || n != 2 {
		t.Fatalf("DeleteExpiredOAuthStates = %d, %v; want 2 (stale and stale2)", n, err)
	}
	if n, err := st.DeleteExpiredOAuthStates(now); err != nil || n != 0 {
		t.Fatalf("second DeleteExpiredOAuthStates = %d, %v; want 0", n, err)
	}
}

func TestSessionCleanup(t *testing.T) {
	st := testStore(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	sessions := []Session{
		{TokenHash: "u1-old", UserKey: "user:1", ExpiresAt: now.Add(-time.Minute)},
		{TokenHash: "u1-live", UserKey: "user:1", ExpiresAt: now.Add(time.Hour)},
		{TokenHash: "u2-old", UserKey: "user:2", ExpiresAt: now.Add(-time.Hour)},
		{TokenHash: "u2-live", UserKey: "user:2", ExpiresAt: now.Add(time.Hour)},
	}
	for _, x := range sessions {
		if err := st.PutSession(x); err != nil {
			t.Fatalf("put %s: %v", x.TokenHash, err)
		}
	}

	if n, err := st.DeleteExpiredSessions(now); err != nil || n != 2 {
		t.Fatalf("DeleteExpiredSessions = %d, %v; want 2", n, err)
	}
	for _, h := range []string{"u1-live", "u2-live"} {
		if _, err := st.GetSession(h); err != nil {
			t.Fatalf("live session %s: %v, want kept", h, err)
		}
	}

	if n, err := st.DeleteUserSessions("user:1"); err != nil || n != 1 {
		t.Fatalf("DeleteUserSessions = %d, %v; want 1", n, err)
	}
	if _, err := st.GetSession("u1-live"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("u1-live after DeleteUserSessions: err = %v, want ErrNotFound", err)
	}
	if _, err := st.GetSession("u2-live"); err != nil {
		t.Fatalf("u2-live after DeleteUserSessions(user:1): %v, want kept", err)
	}
}

func TestUserPlanWindow(t *testing.T) {
	st := testStore(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	u := User{Key: "google:42", Provider: "google", Subject: "42", Name: "Ada", CreatedAt: now}
	if u.HasPlan(now) {
		t.Fatal("a never-paid user must not count as paid")
	}
	u.PlanUntil = now.Add(30 * 24 * time.Hour)
	if err := st.PutUser(u); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := st.GetUser("google:42")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !got.HasPlan(now) || got.HasPlan(u.PlanUntil.Add(time.Second)) {
		t.Fatalf("plan window wrong for %+v", got)
	}
	all, err := st.AllUsers()
	if err != nil || len(all) != 1 || all[0].Name != "Ada" {
		t.Fatalf("AllUsers = %+v, %v", all, err)
	}
	if _, err := st.GetUser("google:43"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown user: err = %v, want ErrNotFound", err)
	}
}
