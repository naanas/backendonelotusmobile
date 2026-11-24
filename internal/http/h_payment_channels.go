package http

import (
	"context"
	nethttp "net/http"
	"strconv"
	"strings"

	"github.com/onelotuspt/api/internal/gateway"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// paymentChannelOut: satu pilihan bayar di aplikasi pasien (PS-08/PS-09).
type paymentChannelOut struct {
	Method    string `json:"method"`            // qris | va | ewallet
	VaBank    string `json:"va_bank,omitempty"` // bila method = va
	Ewallet   string `json:"ewallet,omitempty"` // bila method = ewallet
	Code      string `json:"code"`              // kode kanal di gateway
	Label     string `json:"label"`
	Logo      string `json:"logo,omitempty"`
	Fee       int64  `json:"fee"`       // biaya admin (dibebankan ke pasien)
	Total     int64  `json:"total"`     // amount + fee
	Available bool   `json:"available"` // false bila nominal di luar batas kanal
}

// Pilihan yang didukung aplikasi, urut tampil (lihat gateway.Channel).
var patientPayOptions = []struct{ method, key, label string }{
	{"qris", "", "QRIS"},
	{"va", "bca", "BCA Virtual Account"},
	{"va", "bni", "BNI Virtual Account"},
	{"va", "bri", "BRI Virtual Account"},
	{"va", "mandiri", "Mandiri Virtual Account"},
	{"va", "permata", "Permata Virtual Account"},
	{"ewallet", "ovo", "OVO"},
	{"ewallet", "dana", "DANA"},
	{"ewallet", "shopeepay", "ShopeePay"},
}

// GET /v1/patient/payment-channels?amount=125000[&code=BCAVA] (di luar spec):
// kanal bayar aktif + logo + biaya admin dari Dupay, dihitung untuk nominal [amount].
// Gateway tanpa daftar kanal (mis. Tripay langsung) → semua pilihan, biaya 0.
func (s *Server) patientPaymentChannels(w nethttp.ResponseWriter, r *nethttp.Request) {
	ctx := r.Context()
	if p := principal.From(ctx); !p.IsPatient() && !p.IsStaff() {
		apperr.Write(w, r, apperr.ErrAuthExpired)
		return
	}
	amount, err := strconv.ParseInt(r.URL.Query().Get("amount"), 10, 64)
	if err != nil || amount < 0 {
		apperr.Write(w, r, apperr.Field("amount", "Nominal tidak valid."))
		return
	}
	out, err := s.paymentChannels(r.Context(), amount, strings.TrimSpace(r.URL.Query().Get("code")))
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, out)
}

// paymentChannels: pilihan bayar + biaya admin untuk nominal [amount]; [only] = satu kode kanal saja.
func (s *Server) paymentChannels(ctx context.Context, amount int64, only string) ([]paymentChannelOut, error) {
	list, err := s.svc.Billing.GatewayChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := []paymentChannelOut{}
	for _, o := range patientPayOptions {
		var bank, wallet *string
		switch o.method {
		case "va":
			bank = &o.key
		case "ewallet":
			wallet = &o.key
		}
		code, err := gateway.Channel(o.method, bank, wallet)
		if err != nil || (only != "" && !strings.EqualFold(only, code)) {
			continue
		}
		item := paymentChannelOut{Method: o.method, Code: code, Label: o.label, Total: amount, Available: true}
		if bank != nil {
			item.VaBank = *bank
		}
		if wallet != nil {
			item.Ewallet = *wallet
		}
		if list != nil {
			ch, ok := gateway.FindChannel(list, code)
			if !ok {
				continue // kanal tidak aktif di gateway
			}
			if ch.Label != "" {
				item.Label = ch.Label
			}
			item.Logo = ch.Logo
			item.Fee = ch.Fee(amount)
			item.Total = amount + item.Fee
			item.Available = (ch.MinAmount == 0 || amount >= ch.MinAmount) && (ch.MaxAmount == 0 || amount <= ch.MaxAmount)
		}
		out = append(out, item)
	}
	return out, nil
}
