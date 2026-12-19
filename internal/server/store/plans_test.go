package store

import (
	"errors"
	"testing"
	"time"
)

var (
	day0  = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	month = 30 * 24 * time.Hour
)

// planStore is a store with one account, google:1, that has never paid.
func planStore(t *testing.T) *Store {
	t.Helper()
	st := testStore(t)
	if err := st.PutUser(User{Key: "google:1", Provider: "google", Subject: "1", CreatedAt: day0}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	return st
}

func planOf(t *testing.T, st *Store) Plan {
	t.Helper()
	u, err := st.GetUser("google:1")
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	return u.Plan
}

func TestGrantMonthAppendsAndRestarts(t *testing.T) {
	st := planStore(t)
	if planOf(t, st).Active(day0) {
		t.Fatal("a never-paid user must not count as paid")
	}

	// the first payment starts the plan now
	if _, err := st.GrantMonth("google:1", month, 500, day0); err != nil {
		t.Fatalf("grant: %v", err)
	}
	if p := planOf(t, st); !p.Active(day0) || !p.Start.Equal(day0) || !p.Until.Equal(day0.Add(month)) || p.Used != 0 {
		t.Fatalf("plan after the first payment = %+v", p)
	}

	// paying again while this month still has tests buys the month after it
	later := day0.Add(10 * 24 * time.Hour)
	if _, err := st.GrantMonth("google:1", month, 500, later); err != nil {
		t.Fatalf("second grant: %v", err)
	}
	if p := planOf(t, st); !p.Start.Equal(day0) || !p.Until.Equal(day0.Add(2*month)) {
		t.Fatalf("plan after paying ahead = %+v, want the month appended", p)
	}

	// with this month used up, paying starts the next month at once
	for i := 0; i < 500; i++ {
		if _, err := st.TakePlanTest("google:1", 500, month, later); err != nil {
			t.Fatalf("take %d: %v", i+1, err)
		}
	}
	if _, err := st.TakePlanTest("google:1", 500, month, later); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("take beyond the month: err = %v, want ErrQuotaExceeded", err)
	}
	spent := later.Add(time.Hour)
	if _, err := st.GrantMonth("google:1", month, 500, spent); err != nil {
		t.Fatalf("third grant: %v", err)
	}
	if p := planOf(t, st); !p.Start.Equal(spent) || p.Used != 0 || !p.Until.Equal(day0.Add(3*month)) {
		t.Fatalf("plan after paying an exhausted month = %+v, want a month from now and every paid day kept", p)
	}
	if _, err := st.TakePlanTest("google:1", 500, month, spent); err != nil {
		t.Fatalf("take in the new month: %v", err)
	}

	// once the plan has run out, a payment starts over from that day
	again := day0.Add(200 * 24 * time.Hour)
	if planOf(t, st).Active(again) {
		t.Fatal("plan still active 200 days after two-plus months")
	}
	if _, err := st.GrantMonth("google:1", month, 500, again); err != nil {
		t.Fatalf("grant after the end: %v", err)
	}
	if p := planOf(t, st); !p.Start.Equal(again) || !p.Until.Equal(again.Add(month)) || p.Used != 0 {
		t.Fatalf("plan after coming back = %+v", p)
	}

	// a grant of no length takes the plan away
	if _, err := st.GrantMonth("google:1", 0, 500, again); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if p := planOf(t, st); p.Active(again) || !p.Until.IsZero() {
		t.Fatalf("plan after revoking = %+v", p)
	}

	if _, err := st.GrantMonth("google:nobody", month, 500, again); !errors.Is(err, ErrNotFound) {
		t.Fatalf("grant to an unknown user: err = %v, want ErrNotFound", err)
	}
	if _, err := st.TakePlanTest("google:nobody", 500, month, again); !errors.Is(err, ErrNotFound) {
		t.Fatalf("take as an unknown user: err = %v, want ErrNotFound", err)
	}
	if all, _ := st.AllUsers(); len(all) != 1 {
		t.Fatalf("%d users stored, want only the seeded one", len(all))
	}
}

