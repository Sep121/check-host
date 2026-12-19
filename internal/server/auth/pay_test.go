package auth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sep121/check-host/internal/server/heleket"
	"github.com/Sep121/check-host/internal/server/store"
)

// fakeHeleket stands in for Heleket's API: it checks every request the way
// the real one does and remembers the invoices it gave out, so tests can
// send the callbacks Heleket would send.
type fakeHeleket struct {
	srv   *httptest.Server
	key   string // the payment API key; the merchant is "merchant-1"
	mu    sync.Mutex
	byID  map[string]*heleket.Invoice // invoices by order id
	next  int
	fail  string // when set, the API refuses new invoices with this message
	infos int    // status requests received
	last  invoiceSeen
}

type invoiceSeen struct {
	orderID, uuid, amount, currency, callback, returnURL string
	lifetime                                             int
	escaped                                              bool // slashes escaped, PHP style
}

func newFakeHeleket(t *testing.T) *fakeHeleket {
	h := &fakeHeleket{key: "pay-secret", byID: map[string]*heleket.Invoice{}}
	h.srv = httptest.NewServer(http.HandlerFunc(h.serve))
	t.Cleanup(h.srv.Close)
	return h
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (h *fakeHeleket) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("merchant") != "merchant-1" {
		answer(w, map[string]any{"state": 1, "message": "Wrong merchant"})
		return
	}
	if r.Header.Get("sign") != heleket.Sign(body, h.key) {
		answer(w, map[string]any{"state": 1, "message": "Wrong key / You are forbidden"})
		return
	}
	// the body escapes slashes; decoding gives them back as written here
	var req struct {
		OrderID   string `json:"order_id"`
		UUID      string `json:"uuid"`
		Amount    string `json:"amount"`
		Currency  string `json:"currency"`
		Callback  string `json:"url_callback"`
		ReturnURL string `json:"url_return"`
		Lifetime  int    `json:"lifetime"`
	}
	_ = json.Unmarshal(body, &req)
	h.mu.Lock()
	defer h.mu.Unlock()
	switch r.URL.Path {
	case "/v1/payment":
		h.last = invoiceSeen{orderID: req.OrderID, uuid: req.UUID, amount: req.Amount, currency: req.Currency,
			callback: req.Callback, returnURL: req.ReturnURL, lifetime: req.Lifetime,
			escaped: bytes.Contains(body, []byte(`:\/\/`))}
		if h.fail != "" {
			answer(w, map[string]any{"state": 1, "message": h.fail})
			return
		}
		h.next++
		inv := &heleket.Invoice{
			UUID: fmt.Sprintf("uuid-%d", h.next), OrderID: req.OrderID, Amount: req.Amount, Currency: req.Currency,
			URL: h.srv.URL + "/pay/" + fmt.Sprint(h.next), Status: "check",
		}
		h.byID[req.OrderID] = inv
		answer(w, map[string]any{"state": 0, "result": inv})
	case "/v1/payment/info":
		h.infos++
		for _, inv := range h.byID {
			if inv.UUID == req.UUID {
				answer(w, map[string]any{"state": 0, "result": inv})
				return
			}
		}
		answer(w, map[string]any{"state": 1, "message": "Not found"})
	default:
		http.NotFound(w, r)
	}
}

// setStatus changes Heleket's view of an order.
func (h *fakeHeleket) setStatus(orderID, status string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.byID[orderID].Status = status
}

// callback builds the body Heleket POSTs for an order: PHP-encoded, with the
// signature first in the object. signed=false leaves a wrong signature.
func (h *fakeHeleket) callback(t *testing.T, orderID, status, amount string, signed bool) []byte {
	t.Helper()
	h.mu.Lock()
	uuid := h.byID[orderID].UUID
	h.mu.Unlock()
	members := strings.Join([]string{
		`"type":"payment"`, `"uuid":"` + uuid + `"`, `"order_id":"` + orderID + `"`, `"amount":"` + amount + `"`,
		`"payment_amount":"1.01000000"`, `"merchant_amount":"0.99000000"`, `"is_final":true`, `"status":"` + status + `"`,
		`"from":"TSender\/Wallet"`, `"network":"tron"`, `"currency":"USD"`, `"txid":"aa\/bb\/cc"`,
	}, ",")
	sign := heleket.Sign([]byte("{"+members+"}"), h.key)
	if !signed { // a digit flipped, whatever the real signature starts with
		flip := "0"
		if sign[0] == '0' {
			flip = "1"
		}
		sign = flip + sign[1:]
	}
	return []byte(`{"sign":"` + sign + `",` + members + `}`)
}

