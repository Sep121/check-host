// Package quota counts the checks a visitor runs and enforces the limits. A
// signed-in visitor with a paid plan draws on the plan's tests for the month;
// everyone else has a number of free tests per UTC day, counted per account
// or per network address (clientip.Key).
package quota

import (
	"errors"
	"time"

	"github.com/Sep121/check-host/internal/server/store"
)

// ErrExceeded is returned by Reserve once the free allowance is spent.
var ErrExceeded = errors.New("daily limit exceeded")

// Kind names the allowance a test was taken from.
type Kind string

const (
	Free Kind = "free" // the visitor's free tests for today
	Plan Kind = "plan" // the account's paid tests for this month
)

// Limiter enforces the limits. A limit of 0 or less means no limit.
type Limiter struct {
	st         *store.Store
	free       int
	monthTests int
	month      time.Duration
	now        func() time.Time
}

// New wires the limiter to the store with the free daily limit and the tests
// a paid month holds.
func New(st *store.Store, free, monthTests int, month time.Duration) *Limiter {
	return &Limiter{st: st, free: free, monthTests: monthTests, month: month, now: time.Now}
}

// SetClock makes the limiter read the time from now, so a test can move the
// day. Call it before the limiter is in use.
func (l *Limiter) SetClock(now func() time.Time) {
	if now != nil {
		l.now = now
	}
}

// FreeLimit returns the free tests a visitor has per day.
func (l *Limiter) FreeLimit() int { return l.free }

// MonthTests returns the tests a paid month holds.
func (l *Limiter) MonthTests() int { return l.monthTests }

// Status is what the UI shows about an allowance.
type Status struct {
	Kind      Kind      `json:"kind"`
	Used      int       `json:"used"`
	Limit     int       `json:"limit"`
	Remaining int       `json:"remaining"`
	Unlimited bool      `json:"unlimited"`
	ResetsAt  time.Time `json:"resets_at"` // when Used goes back to 0

	// where a reserved test goes back to; not for the UI
	userKey    string
	monthStart time.Time
}

// day names the UTC day of t; the counter key starts with it, so days sort.
func day(t time.Time) string { return t.UTC().Format("20060102") }

// key returns the counter key for subject and the moment the counter resets.
func (l *Limiter) key(subject string, now time.Time) (string, time.Time) {
	u := now.UTC()
	start := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	return day(now) + "|" + subject, start.Add(24 * time.Hour)
}

// Reserve takes one test for a visitor. userKey names the signed-in account,
// or is empty for an anonymous one, and subject is what the free counter is
// kept on. A test comes from the paid month while it has any left, otherwise
// from the free counter, which is where ErrExceeded comes from; the Status
// returned with it describes the allowance that ran out.
func (l *Limiter) Reserve(subject, userKey string) (Status, error) {
	now := l.now()
	if userKey != "" {
		plan, err := l.st.TakePlanTest(userKey, l.monthTests, l.month, now)
		switch {
		case err == nil:
			return l.planStatus(plan, userKey), nil
		case errors.Is(err, store.ErrQuotaExceeded), errors.Is(err, store.ErrNotFound):
			// no paid tests to take: the free allowance applies
		default:
			return Status{}, err
		}
	}
	st := l.freeStatus(subject, now)
	if st.Unlimited {
		return st, nil
	}
	key, _ := l.key(subject, now)
	if _, err := l.st.QuotaReserve(key, l.free); err != nil {
		if errors.Is(err, store.ErrQuotaExceeded) {
			return st, ErrExceeded
		}
		return Status{}, err
	}
	return l.freeStatus(subject, now), nil
}

// Release gives a reserved test back: the check it was taken for did not
// start. st is what Reserve returned.
func (l *Limiter) Release(subject string, st Status) {
	switch {
	case st.Kind == Plan:
		_ = l.st.ReturnPlanTest(st.userKey, st.monthStart)
	case st.Kind == Free && !st.Unlimited:
		key, _ := l.key(subject, l.now())
		_ = l.st.QuotaRelease(key)
	}
}

// Status reports the allowance the visitor's next test comes from.
func (l *Limiter) Status(subject, userKey string) Status {
	now := l.now()
	if userKey != "" {
		if u, err := l.st.GetUser(userKey); err == nil && u.Plan.Active(now) {
			p := u.Plan
			p.Roll(now, l.month)
			if l.monthTests <= 0 || p.Used < l.monthTests {
				return l.planStatus(p, userKey)
			}
		}
	}
	return l.freeStatus(subject, now)
}

// planStatus describes a plan's month after the plan was read or changed.
func (l *Limiter) planStatus(p store.Plan, userKey string) Status {
	st := Status{
		Kind:       Plan,
		ResetsAt:   p.MonthEnd(l.month),
		userKey:    userKey,
		monthStart: p.Start,
	}
	if l.monthTests <= 0 {
		st.Unlimited = true
		return st
	}
	st.Used, st.Limit = p.Used, l.monthTests
	if st.Remaining = l.monthTests - p.Used; st.Remaining < 0 {
		st.Remaining = 0
	}
	return st
}

// freeStatus describes the free allowance for today.
func (l *Limiter) freeStatus(subject string, now time.Time) Status {
	key, resets := l.key(subject, now)
	st := Status{Kind: Free, Limit: l.free, Remaining: l.free, ResetsAt: resets}
	if l.free <= 0 {
		st.Unlimited = true
		st.Remaining = 0
		return st
	}
	st.Used = l.st.QuotaUsed(key)
	if st.Remaining -= st.Used; st.Remaining < 0 {
		st.Remaining = 0
	}
	return st
}

// Cleanup drops the counters of days before yesterday. It returns how many
// were removed; the janitor runs it hourly.
func (l *Limiter) Cleanup() (int, error) {
	return l.st.QuotaDeleteBefore(day(l.now().Add(-24 * time.Hour)))
}
