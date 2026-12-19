// Package quota counts the checks a visitor runs per UTC day and enforces the
// daily limit. A subject is either an account ("user:<key>") or a network
// address (clientip.Key), so anonymous visitors are limited per IP and
// signed-in ones per account.
package quota

import (
	"errors"
	"time"

	"github.com/sinaspooler/check-host/internal/server/store"
)

// ErrExceeded is returned by Reserve once the subject has used up its limit.
var ErrExceeded = errors.New("daily limit exceeded")

// Limiter enforces the daily limits. A limit of 0 or less means no limit.
type Limiter struct {
	st   *store.Store
	free int
	paid int
	now  func() time.Time
}

// New wires the limiter to the store with the free and the paid daily limit.
func New(st *store.Store, free, paid int) *Limiter {
	return &Limiter{st: st, free: free, paid: paid, now: time.Now}
}

// SetClock makes the limiter read the time from now, so a test can move the
// day. Call it before the limiter is in use.
func (l *Limiter) SetClock(now func() time.Time) {
	if now != nil {
		l.now = now
	}
}

// Status is what the UI shows about a subject's allowance.
type Status struct {
	Used      int       `json:"used"`
	Limit     int       `json:"limit"`
	Remaining int       `json:"remaining"`
	Unlimited bool      `json:"unlimited"`
	ResetsAt  time.Time `json:"resets_at"`
}

// LimitFor returns the daily limit that applies to the subject.
func (l *Limiter) LimitFor(paid bool) int {
	if paid {
		return l.paid
	}
	return l.free
}

// day names the UTC day of t; the counter key starts with it, so days sort.
func day(t time.Time) string { return t.UTC().Format("20060102") }

// key returns the counter key for subject and the moment the counter resets.
func (l *Limiter) key(subject string, now time.Time) (string, time.Time) {
	u := now.UTC()
	start := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	return day(now) + "|" + subject, start.Add(24 * time.Hour)
}

// Reserve takes one unit for subject, or returns ErrExceeded when the daily
// limit is spent. Limits of 0 or less reserve nothing and never fail.
func (l *Limiter) Reserve(subject string, limit int) error {
	if limit <= 0 {
		return nil
	}
	key, _ := l.key(subject, l.now())
	_, err := l.st.QuotaReserve(key, limit)
	if errors.Is(err, store.ErrQuotaExceeded) {
		return ErrExceeded
	}
	return err
}

// Release returns a reserved unit: the check it was taken for did not start.
func (l *Limiter) Release(subject string) {
	key, _ := l.key(subject, l.now())
	_ = l.st.QuotaRelease(key)
}

// Status reports the subject's allowance for today.
func (l *Limiter) Status(subject string, limit int) Status {
	key, resets := l.key(subject, l.now())
	st := Status{Limit: limit, Remaining: limit, ResetsAt: resets}
	if limit <= 0 {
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