// buyRequest is a POST /api/buy from the site's own page, as the browser of
// req would send it.
func buyRequest(req *http.Request) *http.Request {
	out := httptest.NewRequest(http.MethodPost, "https://check-host.test/api/buy", strings.NewReader("{}"))
	out.Header.Set("Sec-Fetch-Site", "same-origin")
	if c, err := req.Cookie(cookieSession); err == nil {
		out.AddCookie(c)
	}
	return out
}

func decodeBody(t *testing.T, r io.Reader) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.NewDecoder(r).Decode(&m); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return m
}

// payFixture is a signed-in visitor on a site that takes payments.
type payFixture struct {
	*fixture
	h    *fakeHeleket
	sess *http.Cookie
}

func newPayFixture(t *testing.T) *payFixture {
	f := newFixture(t)
	h := newFakeHeleket(t)
	f.m.pay = heleket.New(h.srv.URL, "merchant-1", h.key)
	f.m.offer = Offer{Price: "1.00", Currency: "USD", Tests: 500, Days: 30}
	_, req := f.login(t, "google", nil)
	sess, _ := req.Cookie(cookieSession)
	return &payFixture{fixture: f, h: h, sess: sess}
}

func (f *payFixture) buy(sess *http.Cookie, site string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "https://check-host.test/api/buy", strings.NewReader("{}"))
	req.Header.Set("Sec-Fetch-Site", site)
	if sess != nil {
		req.AddCookie(sess)
	}
	w := httptest.NewRecorder()
	f.m.HandleBuy(w, req)
	return w
}

// paidBuy buys and returns the order id; any other outcome fails the test.
func (f *payFixture) paidBuy(t *testing.T) string {
	t.Helper()
	f.tick(time.Second) // purchases happen moments apart, as they do outside tests
	resp := f.buy(f.sess, "same-origin").Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("buy: status %d, want 200: %v", resp.StatusCode, decodeBody(t, resp.Body))
	}
	m := decodeBody(t, resp.Body)
	id, _ := m["order"].(string)
	url, _ := m["url"].(string)
	if !strings.HasPrefix(id, "ch-") || !strings.HasPrefix(url, f.h.srv.URL+"/pay/") {
		t.Fatalf("buy answered %v, want an order id and Heleket's payment page", m)
	}
	return id
}

// hook is Heleket POSTing a callback.
func (f *payFixture) hook(body []byte) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.m.HandleWebhook(w, httptest.NewRequest(http.MethodPost, "https://check-host.test/pay/heleket/callback", bytes.NewReader(body)))
	return w
}

func (f *payFixture) askOrder(sess *http.Cookie, id string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	if sess == nil { // not signed in
		f.m.HandleOrder(w, f.get("/api/order/"+id))
		return w
	}
	f.m.HandleOrder(w, f.get("/api/order/"+id, sess))
	return w
}

func (f *payFixture) orderStatus(t *testing.T, sess *http.Cookie, id string) map[string]any {
	t.Helper()
	w := f.askOrder(sess, id)
	if w.Result().StatusCode != http.StatusOK {
		t.Fatalf("order %s: status %d, want 200", id, w.Result().StatusCode)
	}
	return decodeBody(t, w.Result().Body)
}

func (f *payFixture) plan(t *testing.T) MePlan {
	return meOf(t, f.m, f.get("/api/me", f.sess)).Plan
}

func TestOfferStaysHiddenUntilPaymentsWork(t *testing.T) {
	// a site without a payment gateway sells nothing
	f := newFixture(t)
	_, sess := f.login(t, "google", nil)
	if me := meOf(t, f.m, sess); me.Offer.Available {
		t.Fatalf("offer without a gateway = %+v", me.Offer)
	}
	w := httptest.NewRecorder()
	f.m.HandleBuy(w, buyRequest(sess))
	if w.Result().StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("buy without a gateway: %d, want 503", w.Result().StatusCode)
	}
}

