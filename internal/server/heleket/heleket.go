// Package heleket speaks the Heleket crypto payment API: it creates invoices,
// asks how they are going, and checks the callbacks that announce a payment.
// Every request carries the merchant id and a signature made with the
// payment API key; a callback is believed only when its signature holds.
package heleket

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultBase is Heleket's API. Tests point a Client at a server of their own.
const DefaultBase = "https://api.heleket.hk"

// ErrBadSignature marks a callback that does not carry a valid signature.
var ErrBadSignature = errors.New("heleket: callback signature is not valid")

// maxBody caps what is read from Heleket or from a caller of the callback.
const maxBody = 256 << 10

// Client is one merchant's access to the API. It holds no state and is safe
// for concurrent use.
type Client struct {
	base     string
	merchant string
	key      string
	http     *http.Client
}

// New returns a client for a merchant. Without a merchant id and an API key
// it is not Enabled and must not be used.
func New(base, merchantID, apiKey string) *Client {
	if base == "" {
		base = DefaultBase
	}
	return &Client{
		base:     strings.TrimRight(base, "/"),
		merchant: strings.TrimSpace(merchantID),
		key:      strings.TrimSpace(apiKey),
		// invoices can take a while during blockchain confirmations
		http: &http.Client{Timeout: 20 * time.Second},
	}
}

// Enabled reports whether the client can call the API.
func (c *Client) Enabled() bool { return c != nil && c.merchant != "" && c.key != "" }

// Sign is the signature of a request body: md5 of the base64 of the exact
// bytes followed by the API key.
func Sign(body []byte, apiKey string) string {
	sum := md5.Sum([]byte(base64.StdEncoding.EncodeToString(body) + apiKey))
	return hex.EncodeToString(sum[:])
}

// encode marshals v the way Heleket's server re-encodes what it receives
// before checking a signature: slashes escaped, HTML characters left alone.
// The body sent is these bytes, so both ways of checking agree.
func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	body := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return bytes.ReplaceAll(body, []byte("/"), []byte(`\/`)), nil
}

