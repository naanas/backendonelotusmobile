package jobs

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/db"
)

func msg(key string, vars map[string]any) db.MessageOutbox {
	raw, _ := json.Marshal(vars)
	return db.MessageOutbox{ID: uuid.New(), Channel: db.ChannelWhatsapp, Recipient: "+6281200000000", TemplateKey: &key, Variables: raw}
}

func TestRenderDefaults(t *testing.T) {
	f := FonnteSender{}
	got, err := f.render(context.Background(), msg("payment_reminder", map[string]any{"nama": "Ani", "tagihan": "INV-1", "sisa": 150000}))
	if err != nil {
		t.Fatal(err)
	}
	want := "Halo Ani, tagihan INV-1 di One Lotus masih tersisa Rp150.000. Pembayaran bisa lewat aplikasi One Lotus."
	if got != want {
		t.Fatalf("got %q", got)
	}
	if got, _ := f.render(context.Background(), msg("otp", map[string]any{"kode": "012345"})); got[:31] != "Kode masuk One Lotus Anda: 0123" {
		t.Fatalf("otp %q", got)
	}
}

func TestNormalizePhone(t *testing.T) {
	for in, want := range map[string]string{"+62 812-3456": "628123456", "08123456": "628123456", "628123456": "628123456"} {
		if got := NormalizePhone(in); got != want {
			t.Errorf("%s → %s, mau %s", in, got, want)
		}
	}
}

func TestAllowlistSkipsOthers(t *testing.T) {
	f := FonnteSender{Allow: map[string]bool{"6280000": true}, Client: &http.Client{Transport: failRT{t}}}
	ref, err := f.Send(context.Background(), msg("otp", map[string]any{"kode": "1"}))
	if err != nil || ref[:8] != "skipped-" {
		t.Fatalf("ref=%q err=%v", ref, err)
	}
}

type failRT struct{ t *testing.T }

func (r failRT) RoundTrip(*http.Request) (*http.Response, error) {
	r.t.Fatal("tidak boleh memanggil Fonnte untuk nomor di luar allowlist")
	return nil, nil
}
