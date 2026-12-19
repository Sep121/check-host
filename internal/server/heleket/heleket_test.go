package heleket

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const key = "pay-secret"

// phpJSON is how Heleket's PHP server writes an object: slashes escaped.
const phpJSON = `{"type":"payment","uuid":"u-1","order_id":"ch-1","amount":"1.00","from":"Tabc\/def","status":"paid"}`

func sign(body string) string { return Sign([]byte(body), key) }

func TestSignIsTheDocumentedFormula(t *testing.T) {
	// md5 of the base64 of the body followed by the key
	encoded := base64.StdEncoding.EncodeToString([]byte(`{"a":1}`))
	if encoded != "eyJhIjoxfQ==" {
		t.Fatalf("the test's own example changed: %s", encoded)
	}
	sum := md5.Sum([]byte(encoded + key))
	if got, want := Sign([]byte(`{"a":1}`), key), hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("Sign = %s, want %s", got, want)
	}
	sum = md5.Sum([]byte(key))
	if got, want := Sign(nil, key), hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("Sign(empty) = %s, want %s", got, want)
	}
}

func TestEncodeWritesJSONThePHPWay(t *testing.T) {
	body, err := encode(map[string]any{"a": "https://x.test/p", "b": "<&>"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(body), `{"a":"https:\/\/x.test\/p","b":"<&>"}`; got != want {
		t.Fatalf("encode = %s, want %s", got, want)
	}
}

// fakeAPI stands in for Heleket's API: it records the last request and
// answers every call with the same status and body.
type fakeAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	req  *http.Request
	body []byte
}

func newFakeAPI(t *testing.T, status int, reply string) *fakeAPI {
	f := &fakeAPI{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.req, f.body = r, body
		f.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) client() *Client { return New(f.srv.URL, "merchant-1", key) }

func (f *fakeAPI) seen() (*http.Request, []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.req, f.body
}

func TestCreateInvoiceSignsTheExactBytesItSends(t *testing.T) {
	reply := `{"state":0,"result":{"uuid":"u-1","order_id":"ch-1","amount":"1.00","currency":"USD",` +
		`"url":"https://pay.heleket.hk/pay/u-1","payment_status":"check","is_final":false}}`
	api := newFakeAPI(t, 200, reply)
	inv, err := api.client().CreateInvoice(context.Background(), InvoiceRequest{
		Amount: "1.00", Currency: "USD", OrderID: "ch-1",
		URLCallback: "https://check-host.test/pay/heleket/callback", URLReturn: "https://check-host.test/?paid=ch-1", Lifetime: 3600,
	})
	if err != nil {
		t.Fatalf("CreateInvoice: %v", err)
	}
	seen, body := api.seen()
	if seen.Method != http.MethodPost || seen.URL.Path != "/v1/payment" {
		t.Fatalf("request = %s %s, want POST /v1/payment", seen.Method, seen.URL.Path)
	}
	if got := seen.Header.Get("merchant"); got != "merchant-1" {
		t.Fatalf("merchant header = %q", got)
	}
	if got, want := seen.Header.Get("sign"), Sign(body, key); got != want {
		t.Fatalf("sign header = %s, want the signature of the body sent %s", got, want)
	}
	// PHP escapes slashes, and so must the body the server re-encodes
	if !strings.Contains(string(body), `"url_callback":"https:\/\/check-host.test\/pay\/heleket\/callback"`) ||
		strings.Contains(string(body), "https://") {
		t.Fatalf("body = %s, want slashes escaped", body)
	}
	if inv.UUID != "u-1" || inv.OrderID != "ch-1" || inv.URL != "https://pay.heleket.hk/pay/u-1" || inv.State() != "check" || inv.IsFinal {
		t.Fatalf("invoice = %+v", inv)
	}
}

func TestInvoiceInfoAndRefusals(t *testing.T) {
	api := newFakeAPI(t, 200, `{"state":0,"result":{"uuid":"u-9","amount":"1.00","status":"paid_over","is_final":true}}`)
	inv, err := api.client().InvoiceInfo(context.Background(), "u-9")
	if err != nil {
		t.Fatalf("InvoiceInfo: %v", err)
	}
	seen, body := api.seen()
	if seen.URL.Path != "/v1/payment/info" || string(body) != `{"uuid":"u-9"}` || seen.Header.Get("sign") != Sign(body, key) {
		t.Fatalf("request = %s %q", seen.URL.Path, body)
	}
	if inv.State() != "paid_over" || !inv.IsFinal { // the status under its other name
		t.Fatalf("invoice = %+v", inv)
	}

	api = newFakeAPI(t, 422, `{"state":1,"errors":{"amount":["validation.required"]}}`)
	_, err = api.client().CreateInvoice(context.Background(), InvoiceRequest{Amount: "x", Currency: "USD", OrderID: "ch-2"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 422 || !strings.Contains(err.Error(), "amount: validation.required") {
		t.Fatalf("validation refusal = %v, want an APIError naming the field", err)
	}

	api = newFakeAPI(t, 200, `{"state":1,"message":"You are forbidden"}`)
	if _, err = api.client().InvoiceInfo(context.Background(), "u-1"); err == nil || !strings.Contains(err.Error(), "You are forbidden") {
		t.Fatalf("refusal = %v, want Heleket's message", err)
	}

	api = newFakeAPI(t, 502, "<html>bad gateway</html>")
	if _, err = api.client().InvoiceInfo(context.Background(), "u-1"); err == nil {
		t.Fatal("a non-JSON answer was taken for success")
	}
}

func TestVerifyChecksTheSignatureOverTheOriginalBytes(t *testing.T) {
	signed := `{"sign":"` + sign(phpJSON) + `",` + phpJSON[1:]
	ev, err := Verify([]byte(signed), key)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if ev.Type != "payment" || ev.OrderID != "ch-1" || ev.UUID != "u-1" || ev.Amount != "1.00" || ev.Status != "paid" {
		t.Fatalf("event = %+v", ev)
	}
	// the signature may come last, as in the documentation's example
	if _, err := Verify([]byte(phpJSON[:len(phpJSON)-1]+`,"sign":"`+sign(phpJSON)+`"}`), key); err != nil {
		t.Fatalf("Verify with the signature last: %v", err)
	}

	for name, body := range map[string]string{
		"another status":  strings.Replace(signed, `"status":"paid"`, `"status":"paid_over"`, 1),
		"another amount":  strings.Replace(signed, `"amount":"1.00"`, `"amount":"9.00"`, 1),
		"slashes decoded": strings.Replace(signed, `\/`, `/`, 1),
		"no sign":         phpJSON,
		"empty sign":      `{"sign":"",` + phpJSON[1:],
		"not an object":   `[` + phpJSON + `]`,
		"not JSON":        ` payment `,
		"truncated":       signed[:len(signed)/2],
	} {
		if _, err := Verify([]byte(body), key); !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: err = %v, want ErrBadSignature", name, err)
		}
	}
	if _, err := Verify([]byte(signed), "another-key"); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("another key: err = %v, want ErrBadSignature", err)
	}
	if _, err := Verify([]byte(signed), ""); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("no key: err = %v, want ErrBadSignature", err)
	}
}

func TestSuccessfulAndEnabled(t *testing.T) {
	for status, want := range map[string]bool{"paid": true, "paid_over": true, "process": false, "wrong_amount": false, "": false} {
		if got := Successful(status); got != want {
			t.Errorf("Successful(%q) = %v", status, got)
		}
	}
	var off *Client
	if off.Enabled() || New("", "", key).Enabled() || New("", "m-1", "").Enabled() {
		t.Fatal("a client without a merchant and a key is not Enabled")
	}
	if !New("", "m-1", key).Enabled() {
		t.Fatal("a client with both is Enabled")
	}
	if New("", "", "") == nil || New("", "m-1", key).base != DefaultBase {
		t.Fatal("New must default to Heleket's API")
	}
}

func TestReadBodyRefusesTooMuch(t *testing.T) {
	big := strings.NewReader(strings.Repeat("x", maxBody+10))
	if _, err := ReadBody(big); err == nil {
		t.Fatal("an oversized body was read")
	}
	if _, err := ReadBody(strings.NewReader("{}")); err != nil {
		t.Fatalf("a small body: %v", err)
	}
}
