package quota

import (
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sinaspooler/check-host/internal/server/store"
)

type fixture struct {
	st *store.Store
	l  *Limiter
}

func newFixture(t *testing.T, free, paid int) *fixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "quota.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &fixture{st: st, l: New(st, free, paid)}
}

var base = time.Date(2026, 12, 18, 23, 59, 30, 0, time.UTC)

func (f *fixture) setClock(t *testing.T, now time.Time) {
	t.Helper()
	f.l.now = func() time.Time { return now }
}

func TestReserveStopsAtTheLimitAndRefunds(t *testing.T) {
	f := newFixture(t, 2, 100)
	f.setClock(t, base)
	const subject = "ip:203.0.113.7"

	if err := f.l.Reserve(subject, f.l.LimitFor(false)); err != nil {
		t.Fatalf("1st reserve: %v", err)
	}
	if err := f.l.Reserve(subject, f.l.LimitFor(false)); err != nil {
		t.Fatalf("2nd reserve: %v", err)
	}
	if err := f.l.Reserve(subject, f.l.LimitFor(false)); !errors.Is(err, ErrExceeded) {
		t.Fatalf("3rd reserve: err = %v, want ErrExceeded", err)
	}
	// the check the 2nd unit was taken for never started
	f.l.Release(subject)
	if err := f.l.Reserve(subject, f.l.LimitFor(false)); err != nil {
		t.Fatalf("reserve after refund: %v", err)
	}

	st := f.l.Status(subject, f.l.LimitFor(false))
	if st.Used != 2 || st.Remaining != 0 || st.Limit != 2 || st.Unlimited {
		t.Fatalf("Status = %+v, want 2 used / 0 left of 2", st)
	}
	if want := base.Add(30 * time.Second); !st.ResetsAt.Equal(want) {
		t.Fatalf("ResetsAt = %v, want %v (midnight UTC)", st.ResetsAt, want)
	}
}

func TestLimitResetsAtMidnightUTC(t *testing.T) {
	f := newFixture(t, 1, 100)
	const subject = "user:google:1"
	f.setClock(t, base)
	if err := f.l.Reserve(subject, 1); err != nil {
		t.Fatalf("before midnight: %v", err)
	}
	if err := f.l.Reserve(subject, 1); !errors.Is(err, ErrExceeded) {
		t.Fatalf("still before midnight: err = %v, want ErrExceeded", err)
	}
	f.setClock(t, base.Add(30*time.Second)) // 00:00:00 UTC of the next day
	if err := f.l.Reserve(subject, 1); err != nil {
		t.Fatalf("after midnight: %v", err)
	}
}

func TestUnlimitedAndDisabledLimits(t *testing.T) {
	f := newFixture(t, 5, 0) // paid = 0 means no limit for paid users
	f.setClock(t, base)
	for i := 0; i < 50; i++ {
		if err := f.l.Reserve("user:google:1", f.l.LimitFor(true)); err != nil {
			t.Fatalf("paid reserve %d: %v", i+1, err)
		}
	}
	if st := f.l.Status("user:google:1", 0); !st.Unlimited || st.Used != 0 {
		t.Fatalf("unlimited Status = %+v, want Unlimited with nothing counted", st)
	}
	// a disabled free limit (0) reserves nothing either
	if err := f.l.Reserve("ip:203.0.113.7", 0); err != nil {
		t.Fatalf("disabled limit reserve: %v", err)
	}
	if got := f.st.QuotaUsed("20261218|ip:203.0.113.7"); got != 0 {
		t.Fatalf("disabled limit still counted %d", got)
	}
}

func TestSubjectsAreIndependent(t *testing.T) {
	f := newFixture(t, 1, 100)
	f.setClock(t, base)
	for _, s := range []string{"ip:203.0.113.7", "ip:203.0.113.8", "user:google:1", "user:telegram:1"} {
		if err := f.l.Reserve(s, 1); err != nil {
			t.Fatalf("first reserve for %s: %v", s, err)
		}
	}
	for _, s := range []string{"ip:203.0.113.7", "user:google:1"} {
		if err := f.l.Reserve(s, 1); !errors.Is(err, ErrExceeded) {
			t.Fatalf("second reserve for %s: err = %v, want ErrExceeded", s, err)
		}
	}
}

func TestParallelReservationsNeverExceedTheLimit(t *testing.T) {
	f := newFixture(t, 5, 100)
	f.setClock(t, base)
	const subject = "ip:203.0.113.7"
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.l.Reserve(subject, f.l.LimitFor(false)); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := ok.Load(); got != 5 {
		t.Fatalf("%d of 20 parallel reservations succeeded, want 5", got)
	}
}

func TestCleanupKeepsYesterdayAndToday(t *testing.T) {
	f := newFixture(t, 5, 100)
	for _, day := range []string{"20261216", "20261217", "20261218"} {
		if _, err := f.st.QuotaReserve(day+"|ip:203.0.113.7", 5); err != nil {
			t.Fatalf("seed %s: %v", day, err)
		}
	}
	f.setClock(t, base)
	n, err := f.l.Cleanup()
	if err != nil || n != 1 {
		t.Fatalf("Cleanup = %d, %v; want 1 (only 20261216 is older than yesterday)", n, err)
	}
	if got := f.st.QuotaUsed("20261217|ip:203.0.113.7"); got != 1 {
		t.Fatalf("yesterday's counter = %d, want kept", got)
	}
}