func TestBuyNeedsAnAccountAndASameSiteRequest(t *testing.T) {
	f := newPayFixture(t)
	me := meOf(t, f.m, f.get("/api/me"))
	if me.Offer != (MeOffer{Available: true, Price: "1.00", Currency: "USD", Tests: 500, Days: 30}) {
		t.Fatalf("offer = %+v", me.Offer)
	}
	if resp := f.buy(nil, "same-origin").Result(); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("buy without signing in: %d, want 401", resp.StatusCode)
	}
	if resp := f.buy(f.sess, "cross-site").Result(); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site buy: %d, want 403", resp.StatusCode)
	}
	w := httptest.NewRecorder()
	f.m.HandleBuy(w, httptest.NewRequest(http.MethodGet, "https://check-host.test/api/buy", nil))
	if w.Result().StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET buy: %d, want 405", w.Result().StatusCode)
	}
	if orders, _ := f.st.UserOrders("google:user-1"); len(orders) != 0 {
		t.Fatalf("refused buys left %d orders", len(orders))
	}
}

func TestPaymentGrantsAMonthOnce(t *testing.T) {
	f := newPayFixture(t)
	id := f.paidBuy(t)
	if f.plan(t).Active {
		t.Fatal("opening a payment granted a plan")
	}

	// the invoice is ours: our callbacks, our price, an hour to pay
	f.h.mu.Lock()
	seen := f.h.last
	f.h.mu.Unlock()
	want := invoiceSeen{orderID: id, amount: "1.00", currency: "USD", lifetime: 3600,
		callback: "https://check-host.test/pay/heleket/callback", returnURL: "https://check-host.test/?paid=" + id, escaped: true}
	if seen != want {
		t.Fatalf("invoice asked for = %+v, want %+v", seen, want)
	}

	// nothing is believed without a valid signature
	if resp := f.hook(f.h.callback(t, id, "paid", "1.00", false)).Result(); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unsigned callback: %d, want 400", resp.StatusCode)
	}
	if f.plan(t).Active {
		t.Fatal("an unsigned callback granted a plan")
	}
	if resp := f.hook(f.h.callback(t, id, "paid", "1.00", true)).Result(); resp.StatusCode != http.StatusOK {
		t.Fatalf("paid callback: %d, want 200", resp.StatusCode)
	}
	until := f.now.Add(30 * 24 * time.Hour)
	if p := f.plan(t); !p.Active || !p.Until.Equal(until) || p.Left != 500 || p.Used != 0 {
		t.Fatalf("plan after paying = %+v", p)
	}

	// the same report again changes nothing, and an order that is not ours is ignored
	if resp := f.hook(f.h.callback(t, id, "paid", "1.00", true)).Result(); resp.StatusCode != http.StatusOK {
		t.Fatalf("replayed callback: %d, want 200", resp.StatusCode)
	}
	strangers := `{"order_id":"ch-unknown","uuid":"uuid-x","status":"paid","amount":"1.00","currency":"USD"}`
	f.hook([]byte(`{"sign":"` + heleket.Sign([]byte(strangers), f.h.key) + `",` + strangers[1:]))
	if p := f.plan(t); !p.Until.Equal(until) {
		t.Fatalf("plan moved by a replay: %+v", p)
	}
	if o, _ := f.st.GetOrder("ch-unknown"); o.ID != "" {
		t.Fatal("a callback invented an order")
	}

	// more than was asked is still a payment
	id2 := f.paidBuy(t)
	f.hook(f.h.callback(t, id2, "paid_over", "1.00", true))
	if p := f.plan(t); !p.Until.Equal(until.Add(30 * 24 * time.Hour)) {
		t.Fatalf("plan after a second payment = %+v, want the month after the first", p)
	}

	// a payment that falls short is not one, and a lost order closes
	id3 := f.paidBuy(t)
	f.hook(f.h.callback(t, id3, "paid", "0.50", true))
	if p := f.plan(t); !p.Until.Equal(until.Add(30 * 24 * time.Hour)) {
		t.Fatalf("a short payment changed the plan: %+v", p)
	}
	if st := f.orderStatus(t, f.sess, id3)["status"]; st != store.OrderPending {
		t.Fatalf("a short payment closed the order: %v", st)
	}
	id4 := f.paidBuy(t)
	f.hook(f.h.callback(t, id4, "cancel", "1.00", true))
	if st := f.orderStatus(t, f.sess, id4)["status"]; st != store.OrderFailed {
		t.Fatalf("a cancelled order = %v, want failed", st)
	}
	if orders, _ := f.st.UserOrders("google:user-1"); len(orders) != 4 || orders[0].ID != id4 || orders[3].ID != id {
		t.Fatalf("orders = %+v, want four, newest first", orders)
	}
}

