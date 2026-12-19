package auth

import (
	"encoding/json"
	"errors"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Sep121/check-host/internal/server/heleket"
	"github.com/Sep121/check-host/internal/server/store"
)

// ---- payments ----

const (
	// invoiceLifetime is how long a customer has to pay (Heleket allows
	// 300 to 43200 seconds).
	invoiceLifetime = 3600
	// maxPendingOrders is how many unpaid invoices a user may open within
	// an hour; each click opens one.
	maxPendingOrders = 3
	// pollEvery throttles the status a user's page asks for per order, since
	// each ask is a request to Heleket.
	pollEvery = 3 * time.Second
	// maxOrderID bounds the path segment looked up as an order.
	maxOrderID = 64
)

// sameSite reports whether a state-changing request comes from the site's
// own pages: the session cookie is SameSite=Lax, and the Fetch Metadata
// header is checked on top of that (see logout).
func sameSite(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin" || site == "none"
}

// HandleBuy serves POST /api/buy: it opens a payment for the signed-in user
// and answers where the customer pays: {"url": "...", "order": "..."}.
func (m *Manager) HandleBuy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		httpError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if !sameSite(r) {
		httpError(w, http.StatusForbidden, "cross-site request refused")
		return
	}
	id := m.Identify(r)
	if !id.SignedIn {
		httpError(w, http.StatusUnauthorized, "Sign in to buy tests.")
		return
	}
	if !m.offerView().Available {
		httpError(w, http.StatusServiceUnavailable, "Payments are not available right now.")
		return
	}
	now := m.now()
	pending := 0
	if orders, err := m.st.UserOrders(id.User.Key); err != nil {
		log.Printf("pay: cannot list the orders of %s: %v", id.User.Key, err)
		httpError(w, http.StatusInternalServerError, "The payment could not be started. Please try again.")
		return
	} else {
		for _, o := range orders {
			if o.Status == store.OrderPending && o.CreatedAt.After(now.Add(-time.Hour)) {
				pending++
			}
		}
	}
	if pending >= maxPendingOrders {
		httpError(w, http.StatusTooManyRequests, "You already have unpaid payments open. Finish one of them first.")
		return
	}

	suffix, _ := randomHex(12)
	order := store.Order{
		ID:        "ch-" + suffix,
		UserKey:   id.User.Key,
		Amount:    m.offer.Price,
		Currency:  m.offer.Currency,
		Status:    store.OrderPending,
		CreatedAt: now,
	}
	if err := m.st.PutOrder(order); err != nil {
		log.Printf("pay: cannot record an order for %s: %v", id.User.Key, err)
		httpError(w, http.StatusInternalServerError, "The payment could not be started. Please try again.")
		return
	}
	back := m.baseURL + "/?paid=" + order.ID
	inv, err := m.pay.CreateInvoice(r.Context(), heleket.InvoiceRequest{
		Amount:      order.Amount,
		Currency:    order.Currency,
		OrderID:     order.ID,
		URLCallback: m.baseURL + "/pay/heleket/callback",
		URLReturn:   back,
		URLSuccess:  back,
		Lifetime:    invoiceLifetime,
	})
	if err != nil {
		log.Printf("pay: Heleket refused order %s: %v", order.ID, err)
		order.Status, order.Detail = store.OrderFailed, "not created"
		_ = m.st.PutOrder(order)
		httpError(w, http.StatusBadGateway, "The payment could not be started. Please try again.")
		return
	}
	if u, err := url.Parse(inv.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		log.Printf("pay: Heleket answered order %s without a payment page", order.ID)
		order.Status, order.Detail = store.OrderFailed, "no payment page"
		_ = m.st.PutOrder(order)
		httpError(w, http.StatusBadGateway, "The payment could not be started. Please try again.")
		return
	}
	order.UUID = inv.UUID
	if err := m.st.PutOrder(order); err != nil {
		log.Printf("pay: cannot record invoice of order %s: %v", order.ID, err)
	}
	log.Printf("pay: order %s opened by user %s (%s %s)", order.ID, id.User.Key, order.Amount, order.Currency)
	writeJSON(w, map[string]string{"url": inv.URL, "order": order.ID})
}

