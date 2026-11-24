// Package gateway: payment gateway (§10). Tripay closed payment; interface agar gateway lain bisa ditambah.
package gateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/onelotuspt/api/internal/platform/apperr"
)

type Item struct {
	SKU, Name string
	Price     int64
	Qty       int
}

type CreateRequest struct {
	Channel     string // kode channel Tripay: QRIS, BCAVA, OVO, …
	MerchantRef string
	Amount      int64
	Customer    string
	Phone       string
	Email       string
	Items       []Item
	Expires     time.Time
}

type CreateResult struct {
	Reference   string
	QRString    string
	PayCode     string
	CheckoutURL string
	ExpiresAt   time.Time
	Raw         json.RawMessage
}

// Status gateway dipetakan ke status pembayaran internal.
const (
	StatusPaid    = "PAID"
	StatusUnpaid  = "UNPAID"
	StatusExpired = "EXPIRED"
	StatusFailed  = "FAILED"
	StatusRefund  = "REFUND"
)

// ReportedAmount membaca nominal yang dilaporkan gateway dari raw response Status
// (Dupay: field "amount" transaksi; Tripay detail: "amount" = total dibayar pelanggan).
// ok=false kalau nominal nggak ada di response.
func ReportedAmount(raw json.RawMessage) (amount int64, ok bool) {
	var d struct {
		Amount *json.Number `json:"amount"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &d) != nil || d.Amount == nil {
		return 0, false
	}
	f, err := d.Amount.Float64()
	if err != nil {
		return 0, false
	}
	return int64(f + 0.5), true
}

type PaymentGateway interface {
	Enabled() bool
	Create(ctx context.Context, r CreateRequest) (*CreateResult, error)
	Status(ctx context.Context, reference string) (string, json.RawMessage, error)
	VerifyCallback(body []byte, signature string) bool
	Transactions(ctx context.Context, page int) ([]Transaction, bool, error)
}

type Transaction struct {
	Reference   string
	MerchantRef string
	Amount      int64
	Fee         int64
	Status      string
	PaidAt      *time.Time
}

var ErrDisabled = apperr.New(http.StatusServiceUnavailable, "gateway_unavailable", "Pembayaran non-tunai belum dikonfigurasi. Pakai tunai/transfer.")

type Tripay struct {
	base, apiKey, privateKey, merchant string
	http                               *http.Client
}

// NewTripay: production=false → sandbox.
func NewTripay(apiKey, privateKey, merchantCode string, production bool) *Tripay {
	base := "https://tripay.co.id/api-sandbox"
	if production {
		base = "https://tripay.co.id/api"
	}
	return &Tripay{base: base, apiKey: apiKey, privateKey: privateKey, merchant: merchantCode, http: &http.Client{Timeout: 20 * time.Second}}
}

func (t *Tripay) Enabled() bool {
	return t != nil && t.apiKey != "" && t.privateKey != "" && t.merchant != ""
}

func (t *Tripay) sign(s string) string {
	m := hmac.New(sha256.New, []byte(t.privateKey))
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil))
}

type envelope struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (t *Tripay) do(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	if !t.Enabled() {
		return nil, ErrDisabled
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.base+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := t.http.Do(req)
	if err != nil {
		return nil, apperr.New(http.StatusBadGateway, "payment_failed", "Gateway pembayaran tidak menjawab. Coba lagi.")
	}
	defer res.Body.Close()
	var env envelope
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&env); err != nil {
		return nil, fmt.Errorf("tripay %s: %d tidak bisa dibaca: %w", path, res.StatusCode, err)
	}
	if !env.Success {
		return nil, apperr.New(http.StatusPaymentRequired, "payment_failed", "Gateway menolak: "+env.Message)
	}
	return env.Data, nil
}

func (t *Tripay) Create(ctx context.Context, r CreateRequest) (*CreateResult, error) {
	items := make([]map[string]any, 0, len(r.Items))
	for _, it := range r.Items {
		items = append(items, map[string]any{"sku": it.SKU, "name": it.Name, "price": it.Price, "quantity": it.Qty})
	}
	raw, err := t.do(ctx, http.MethodPost, "/transaction/create", map[string]any{
		"method": r.Channel, "merchant_ref": r.MerchantRef, "amount": r.Amount,
		"customer_name": r.Customer, "customer_email": r.Email, "customer_phone": r.Phone,
		"order_items": items, "expired_time": r.Expires.Unix(),
		"signature": t.sign(t.merchant + r.MerchantRef + strconv.FormatInt(r.Amount, 10)),
	})
	if err != nil {
		return nil, err
	}
	var d struct {
		Reference   string `json:"reference"`
		QRString    string `json:"qr_string"`
		PayCode     string `json:"pay_code"`
		CheckoutURL string `json:"checkout_url"`
		ExpiredTime int64  `json:"expired_time"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	out := &CreateResult{Reference: d.Reference, QRString: d.QRString, PayCode: d.PayCode, CheckoutURL: d.CheckoutURL, Raw: raw,
		ExpiresAt: r.Expires}
	if d.ExpiredTime > 0 {
		out.ExpiresAt = time.Unix(d.ExpiredTime, 0).UTC()
	}
	return out, nil
}

// Status: ambil ulang status transaksi (callback tidak dipercaya mentah, §10).
func (t *Tripay) Status(ctx context.Context, reference string) (string, json.RawMessage, error) {
	raw, err := t.do(ctx, http.MethodGet, "/transaction/detail?reference="+url.QueryEscape(reference), nil)
	if err != nil {
		return "", nil, err
	}
	var d struct {
		Status string `json:"status"`
	}
	err = json.Unmarshal(raw, &d)
	return d.Status, raw, err
}

func (t *Tripay) VerifyCallback(body []byte, signature string) bool {
	if !t.Enabled() {
		return false
	}
	return hmac.Equal([]byte(t.sign(string(body))), []byte(signature))
}

// Transactions: riwayat transaksi merchant (rekonsiliasi OW-19), terbaru dulu.
func (t *Tripay) Transactions(ctx context.Context, page int) ([]Transaction, bool, error) {
	raw, err := t.do(ctx, http.MethodGet, "/merchant/transactions?per_page=50&sort=desc&page="+strconv.Itoa(page), nil)
	if err != nil {
		return nil, false, err
	}
	var d []struct {
		Reference   string `json:"reference"`
		MerchantRef string `json:"merchant_ref"`
		Amount      int64  `json:"amount"`
		TotalFee    int64  `json:"total_fee"`
		Status      string `json:"status"`
		PaidAt      int64  `json:"paid_at"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, false, err
	}
	out := make([]Transaction, 0, len(d))
	for _, x := range d {
		tx := Transaction{Reference: x.Reference, MerchantRef: x.MerchantRef, Amount: x.Amount, Fee: x.TotalFee, Status: x.Status}
		if x.PaidAt > 0 {
			at := time.Unix(x.PaidAt, 0).UTC()
			tx.PaidAt = &at
		}
		out = append(out, tx)
	}
	return out, len(d) == 50, nil
}

// Channel: metode API → kode channel Tripay.
func Channel(method string, vaBank, ewallet *string) (string, error) {
	switch method {
	case "qris":
		return "QRIS", nil
	case "va":
		if vaBank == nil {
			return "", apperr.Field("va_bank", "Pilih bank VA.")
		}
		ch := map[string]string{"bca": "BCAVA", "bni": "BNIVA", "bri": "BRIVA", "mandiri": "MANDIRIVA", "permata": "PERMATAVA"}[*vaBank]
		if ch == "" {
			return "", apperr.Field("va_bank", "Bank VA tidak didukung.")
		}
		return ch, nil
	case "ewallet":
		if ewallet == nil {
			return "", apperr.Field("ewallet", "Pilih e-wallet.")
		}
		ch := map[string]string{"ovo": "OVO", "dana": "DANA", "shopeepay": "SHOPEEPAY", "gopay": "QRIS"}[*ewallet]
		if ch == "" {
			return "", apperr.Field("ewallet", "E-wallet tidak didukung.")
		}
		return ch, nil
	case "payment_link":
		return "QRIS", nil // pasien membuka checkout_url Tripay
	}
	return "", apperr.Field("method", "Metode tidak didukung gateway.")
}
