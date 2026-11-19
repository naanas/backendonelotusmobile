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
	"strconv"
	"strings"
	"time"

	"github.com/onelotuspt/api/internal/platform/apperr"
)

// Dupay mengimplementasikan PaymentGateway melalui orchestrator Dupay (POST /v1/charge, GET /v1/charge/:id, POST /v1/charge/:id/sync).
type Dupay struct {
	base, apiKey, secretKey string
	http                    *http.Client
	channels                channelCache
}

func NewDupay(baseURL, apiKey, secretKey string) *Dupay {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "http://localhost:8080"
	}
	return &Dupay{
		base:      base,
		apiKey:    strings.TrimSpace(apiKey),
		secretKey: strings.TrimSpace(secretKey),
		http:      &http.Client{Timeout: 25 * time.Second},
	}
}

func (d *Dupay) Enabled() bool {
	return d != nil && d.apiKey != "" && d.secretKey != ""
}

func (d *Dupay) sign(data string) string {
	m := hmac.New(sha256.New, []byte(d.secretKey))
	m.Write([]byte(data))
	return hex.EncodeToString(m.Sum(nil))
}

type dupayEnvelope struct {
	Status  string          `json:"status"`
	Message string          `json:"message"`
	Error   json.RawMessage `json:"error"`
	Data    json.RawMessage `json:"data"`
}

func (e dupayEnvelope) errText() string {
	if len(e.Error) > 0 && string(e.Error) != "null" {
		var s string
		if err := json.Unmarshal(e.Error, &s); err == nil && s != "" {
			return s
		}
		var obj struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		}
		if err := json.Unmarshal(e.Error, &obj); err == nil && obj.Message != "" {
			return obj.Message
		}
		return string(e.Error)
	}
	return e.Message
}

type dupayTrx struct {
	ID              string  `json:"id"`
	OrderID         string  `json:"order_id"`
	Amount          float64 `json:"amount"`
	PaymentMethod   string  `json:"payment_method"`
	Status          string  `json:"status"`
	PGReferenceID   string  `json:"pg_reference_id"`
	CheckoutURL     string  `json:"checkout_url"`
	PaymentCode     string  `json:"payment_code"`
	PaymentDeeplink string  `json:"payment_deeplink"`
	PGResponse      string  `json:"pg_response"`
}

func (d *Dupay) do(ctx context.Context, method, path string, body any, idempotencyKey string) (json.RawMessage, error) {
	if !d.Enabled() {
		return nil, ErrDisabled
	}
	var bodyBytes []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		bodyBytes = b
	}
	var r io.Reader
	if len(bodyBytes) > 0 {
		r = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.base+path, r)
	if err != nil {
		return nil, err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := d.sign(string(bodyBytes) + ts)

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-KEY", d.apiKey)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Signature", sig)
	if idempotencyKey != "" {
		req.Header.Set("X-Idempotency-Key", idempotencyKey)
	}

	res, err := d.http.Do(req)
	if err != nil {
		return nil, apperr.New(http.StatusBadGateway, "payment_failed", "Gateway pembayaran Dupay tidak menjawab. Coba lagi.")
	}
	defer res.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("dupay %s: gagal baca response: %w", path, err)
	}

	var env dupayEnvelope
	if err := json.Unmarshal(rawBody, &env); err != nil {
		// Biasanya halaman HTML dari proxy/hosting di depan Dupay (502/503 saat service mati atau sedang bangun).
		cause := fmt.Errorf("dupay %s (%d): response bukan JSON valid: %w; body: %q", path, res.StatusCode, err, snippet(rawBody))
		if res.StatusCode >= 500 {
			return nil, apperr.New(http.StatusBadGateway, "payment_failed",
				"Gateway pembayaran sedang tidak bisa dihubungi. Coba lagi sebentar lagi.").WithCause(cause)
		}
		return nil, cause
	}

	if res.StatusCode >= 400 {
		msg := env.errText()
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", res.StatusCode)
		}
		return nil, apperr.New(http.StatusPaymentRequired, "payment_failed", "Gateway menolak: "+msg)
	}

	return env.Data, nil
}