// call sends one signed request and returns the API's result field.
func (c *Client) call(ctx context.Context, path string, req any, out any) error {
	body := []byte("{}")
	if req != nil {
		var err error
		if body, err = encode(req); err != nil {
			return err
		}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("merchant", c.merchant)
	httpReq.Header.Set("sign", Sign(body, c.key))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return err
	}
	// the answer is {"state":0,"result":...}, or state 1 with a message
	var env struct {
		State   int             `json:"state"`
		Result  json.RawMessage `json:"result"`
		Message string          `json:"message"`
		Errors  map[string][]string
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("heleket: %s: HTTP %d: not the expected JSON", path, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || env.State != 0 {
		return &APIError{Path: path, Status: resp.StatusCode, State: env.State, Message: env.Message, Errors: env.Errors}
	}
	if out != nil && len(env.Result) > 0 && string(env.Result) != "null" {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("heleket: %s: decoding the result: %w", path, err)
		}
	}
	return nil
}

// APIError is a refusal by Heleket: a bad key, an invalid amount, a blocked
// merchant. It is the API's answer, not a network problem.
type APIError struct {
	Path    string
	Status  int
	State   int
	Message string
	Errors  map[string][]string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	if len(e.Errors) > 0 {
		var fields []string
		for k, v := range e.Errors {
			fields = append(fields, k+": "+strings.Join(v, ", "))
		}
		return fmt.Sprintf("heleket: %s: %s (%s)", e.Path, msg, strings.Join(fields, "; "))
	}
	return fmt.Sprintf("heleket: %s: %s", e.Path, msg)
}

// InvoiceRequest asks for a new invoice.
type InvoiceRequest struct {
	Amount      string `json:"amount"` // with a period, e.g. "1.00"
	Currency    string `json:"currency"`
	OrderID     string `json:"order_id"` // letters, digits, _ and - only
	URLCallback string `json:"url_callback,omitempty"`
	URLReturn   string `json:"url_return,omitempty"`  // the customer comes back without having paid
	URLSuccess  string `json:"url_success,omitempty"` // the customer comes back after paying
	Lifetime    int    `json:"lifetime,omitempty"`    // seconds, 300 to 43200 (3600 by default)
}

// Invoice is an invoice as Heleket describes it, on creation and when asked.
type Invoice struct {
	UUID     string `json:"uuid"`
	OrderID  string `json:"order_id"`
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
	URL      string `json:"url"` // Heleket's payment page
	IsFinal  bool   `json:"is_final"`
	Status   string `json:"payment_status"`
	Status2  string `json:"status"` // some answers carry this name instead
}

// State is the invoice's payment status under either of its names.
func (in *Invoice) State() string {
	if in.Status != "" {
		return in.Status
	}
	return in.Status2
}

// CreateInvoice asks Heleket for a new invoice and returns where the customer
// pays it.
func (c *Client) CreateInvoice(ctx context.Context, req InvoiceRequest) (*Invoice, error) {
	var out Invoice
	if err := c.call(ctx, "/v1/payment", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// InvoiceInfo asks how an invoice is going.
func (c *Client) InvoiceInfo(ctx context.Context, uuid string) (*Invoice, error) {
	var out Invoice
	err := c.call(ctx, "/v1/payment/info", struct {
		UUID string `json:"uuid"`
	}{uuid}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ---- callbacks ----

// Event is what a callback announces about an invoice.
type Event struct {
	Type     string `json:"type"` // payment or wallet
	UUID     string `json:"uuid"`
	OrderID  string `json:"order_id"`
	Amount   string `json:"amount"` // the invoiced amount, in its currency
	Status   string `json:"status"`
	Currency string `json:"currency"`
	TxID     string `json:"txid"`
	IsFinal  bool   `json:"is_final"`
}

// Successful reports whether a status means the money has arrived: paid
// exactly, or more than was asked.
func Successful(status string) bool { return status == "paid" || status == "paid_over" }

// Verify checks a callback's signature and returns what it announces. The
// signature covers the body as it was sent, without the sign member: keys in
// their original order and every value byte for byte, so the body is rebuilt
// from its raw bytes instead of being parsed and encoded again.
func Verify(body []byte, apiKey string) (Event, error) {
	var ev Event
	sign, rest, err := stripSign(body)
	if err != nil {
		return ev, err
	}
	if apiKey == "" || subtle.ConstantTimeCompare([]byte(Sign(rest, apiKey)), []byte(sign)) != 1 {
		return ev, ErrBadSignature
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, fmt.Errorf("heleket: callback body: %w", err)
	}
	return ev, nil
}

// Verify checks a callback the way Verify does, with this client's key.
func (c *Client) Verify(body []byte) (Event, error) { return Verify(body, c.key) }

// stripSign splits a callback into its signature and the JSON object it was
// computed over.
func stripSign(body []byte) (sign string, rest []byte, err error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return "", nil, fmt.Errorf("%w: not a JSON object", ErrBadSignature)
	}
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return "", nil, fmt.Errorf("%w: %v", ErrBadSignature, err)
		}
		key, _ := keyTok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return "", nil, fmt.Errorf("%w: %v", ErrBadSignature, err)
		}
		if key == "sign" {
			if json.Unmarshal(raw, &sign) != nil || sign == "" {
				return "", nil, fmt.Errorf("%w: sign is not a string", ErrBadSignature)
			}
			continue
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		kb, _ := json.Marshal(key)
		out.Write(kb)
		out.WriteByte(':')
		out.Write(raw)
	}
	if sign == "" {
		return "", nil, fmt.Errorf("%w: no sign member", ErrBadSignature)
	}
	out.WriteByte('}')
	return sign, out.Bytes(), nil
}

// ReadBody reads a callback body, refusing one that is too large.
func ReadBody(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, errors.New("heleket: callback body is too large")
	}
	return body, nil
}