func TestComingBackBeforeTheCallback(t *testing.T) {
	f := newPayFixture(t)
	id := f.paidBuy(t)
	if st := f.orderStatus(t, f.sess, id); st["status"] != store.OrderPending || st["plan"] == nil {
		t.Fatalf("order before paying = %v", st)
	}
	// asked again at once, the page is answered without bothering Heleket
	f.orderStatus(t, f.sess, id)
	if f.h.infos != 1 {
		t.Fatalf("Heleket was asked %d times, want 1", f.h.infos)
	}

	// Heleket knows and the callback has not arrived: asking is enough
	f.h.setStatus(id, "paid")
	f.tick(3 * time.Second)
	st := f.orderStatus(t, f.sess, id)
	if st["status"] != store.OrderPaid || !f.plan(t).Active {
		t.Fatalf("order after Heleket says paid = %v, plan %+v", st, f.plan(t))
	}
	f.tick(time.Second)
	f.orderStatus(t, f.sess, id)
	if f.h.infos != 2 {
		t.Fatalf("Heleket was asked %d times, want 2 (a paid order is not asked about again)", f.h.infos)
	}
}

func TestOrdersArePrivateToTheirOwner(t *testing.T) {
	f := newPayFixture(t)
	id := f.paidBuy(t)
	if resp := f.askOrder(nil, id).Result(); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("anonymous order lookup: %d, want 404", resp.StatusCode)
	}
	// another account cannot read it either
	_, otherReq := f.login(t, "google", map[string]any{"sub": "user-2"})
	other, _ := otherReq.Cookie(cookieSession)
	if resp := f.askOrder(other, id).Result(); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("another user's order lookup: %d, want 404", resp.StatusCode)
	}
	if resp := f.askOrder(f.sess, "").Result(); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("empty order id: %d, want 404", resp.StatusCode)
	}
	if resp := f.askOrder(f.sess, id+"x").Result(); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown order id: %d, want 404", resp.StatusCode)
	}
}

func TestBuySurvivesHeleketRefusing(t *testing.T) {
	f := newPayFixture(t)
	f.h.fail = "You are forbidden"
	if resp := f.buy(f.sess, "same-origin").Result(); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("buy while Heleket refuses: %d, want 502", resp.StatusCode)
	}
	if orders, _ := f.st.UserOrders("google:user-1"); len(orders) != 1 || orders[0].Status != store.OrderFailed {
		t.Fatalf("orders after a refused buy = %+v, want one failed", orders)
	}
	f.h.fail = ""
	// a visitor cannot pile up unpaid invoices
	for i := 0; i < maxPendingOrders; i++ {
		f.paidBuy(t)
	}
	if resp := f.buy(f.sess, "same-origin").Result(); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("a fourth open payment: %d, want 429", resp.StatusCode)
	}
	f.tick(61 * time.Minute) // the session (an hour in this fixture) has lapsed too
	_, again := f.login(t, "google", nil)
	f.sess, _ = again.Cookie(cookieSession)
	f.paidBuy(t) // the unpaid ones from an hour ago no longer count
	// housekeeping forgets the unpaid ones in time
	if err := f.m.Cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	f.tick(8 * 24 * time.Hour)
	if err := f.m.Cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if orders, _ := f.st.UserOrders("google:user-1"); len(orders) != 0 {
		t.Fatalf("orders left after cleanup = %+v, want none (none was paid)", orders)
	}
}

func TestWebhookIsOffWithoutAGateway(t *testing.T) {
	f := newFixture(t)
	w := httptest.NewRecorder()
	f.m.HandleWebhook(w, httptest.NewRequest(http.MethodPost, "https://check-host.test/pay/heleket/callback", strings.NewReader("{}")))
	if w.Result().StatusCode != http.StatusNotFound {
		t.Fatalf("webhook without a gateway: %d, want 404", w.Result().StatusCode)
	}
}
