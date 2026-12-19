package store

import (
	"encoding/json"
	"sort"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Plan is an account's paid allowance. One payment buys one month; months
// follow each other back to back from Start until Until, and each holds the
// site's monthly number of tests, counted from zero at its start. Tests not
// used in their month do not carry over.
type Plan struct {
	Start time.Time `json:"start"` // first moment of the month being used
	Until time.Time `json:"until"` // end of the last month paid for (zero = none)
	Used  int       `json:"used"`  // tests used in the month that Start begins
}

// Active reports whether the plan covers t.
func (p Plan) Active(t time.Time) bool { return !p.Until.IsZero() && t.Before(p.Until) }

// Roll moves the counter to the month that contains now. A plan left alone
// for several months skips ahead whole months at a time.
func (p *Plan) Roll(now time.Time, month time.Duration) {
	if month <= 0 {
		return
	}
	if k := int(now.Sub(p.Start) / month); k > 0 {
		p.Start = p.Start.Add(time.Duration(k) * month)
		p.Used = 0
	}
}

// MonthEnd is when Used goes back to 0: the end of this month or of the plan,
// whichever comes first.
func (p Plan) MonthEnd(month time.Duration) time.Time {
	end := p.Start.Add(month)
	if end.After(p.Until) {
		end = p.Until
	}
	return end
}

// changeUser runs change on the stored user behind key, refusing an unknown
// one: a stored account always names its provider.
func changeUser(s *Store, key string, change func(*User) error) (User, error) {
	return s.UpdateUser(key, func(u *User) error {
		if u.Provider == "" {
			return ErrNotFound
		}
		return change(u)
	})
}

// addMonth adds one paid month to a plan. While the plan runs, the month is
// appended to its end; when the current month's tests are used up already,
// the new month starts right away instead, so that paying always unblocks the
// account. A month of 0 or less takes the plan away.
func addMonth(p *Plan, month time.Duration, tests int, now time.Time) {
	switch {
	case month <= 0:
		*p = Plan{}
	case !p.Active(now):
		*p = Plan{Start: now, Until: now.Add(month)}
	default:
		p.Roll(now, month)
		if tests > 0 && p.Used >= tests {
			p.Start, p.Used = now, 0
		}
		p.Until = p.Until.Add(month)
	}
}

// GrantMonth gives a user's plan one more paid month and returns the user.
func (s *Store) GrantMonth(userKey string, month time.Duration, tests int, now time.Time) (User, error) {
	return changeUser(s, userKey, func(u *User) error {
		addMonth(&u.Plan, month, tests, now)
		return nil
	})
}

// TakePlanTest takes one test from the month of the user's plan that contains
// now. It answers ErrQuotaExceeded when there is no plan, when it has ended
// or when its month is used up, and ErrNotFound for an unknown user. A limit
// of 0 or less means the plan does not count tests.
func (s *Store) TakePlanTest(userKey string, limit int, month time.Duration, now time.Time) (Plan, error) {
	u, err := changeUser(s, userKey, func(u *User) error {
		p := &u.Plan
		if !p.Active(now) {
			return ErrQuotaExceeded
		}
		p.Roll(now, month)
		if limit > 0 {
			if p.Used >= limit {
				return ErrQuotaExceeded
			}
			p.Used++
		}
		return nil
	})
	return u.Plan, err
}

// ReturnPlanTest gives back a test that TakePlanTest took from the month
// starting at monthStart: the check it was taken for did not start. A test of
// an earlier month is not returned, as an unused test of that month is gone.
func (s *Store) ReturnPlanTest(userKey string, monthStart time.Time) error {
	_, err := changeUser(s, userKey, func(u *User) error {
		if u.Plan.Used > 0 && u.Plan.Start.Equal(monthStart) {
			u.Plan.Used--
		}
		return nil
	})
	return err
}

// ---- orders ----

// Order is one payment attempt. ID is our own reference and the one given to
// the payment provider as its order id; UUID is the provider's invoice.
type Order struct {
	ID        string    `json:"id"`
	UserKey   string    `json:"user_key"`
	Amount    string    `json:"amount"` // in Currency, as invoiced, e.g. "1.00"
	Currency  string    `json:"currency"`
	UUID      string    `json:"uuid,omitempty"`   // the provider's invoice id
	Status    string    `json:"status"`           // pending | paid | failed | refunded
	Detail    string    `json:"detail,omitempty"` // the provider's last word on it
	CreatedAt time.Time `json:"created_at"`
	PaidAt    time.Time `json:"paid_at,omitempty"`
}

// Order statuses.
const (
	OrderPending  = "pending"
	OrderPaid     = "paid"
	OrderFailed   = "failed"
	OrderRefunded = "refunded"
)

func putOrder(tx *bolt.Tx, o Order) error {
	buf, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return tx.Bucket(bucketOrders).Put([]byte(o.ID), buf)
}

// PutOrder stores an order (create or update).
func (s *Store) PutOrder(o Order) error {
	return s.db.Update(func(tx *bolt.Tx) error { return putOrder(tx, o) })
}

// GetOrder loads an order by id.
func (s *Store) GetOrder(id string) (Order, error) {
	var o Order
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketOrders).Get([]byte(id))
		if raw == nil {
			return ErrNotFound
		}
		return json.Unmarshal(raw, &o)
	})
	return o, err
}