// HandleOrder serves GET /api/order/{id} to the user who placed the order. A
// pending order is asked about at Heleket first, so a customer who comes
// back before the callback arrives still sees the payment counted.
func (m *Manager) HandleOrder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		httpError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/order/")
	if id == "" || len(id) > maxOrderID {
		httpError(w, http.StatusNotFound, "order not found")
		return
	}
	who := m.Identify(r)
	o, err := m.st.GetOrder(id)
	if err != nil || !who.SignedIn || o.UserKey != who.User.Key {
		httpError(w, http.StatusNotFound, "order not found")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if o.Status == store.OrderPending && o.UUID != "" && m.pay.Enabled() && m.pollAllowed(id) {
		inv, err := m.pay.InvoiceInfo(r.Context(), o.UUID)
		if err != nil {
			log.Printf("pay: cannot ask about order %s: %v", o.ID, err)
		} else {
			o, _, _ = m.settle(o.ID, inv.UUID, inv.State(), inv.Amount, inv.Currency)
		}
	}
	view := map[string]any{
		"id": o.ID, "status": o.Status, "detail": o.Detail, "amount": o.Amount, "currency": o.Currency,
		"created_at": o.CreatedAt, "paid_at": o.PaidAt,
	}
	if u, err := m.st.GetUser(who.User.Key); err == nil {
		view["plan"] = m.planView(u.Plan, m.now())
	}
	writeJSON(w, view)
}

// polls remembers when a page last asked about each pending order.
var polls struct {
	sync.Mutex
	last map[string]time.Time
}

// pollAllowed reports whether order id may be asked about at Heleket now.
func (m *Manager) pollAllowed(id string) bool {
	now := m.now()
	polls.Lock()
	defer polls.Unlock()
	if polls.last == nil || len(polls.last) > 10000 {
		polls.last = map[string]time.Time{}
	}
	if t, ok := polls.last[id]; ok && now.Sub(t) < pollEvery {
		return false
	}
	polls.last[id] = now
	return true
}

// HandleWebhook serves POST /pay/heleket/callback, where Heleket announces
// every change of an invoice. Only a correctly signed report is believed.
func (m *Manager) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if !m.pay.Enabled() {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	body, err := heleket.ReadBody(r.Body)
	if err != nil {
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}
	ev, err := m.pay.Verify(body)
	if err != nil {
		log.Printf("pay: callback rejected: %v", err)
		http.Error(w, "bad signature", http.StatusBadRequest)
		return
	}
	o, granted, err := m.settle(ev.OrderID, ev.UUID, ev.Status, ev.Amount, ev.Currency)
	switch {
	case errors.Is(err, store.ErrNotFound):
		log.Printf("pay: callback for an unknown order %q (status %s)", truncate(ev.OrderID, 64), ev.Status)
	case err != nil:
		// a 500 makes Heleket send the report again
		log.Printf("pay: cannot record callback for order %s: %v", o.ID, err)
		http.Error(w, "cannot record", http.StatusInternalServerError)
		return
	default:
		log.Printf("pay: order %s: %s (uuid %s, txid %s)%s", o.ID, ev.Status, ev.UUID, truncate(ev.TxID, 80),
			map[bool]string{true: " - month granted", false: ""}[granted])
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte("OK"))
}

// settle records what Heleket says about an order, from a callback or from a
// status request, and grants the month when the money has arrived.
func (m *Manager) settle(orderID, uuid, status, amount, currency string) (store.Order, bool, error) {
	now := m.now()
	paid := heleket.Successful(status)
	if paid && !m.amountPaid(amount, currency) {
		// the invoice was ours and signed by Heleket, so this cannot really
		// happen; if it does, the money needs a human look
		log.Printf("pay: order %s reported %s for %s %s, want at least %s %s; nothing granted",
			orderID, status, amount, currency, m.offer.Price, m.offer.Currency)
		paid = false
	}
	return m.st.SettleOrder(orderID, uuid, status, paid, now, m.month, m.q.MonthTests())
}

// amountPaid reports whether amount currency is at least the offered price.
func (m *Manager) amountPaid(amount, currency string) bool {
	if !strings.EqualFold(currency, m.offer.Currency) {
		return false
	}
	got, okG := new(big.Rat).SetString(strings.TrimSpace(amount))
	want, okW := new(big.Rat).SetString(strings.TrimSpace(m.offer.Price))
	return okG && okW && got.Cmp(want) >= 0
}

// httpError answers a JSON error, as the API endpoints do.
func httpError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
