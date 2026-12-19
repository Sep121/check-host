package quota

import (
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sep121/check-host/internal/server/store"
)

type fixture struct {
	st *store.Store
	l  *Limiter
}

var (
	base  = time.Date(2026, 12, 18, 23, 59, 30, 0, time.UTC)
	month = 30 * 24 * time.Hour
)

func newFixture(t *testing.T, free, monthTests int) *fixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "quota.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &fixture{st: st, l: New(st, free, monthTests, month)}
}

func (f *fixture) setClock(t *testing.T, now time.Time) {
	t.Helper()
	f.l.now = func() time.Time { return now }
}

// withPlan gives the store an account, google:1, whose plan starts at start.
func (f *fixture) withPlan(t *testing.T, start time.Time) {
	t.Helper()
	if err := f.st.PutUser(store.User{Key: "google:1", Provider: "google", Subject: "1", CreatedAt: start}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := f.st.GrantMonth("google:1", month, f.l.MonthTests(), start); err != nil {
		t.Fatalf("grant: %v", err)
	}
}

func TestReserveStopsAtTheLimitAndRefunds(t *testing.T) {
	f := newFixture(t, 2, 100)
	f.setClock(t, base)
	const subject = "ip:203.0.113.7"

	for i := 1; i <= 2; i++ {
		st, err := f.l.Reserve(subject, "")
		if err != nil || st.Kind != Free || st.Used != i || st.Remaining != 2-i {
			t.Fatalf("reserve %d = %+v, %v", i, st, err)
		}
	}
	full, err := f.l.Reserve(subject, "")
	if !errors.Is(err, ErrExceeded) || full.Used != 2 || full.Remaining != 0 || full.Limit != 2 || full.Kind != Free {
		t.Fatalf("3rd reserve = %+v, %v, want the full free allowance with ErrExceeded", full, err)
	}
	got := f.l.Status(subject, "")
	if got.Used != 2 || got.Remaining != 0 || got.Limit != 2 || got.Kind != Free || got.Unlimited {
		t.Fatalf("Status = %+v, want 2 used / 0 left of 2", got)
	}
	if got := f.l.Status(subject, ""); got.Used != 2 || got.Remaining != 0 || got.Limit != 2 || got.Kind != Free || got.Unlimited {
		t.Fatalf("Status = %+v, want 2 used / 0 left of 2", got)
	}
	if want := base.Add(30 * time.Second); !got.ResetsAt.Equal(want) {
		t.Fatalf("ResetsAt = %v, want %v (midnight UTC)", got.ResetsAt, want)
	}

	// the check the 2nd unit was taken for never started
	f.l.Release(subject, full)
	if st, err := f.l.Reserve(subject, ""); err != nil || st.Used != 2 {
		t.Fatalf("reserve after refund = %+v, %v", st, err)
	}
}

func TestLimitResetsAtMidnightUTC(t *testing.T) {
	f := newFixture(t, 1, 100)
	const subject = "ip:203.0.113.7"
	f.setClock(t, base)
	if _, err := f.l.Reserve(subject, ""); err != nil {
		t.Fatalf("before midnight: %v", err)
	}
	if _, err := f.l.Reserve(subject, ""); !errors.Is(err, ErrExceeded) {
		t.Fatalf("still before midnight: err = %v, want ErrExceeded", err)
	}
	f.setClock(t, base.Add(30*time.Second)) // 00:00:00 UTC of the next day
	if _, err := f.l.Reserve(subject, ""); err != nil {
		t.Fatalf("after midnight: %v", err)
	}
}

func TestUnlimitedAndDisabledLimits(t *testing.T) {
	f := newFixture(t, 0, 0) // nothing is counted
	f.withPlan(t, base)
	f.setClock(t, base)
	for i := 0; i < 50; i++ {
		st, err := f.l.Reserve("user:google:1", "google:1")
		if err != nil || !st.Unlimited || st.Used != 0 {
			t.Fatalf("uncounted reserve %d = %+v, %v", i+1, st, err)
		}
	}
	if st := f.l.Status("user:google:1", "google:1"); !st.Unlimited || st.Used != 0 {
		t.Fatalf("plan Status = %+v, want Unlimited with nothing counted", st)
	}
	// an anonymous visitor with the free limit switched off
	st, err := f.l.Reserve("ip:203.0.113.7", "")
	if err != nil || !st.Unlimited || st.Kind != Free {
		t.Fatalf("disabled free limit = %+v, %v", st, err)
	}
	if got := f.st.QuotaUsed("20261218|ip:203.0.113.7"); got != 0 {
		t.Fatalf("disabled limit still counted %d", got)
	}
	f.l.Release("ip:203.0.113.7", st) // nothing to give back, and nothing to break
}

func TestSubjectsAreIndependent(t *testing.T) {
	f := newFixture(t, 1, 100)
	f.setClock(t, base)
	for _, s := range []string{"ip:203.0.113.7", "ip:203.0.113.8", "user:google:1", "user:google:2"} {
		if _, err := f.l.Reserve(s, ""); err != nil {
			t.Fatalf("first reserve for %s: %v", s, err)
		}
	}
	for _, s := range []string{"ip:203.0.113.7", "user:google:1"} {
		if _, err := f.l.Reserve(s, ""); !errors.Is(err, ErrExceeded) {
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
			if _, err := f.l.Reserve(subject, ""); err == nil {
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

func TestPaidTestsComeFirstAndRunOutPerMonth(t *testing.T) {
	f := newFixture(t, 2, 3)
	f.setClock(t, base)
	const subject = "user:google:1"

	// an account without a plan draws on the free tests
	if st, err := f.l.Reserve(subject, "google:1"); err != nil || st.Kind != Free || st.Used != 1 {
		t.Fatalf("reserve without a plan = %+v, %v", st, err)
	}

	f.withPlan(t, base)
	for i := 0; i < 2; i++ { // three months in all, to see the count restart
		if _, err := f.st.GrantMonth("google:1", month, 3, base); err != nil {
			t.Fatalf("grant: %v", err)
		}
	}
	// with a plan the paid tests come first; the free one stays where it was
	for i := 1; i <= 3; i++ {
		st, err := f.l.Reserve(subject, "google:1")
		if err != nil || st.Kind != Plan || st.Used != i || st.Remaining != 3-i || st.Limit != 3 {
			t.Fatalf("plan reserve %d = %+v, %v", i, st, err)
		}
		if want := base.Add(month); !st.ResetsAt.Equal(want) {
			t.Fatalf("plan ResetsAt = %v, want the end of the month %v", st.ResetsAt, want)
		}
	}
	if st := f.l.Status(subject, "google:1"); st.Kind != Free {
		t.Fatalf("Status with the month used up = %+v, want the free allowance", st)
	}

	// the month is spent: the free tests carry on, then ErrExceeded
	if st, err := f.l.Reserve(subject, "google:1"); err != nil || st.Kind != Free || st.Used != 2 {
		t.Fatalf("reserve after the month = %+v, %v", st, err)
	}
	if _, err := f.l.Reserve(subject, "google:1"); !errors.Is(err, ErrExceeded) {
		t.Fatalf("reserve with nothing left: err = %v, want ErrExceeded", err)
	}

	// midnight gives back the free tests, not the month's
	f.setClock(t, base.Add(30*time.Second))
	if st, err := f.l.Reserve(subject, "google:1"); err != nil || st.Kind != Free || st.Used != 1 {
		t.Fatalf("first free test after midnight = %+v, %v", st, err)
	}

	// a new month starts a new count
	f.setClock(t, base.Add(month))
	if st, err := f.l.Reserve(subject, "google:1"); err != nil || st.Kind != Plan || st.Used != 1 || st.Remaining != 2 {
		t.Fatalf("reserve in the next month = %+v, %v", st, err)
	}

	// a test taken and not used goes back to the month it came from
	taken, err := f.l.Reserve(subject, "google:1")
	if err != nil || taken.Kind != Plan {
		t.Fatalf("reserve = %+v, %v, want the plan", taken, err)
	}
	f.l.Release(subject, taken)
	if st := f.l.Status(subject, "google:1"); st.Kind != Plan || st.Used != 1 {
		t.Fatalf("Status after a returned plan test = %+v, want 1 used", st)
	}
	// giving back a test of the month before leaves this month alone
	f.setClock(t, base.Add(2*month))
	if _, err := f.l.Reserve(subject, "google:1"); err != nil {
		t.Fatalf("reserve two months in: %v", err)
	}
	f.l.Release(subject, taken)
	if st := f.l.Status(subject, "google:1"); st.Used != 1 {
		t.Fatalf("Status after returning last month's test = %+v, want this month untouched", st)
	}
}

func TestPlanTestsEndWithThePlan(t *testing.T) {
	f := newFixture(t, 5, 100)
	f.withPlan(t, base)
	f.setClock(t, base.Add(month+time.Second))
	if st, err := f.l.Reserve("user:google:1", "google:1"); err != nil || st.Kind != Free {
		t.Fatalf("reserve after the plan ended = %+v, %v, want the free allowance", st, err)
	}
	if st := f.l.Status("user:google:1", "google:1"); st.Kind != Free {
		t.Fatalf("Status after the plan ended = %+v, want the free allowance", st)
	}
}
