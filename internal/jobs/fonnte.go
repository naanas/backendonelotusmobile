package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
)

// FonnteSender: WhatsApp lewat Fonnte (WA_PROVIDER=fonnte, FONNTE_TOKEN).
// Teks: `body` pesan (kampanye) → template WA owner (OW-14) per kunci → teks bawaan di bawah.
// Allow (WA_ALLOWLIST) tidak kosong → hanya nomor itu yang benar-benar dikirimi; lainnya dicatat & dilewati
// (pengaman saat menguji dengan data pasien asli).
type FonnteSender struct {
	Token  string
	Q      *db.Queries
	Client *http.Client
	Allow  map[string]bool
}

// NormalizePhone: +62 / 0 / 62 → 62xxxxxxxx.
func NormalizePhone(p string) string {
	p = strings.NewReplacer(" ", "", "-", "", "+", "").Replace(strings.TrimSpace(p))
	if strings.HasPrefix(p, "0") {
		p = "62" + p[1:]
	}
	return p
}

func (f FonnteSender) Channel() db.Channel { return db.ChannelWhatsapp }

func (f FonnteSender) Send(ctx context.Context, m db.MessageOutbox) (string, error) {
	target := NormalizePhone(m.Recipient)
	if len(f.Allow) > 0 && !f.Allow[target] {
		slog.Info("outbox (fonnte dilewati, di luar WA_ALLOWLIST)", "to", mask(m.Recipient), "template", deref(m.TemplateKey))
		return "skipped-" + m.ID.String()[:8], nil
	}
	text, err := f.render(ctx, m)
	if err != nil {
		return "", err
	}
	form := url.Values{"target": {target}, "message": {text}, "countryCode": {"62"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.fonnte.com/send", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", f.Token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := f.Client
	if c == nil {
		c = &http.Client{Timeout: 20 * time.Second}
	}
	res, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		Status bool            `json:"status"`
		Reason string          `json:"reason"`
		Detail string          `json:"detail"`
		ID     json.RawMessage `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("fonnte: respons tidak terbaca (HTTP %d)", res.StatusCode)
	}
	if !out.Status {
		return "", fmt.Errorf("fonnte: %s", firstNonEmpty(out.Reason, out.Detail, "ditolak"))
	}
	var ids []json.Number
	if json.Unmarshal(out.ID, &ids) == nil && len(ids) > 0 {
		return ids[0].String(), nil
	}
	return "fonnte", nil
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// Teks bawaan bila owner belum membuat template dengan kunci yang sama di OW-14.
var defaultWA = map[string]string{
	"otp":              "Kode masuk One Lotus Anda: {kode}\nJangan berikan kode ini kepada siapa pun.",
	"reminder_h1":      "Halo {nama}, mengingatkan jadwal terapi Anda di One Lotus {cabang} pada {jam} bersama {terapis}. Sampai jumpa!",
	"followup_h3":      "Halo {nama}, bagaimana kondisi Anda setelah terapi terakhir di One Lotus {cabang}? Balas pesan ini bila ada keluhan.",
	"booking_accepted": "Halo {nama}, booking Anda di One Lotus dikonfirmasi untuk {jam}. Sampai jumpa!",
	"booking_proposed": "Halo {nama}, jam yang Anda pilih sudah terisi. Klinik mengusulkan {jam}. Buka aplikasi One Lotus untuk menerima atau memilih jam lain.",
	"booking_rejected": "Halo {nama}, mohon maaf booking Anda belum bisa kami terima: {alasan}. Silakan pilih jadwal lain di aplikasi One Lotus.",
	"session_summary":  "Halo {nama}, ringkasan sesi terapi {tanggal}:\nNyeri: {nyeri_sebelum} → {nyeri_sesudah}\nTindakan: {treatments}\nSaran: {kesimpulan}",
	"exercise_program": "Halo {nama}, terapis mengirim program latihan rumah ({mulai}–{selesai}). Buka tab Latihan di aplikasi One Lotus.",
	"receipt":          "Halo {nama}, terima kasih. Struk {struk} sebesar {total} di One Lotus {cabang} tersedia di aplikasi One Lotus.",
	"payment_reminder": "Halo {nama}, tagihan {tagihan} di One Lotus masih tersisa {sisa}. Pembayaran bisa lewat aplikasi One Lotus.",
	"payment_link":     "Halo {nama}, tagihan {tagihan} sebesar {sisa}. Bayar lewat tautan berikut: {link}",
}

var moneyVars = map[string]bool{"sisa": true, "total": true}

func (f FonnteSender) render(ctx context.Context, m db.MessageOutbox) (string, error) {
	vars := map[string]any{}
	if len(m.Variables) > 0 {
		_ = json.Unmarshal(m.Variables, &vars)
	}
	if b := strings.TrimSpace(deref(m.Body)); b != "" {
		return fill(b, vars), nil
	}
	if b, ok := vars["body"].(string); ok && strings.TrimSpace(b) != "" {
		return b, nil
	}
	key := deref(m.TemplateKey)
	if key != "" && f.Q != nil {
		t, err := f.Q.TemplateByKey(ctx, key)
		if err == nil {
			var c struct {
				Body string `json:"body"`
			}
			_ = json.Unmarshal(t.Content, &c)
			if strings.TrimSpace(c.Body) != "" {
				return fill(c.Body, vars), nil
			}
		} else if !app.IsNoRows(err) {
			return "", err
		}
	}
	if d, ok := defaultWA[key]; ok {
		return fill(d, vars), nil
	}
	if len(vars) == 0 {
		return "", errors.New("pesan kosong: tidak ada template " + key)
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s: %s\n", k, show(k, vars[k]))
	}
	return strings.TrimSpace(b.String()), nil
}

func fill(text string, vars map[string]any) string {
	for k, v := range vars {
		text = strings.ReplaceAll(text, "{"+k+"}", show(k, v))
	}
	return text
}

func show(k string, v any) string {
	switch x := v.(type) {
	case nil:
		return "-"
	case float64:
		if moneyVars[k] {
			return rupiah(int64(x))
		}
		return fmt.Sprintf("%.0f", x)
	case []any:
		parts := make([]string, len(x))
		for i, p := range x {
			parts[i] = fmt.Sprint(p)
		}
		return strings.Join(parts, ", ")
	case string:
		if x == "" {
			return "-"
		}
		return x
	}
	return fmt.Sprint(v)
}

func rupiah(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprint(n)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-Rp" + b.String()
	}
	return "Rp" + b.String()
}