func TestPlanMonthsFollowEachOther(t *testing.T) {
	st := planStore(t)
	for i := 0; i < 3; i++ {
		if _, err := st.GrantMonth("google:1", month, 10, day0); err != nil {
			t.Fatalf("grant %d: %v", i+1, err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := st.TakePlanTest("google:1", 10, month, day0); err != nil {
			t.Fatalf("take %d: %v", i+1, err)
		}
	}
	// the last day of the month is still the same month
	last := day0.Add(month - time.Second)
	if p, err := st.TakePlanTest("google:1", 10, month, last); err != nil || p.Used != 4 {
		t.Fatalf("take on the last day = %+v, %v, want the 4th of the first month", p, err)
	}
	// the next month starts with a clean count
	next := day0.Add(month)
	if p, err := st.TakePlanTest("google:1", 10, month, next); err != nil || p.Used != 1 || !p.Start.Equal(day0.Add(month)) {
		t.Fatalf("take in the second month = %+v, %v, want it counted from zero", p, err)
	}
	if p := planOf(t, st); !p.MonthEnd(month).Equal(day0.Add(2 * month)) {
		t.Fatalf("month end = %v, want the end of the second month", p.MonthEnd(month))
	}
	// the last month ends with the plan
	if p := planOf(t, st); !(Plan{Start: day0.Add(2 * month), Until: day0.Add(3 * month)}).MonthEnd(month).Equal(day0.Add(3 * month)) {
		t.Fatalf("last month ends at %v, want the end of the plan", p.MonthEnd(month))
	}
	// months left unused are skipped whole, and each still holds its tests
	third := day0.Add(2*month + 48*time.Hour)
	if p, err := st.TakePlanTest("google:1", 10, month, third); err != nil || p.Used != 1 || !p.Start.Equal(day0.Add(2*month)) {
		t.Fatalf("take in the third month = %+v, %v", p, err)
	}
	if _, err := st.TakePlanTest("google:1", 10, month, day0.Add(3*month)); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("take after the plan ended: err = %v, want ErrQuotaExceeded", err)
	}

	// a test goes back only to the month it came from
	st2 := planStore(t)
	st2.GrantMonth("google:1", month, 10, day0)
	p, _ := st2.TakePlanTest("google:1", 10, month, day0)
	if err := st2.ReturnPlanTest("google:1", day0.Add(month)); err != nil {
		t.Fatalf("return: %v", err)
	}
	if got := planOf(t, st2); got.Used != 1 {
		t.Fatalf("returning to another month changed the count to %d", got.Used)
	}
	if err := st2.ReturnPlanTest("google:1", p.Start); err != nil {
		t.Fatalf("return: %v", err)
	}
	if got := planOf(t, st2); got.Used != 0 {
		t.Fatalf("count after the return = %d, want 0", got.Used)
	}
	if err := st2.ReturnPlanTest("google:1", p.Start); err != nil || planOf(t, st2).Used != 0 {
		t.Fatalf("a second return must not go below zero: used = %d, %v", planOf(t, st2).Used, err)
	}
	if err := st2.ReturnPlanTest("google:nobody", p.Start); !errors.Is(err, ErrNotFound) {
		t.Fatalf("return as an unknown user: err = %v, want ErrNotFound", err)
	}

	// a plan that does not count tests never runs out
	if _, err := st2.GrantMonth("google:1", 0, 0, day0); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	st2.GrantMonth("google:1", month, 0, day0)
	for i := 0; i < 1000; i++ {
		if _, err := st2.TakePlanTest("google:1", 0, month, day0); err != nil {
			t.Fatalf("uncounted take %d: %v", i+1, err)
		}
	}
}

func TestSettleOrderGrantsOnce(t *testing.T) {
	st := planStore(t)
	o := Order{ID: "ch-1", UserKey: "google:1", Amount: "1.00", Currency: "USD", Status: OrderPending, CreatedAt: day0}
	if err := st.PutOrder(o); err != nil {
		t.Fatalf("put order: %v", err)
	}

	// a status that is not a payment leaves the order open
	got, granted, err := st.SettleOrder("ch-1", "uuid-1", "confirm_check", false, day0, month, 500)
	if err != nil || granted || got.Status != OrderPending || got.Detail != "confirm_check" || got.UUID != "uuid-1" {
		t.Fatalf("intermediate report = %+v, granted %v, %v", got, granted, err)
	}
	if planOf(t, st).Active(day0) {
		t.Fatal("an unpaid order granted a plan")
	}

	// the paid report grants the month, the first time only
	paid := day0.Add(time.Hour)
	if got, granted, err = st.SettleOrder("ch-1", "uuid-1", "paid", true, paid, month, 500); err != nil || !granted {
		t.Fatalf("paid report = %+v, granted %v, %v", got, granted, err)
	}
	if got.Status != OrderPaid || !got.PaidAt.Equal(paid) || got.Detail != "paid" {
		t.Fatalf("order after payment = %+v", got)
	}
	if p := planOf(t, st); !p.Start.Equal(paid) || !p.Until.Equal(paid.Add(month)) {
		t.Fatalf("plan after payment = %+v", p)
	}
	if got, granted, err = st.SettleOrder("ch-1", "uuid-1", "paid", true, day0.Add(2*time.Hour), month, 500); err != nil || granted {
		t.Fatalf("a second delivery granted again: granted %v, %v", granted, err)
	}
	if got, granted, err = st.SettleOrder("ch-1", "uuid-1", "paid_over", true, day0.Add(3*time.Hour), month, 500); err != nil || granted {
		t.Fatalf("a later success report granted again: granted %v, %v", granted, err)
	}
	if p := planOf(t, st); !p.Until.Equal(paid.Add(month)) {
		t.Fatalf("plan moved by a repeated report: %+v", p)
	}

	// a refund is recorded and leaves the plan alone
	if got, granted, err = st.SettleOrder("ch-1", "uuid-1", "refund_paid", false, day0.Add(4*time.Hour), month, 500); err != nil || granted || got.Status != OrderRefunded {
		t.Fatalf("refund report = %+v, granted %v, %v", got, granted, err)
	}
	if planOf(t, st).Until != paid.Add(month) {
		t.Fatal("a refund changed the plan")
	}

	// a lost order closes, and money that arrives anyway still counts
	if err := st.PutOrder(Order{ID: "ch-2", UserKey: "google:1", Amount: "1.00", Currency: "USD", Status: OrderPending, CreatedAt: day0}); err != nil {
		t.Fatalf("put order: %v", err)
	}
	if got, granted, err = st.SettleOrder("ch-2", "uuid-2", "cancel", false, day0.Add(time.Hour), month, 500); err != nil || granted || got.Status != OrderFailed {
		t.Fatalf("cancel report = %+v, granted %v, %v", got, granted, err)
	}
	if got, granted, err = st.SettleOrder("ch-2", "uuid-2", "paid", true, day0.Add(2*time.Hour), month, 500); err != nil || !granted || got.Status != OrderPaid {
		t.Fatalf("paid after a cancel = %+v, granted %v, %v", got, granted, err)
	}

	// an order whose user is gone cannot be paid out, and stays open for a retry
	st.PutOrder(Order{ID: "ch-3", UserKey: "google:gone", Amount: "1.00", Currency: "USD", Status: OrderPending, CreatedAt: day0})
	if _, _, err = st.SettleOrder("ch-3", "uuid-3", "paid", true, day0, month, 500); !errors.Is(err, ErrNotFound) {
		t.Fatalf("settle for a missing user: err = %v, want ErrNotFound", err)
	}
	if got, _ := st.GetOrder("ch-3"); got.Status != OrderPending || got.PaidAt != (time.Time{}) {
		t.Fatalf("a failed settlement left changes: %+v", got)
	}
	if _, _, err = st.SettleOrder("ch-nope", "uuid", "paid", true, day0, month, 500); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown order: err = %v, want ErrNotFound", err)
	}

	// listings and housekeeping
	if list, err := st.UserOrders("google:1"); err != nil || len(list) != 2 || list[0].ID != "ch-2" || list[1].ID != "ch-1" {
		t.Fatalf("UserOrders = %+v, %v, want ch-2 then ch-1", list, err)
	}
	if all, err := st.AllOrders(); err != nil || len(all) != 3 {
		t.Fatalf("AllOrders = %d orders, %v", len(all), err)
	}
	if n, err := st.DeleteDeadOrders(day0.Add(8 * 24 * time.Hour)); err != nil || n != 1 {
		t.Fatalf("DeleteDeadOrders = %d, %v, want only the dead pending one", n, err)
	}
	if _, err := st.GetOrder("ch-3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dead order still there: %v", err)
	}
	for _, id := range []string{"ch-1", "ch-2"} {
		if _, err := st.GetOrder(id); err != nil {
			t.Fatalf("settled order %s removed: %v", id, err)
		}
	}
}