func (d *Dupay) Create(ctx context.Context, r CreateRequest) (*CreateResult, error) {
	methodCode := strings.ToLower(strings.TrimSpace(r.Channel))
	raw, err := d.do(ctx, http.MethodPost, "/v1/charge", map[string]any{
		"order_id":       r.MerchantRef,
		"amount":         r.Amount,
		"currency":       "IDR",
		"payment_method": methodCode,
		// Batas bayar diteruskan ke PG supaya QR/VA nggak bisa dibayar setelah kedaluwarsa di OneLotus.
		"expired_at": expiredAt(r.Expires),
	}, r.MerchantRef)
	if err != nil {
		return nil, err
	}

	var trx dupayTrx
	if err := json.Unmarshal(raw, &trx); err != nil {
		return nil, err
	}

	// Ekstrak detail tambahan dari pg_response (mis. Tripay qr_string / pay_code / expired_time) bila tersedia.
	var pgExtra struct {
		Data struct {
			QRString    string `json:"qr_string"`
			QRUrl       string `json:"qr_url"`
			PayCode     string `json:"pay_code"`
			CheckoutURL string `json:"checkout_url"`
			ExpiredTime int64  `json:"expired_time"`
		} `json:"data"`
	}
	if trx.PGResponse != "" {
		_ = json.Unmarshal([]byte(trx.PGResponse), &pgExtra)
	}

	isQRIS := strings.Contains(methodCode, "qris")
	isVA := strings.HasSuffix(methodCode, "va")

	qrString := pgExtra.Data.QRString
	payCode := pgExtra.Data.PayCode
	checkoutURL := trx.PaymentDeeplink
	if checkoutURL == "" {
		checkoutURL = trx.CheckoutURL
	}
	if checkoutURL == "" {
		checkoutURL = pgExtra.Data.CheckoutURL
	}

	if isQRIS {
		if qrString == "" {
			qrString = trx.PaymentCode
		}
		if qrString == "" {
			qrString = pgExtra.Data.QRUrl
		}
		if qrString == "" {
			qrString = checkoutURL
		}
		payCode = ""
	} else if isVA {
		if payCode == "" {
			payCode = trx.PaymentCode
		}
		qrString = ""
	} else {
		// E-wallet / payment link
		qrString = ""
		payCode = ""
	}

	ref := trx.ID
	if ref == "" {
		ref = r.MerchantRef
	}

	out := &CreateResult{
		Reference:   ref,
		QRString:    qrString,
		PayCode:     payCode,
		CheckoutURL: checkoutURL,
		ExpiresAt:   r.Expires,
		Raw:         raw,
	}
	if pgExtra.Data.ExpiredTime > 0 {
		out.ExpiresAt = time.Unix(pgExtra.Data.ExpiredTime, 0).UTC()
	}
	return out, nil
}

// snippet memotong body response untuk log (tanpa memenuhi log dengan halaman HTML penuh).
func snippet(b []byte) string {
	const max = 300
	s := strings.TrimSpace(string(b))
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}

func expiredAt(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func mapDupayStatus(st string) string {
	switch strings.ToUpper(strings.TrimSpace(st)) {
	case "SUCCESS", "PAID":
		return StatusPaid
	case "EXPIRED":
		return StatusExpired
	case "FAILED", "CANCELLED":
		return StatusFailed
	case "REFUNDED", "REFUND":
		return StatusRefund
	default:
		return StatusUnpaid
	}
}

func (d *Dupay) Status(ctx context.Context, reference string) (string, json.RawMessage, error) {
	raw, err := d.do(ctx, http.MethodGet, "/v1/charge/"+reference, nil, "")
	if err != nil {
		return "", nil, err
	}
	var trx dupayTrx
	if err := json.Unmarshal(raw, &trx); err != nil {
		return "", raw, err
	}
	// Jika masih PENDING di Dupay, minta Dupay sync langsung ke PG target.
	if strings.EqualFold(trx.Status, "PENDING") {
		if syncRaw, syncErr := d.do(ctx, http.MethodPost, "/v1/charge/"+reference+"/sync", nil, ""); syncErr == nil {
			var synced dupayTrx
			if json.Unmarshal(syncRaw, &synced) == nil && synced.Status != "" {
				trx = synced
				raw = syncRaw
			}
		}
	}
	return mapDupayStatus(trx.Status), raw, nil
}

func (d *Dupay) VerifyCallback(body []byte, signature string) bool {
	if !d.Enabled() || signature == "" {
		return false
	}
	return hmac.Equal([]byte(strings.ToLower(d.sign(string(body)))), []byte(strings.ToLower(strings.TrimSpace(signature))))
}

func (d *Dupay) Transactions(_ context.Context, _ int) ([]Transaction, bool, error) {
	return nil, false, nil
}