// UserOrders returns a user's orders, newest first.
func (s *Store) UserOrders(userKey string) ([]Order, error) {
	var out []Order
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketOrders).ForEach(func(_, v []byte) error {
			var o Order
			if err := json.Unmarshal(v, &o); err != nil || o.UserKey != userKey {
				return err
			}
			out = append(out, o)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	// ids are random, so order by time and fall back to the id for equal stamps
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// AllOrders returns every stored order, newest first.
func (s *Store) AllOrders() ([]Order, error) {
	var out []Order
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketOrders).ForEach(func(_, v []byte) error {
			var o Order
			if err := json.Unmarshal(v, &o); err != nil {
				return err
			}
			out = append(out, o)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// SettleOrder records what the payment provider reports for an order, all in
// one transaction. paid means the money arrived: the order is marked paid and
// the user who placed it is given a month (see addMonth), but only the first
// time, so a report delivered twice (retries, replays) never pays out twice.
// It reports whether this call was the first. Other reports only move a
// pending order to failed, or a paid one to refunded, and always keep the
// provider's status as Detail.
func (s *Store) SettleOrder(id, uuid, status string, paid bool, now time.Time, month time.Duration, tests int) (Order, bool, error) {
	var o Order
	granted := false
	err := s.db.Update(func(tx *bolt.Tx) error {
		ub := tx.Bucket(bucketUsers)
		raw := tx.Bucket(bucketOrders).Get([]byte(id))
		if raw == nil {
			return ErrNotFound
		}
		if err := json.Unmarshal(raw, &o); err != nil {
			return err
		}
		if uuid != "" {
			o.UUID = uuid
		}
		o.Detail = status
		switch {
		case !paid:
			if o.Status == OrderPending && orderLost(status) {
				o.Status = OrderFailed
			}
			if o.Status == OrderPaid && status == "refund_paid" {
				o.Status = OrderRefunded
			}
		case o.Status == OrderPaid:
			return nil
		default:
			var u User
			if raw := ub.Get([]byte(o.UserKey)); raw == nil {
				return ErrNotFound
			} else if err := json.Unmarshal(raw, &u); err != nil {
				return err
			}
			addMonth(&u.Plan, month, tests, now)
			buf, err := json.Marshal(u)
			if err != nil {
				return err
			}
			if err := ub.Put([]byte(u.Key), buf); err != nil {
				return err
			}
			o.Status, o.PaidAt = OrderPaid, now
			granted = true
		}
		return putOrder(tx, o)
	})
	return o, granted, err
}

// orderLost says whether a provider status means the money will not arrive.
func orderLost(status string) bool {
	switch status {
	case "wrong_amount", "fail", "cancel", "system_fail", "locked", "expired":
		return true
	}
	return false
}

// DeleteDeadOrders removes orders abandoned before cutoff. Every order that
// was ever paid stays, as the record of what was bought and refunded.
func (s *Store) DeleteDeadOrders(cutoff time.Time) (int, error) {
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		n, err = deleteWhere(tx, bucketOrders, func(_, v []byte) bool {
			var o Order
			return json.Unmarshal(v, &o) == nil &&
				(o.Status == OrderPending || o.Status == OrderFailed) && o.CreatedAt.Before(cutoff)
		})
		return err
	})
	return n, err
}
