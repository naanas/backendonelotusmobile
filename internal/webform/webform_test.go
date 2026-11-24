package webform

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/platform/principal"
)

func testService(now time.Time) *Service {
	return &Service{d: app.New(nil, nil, func() time.Time { return now }), key: []byte("kunci-uji-0123456789-0123456789ab"), hits: map[string][]time.Time{}, avail: map[string]availEntry{}}
}

func TestTokenMembukaTagihanPemiliknyaSaja(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	s := testService(now)
	inv, pat := uuid.New(), uuid.New()
	tok := s.sign(inv, pat)

	ctx, err := s.open(context.Background(), inv, tok)
	if err != nil {
		t.Fatalf("token sah ditolak: %v", err)
	}
	if p := principal.From(ctx); !p.IsPatient() || p.PatientID == nil || *p.PatientID != pat {
		t.Fatalf("konteks pasien salah: %+v", p)
	}
	if _, err := s.open(context.Background(), uuid.New(), tok); err == nil {
		t.Fatal("token dipakai untuk tagihan lain seharusnya ditolak")
	}
	body, sig, _ := strings.Cut(tok, ".")
	if _, err := s.open(context.Background(), inv, body+"x."+sig); err == nil {
		t.Fatal("token diubah seharusnya ditolak")
	}
	other := testService(now)
	other.key = []byte("kunci-lain-0123456789-0123456789a")
	if _, err := other.open(context.Background(), inv, tok); err == nil {
		t.Fatal("token dari kunci lain seharusnya ditolak")
	}
	late := testService(now.Add(31 * 24 * time.Hour))
	late.key = s.key
	if _, err := late.open(context.Background(), inv, tok); err == nil {
		t.Fatal("token kedaluwarsa seharusnya ditolak")
	}
}

func TestBatasKirimPerIP(t *testing.T) {
	s := testService(time.Now())
	for i := 0; i < 5; i++ {
		if err := s.limit("1.2.3.4"); err != nil {
			t.Fatalf("kiriman ke-%d ditolak: %v", i+1, err)
		}
	}
	if err := s.limit("1.2.3.4"); err == nil {
		t.Fatal("kiriman ke-6 dalam 10 menit seharusnya ditolak")
	}
	if err := s.limit("5.6.7.8"); err != nil {
		t.Fatalf("IP lain tidak boleh ikut dibatasi: %v", err)
	}
}

func TestCatatanBookingDariIsianForm(t *testing.T) {
	in := Input{Complaint: " Nyeri lutut ", Since: "2 minggu", Cause: "Olahraga", XRay: "ada"}
	got := *in.note()
	want := "Keluhan: Nyeri lutut · sejak 2 minggu · penyebab: olahraga · rontgen: ada (form web)"
	if got != want {
		t.Fatalf("catatan = %q, mau %q", got, want)
	}
}

func TestTokenFileRontgen(t *testing.T) {
	s := testService(time.Now())
	id := uuid.New()
	tok := s.mac("file." + id.String())
	got, ok := s.openFile(tok)
	if !ok || got != id {
		t.Fatalf("token file sah ditolak: %v %v", got, ok)
	}
	for _, bad := range []string{
		"",
		"file." + id.String(), // tanpa tanda tangan
		strings.Replace(tok, id.String()[:8], "00000000", 1), // id diganti
		s.mac("x." + id.String()),                            // awalan lain (mis. token tagihan)
	} {
		if _, ok := s.openFile(bad); ok {
			t.Fatalf("token %q seharusnya ditolak", bad)
		}
	}
	other := testService(time.Now())
	other.key = []byte("kunci-lain-0123456789-0123456789a")
	if _, ok := other.openFile(tok); ok {
		t.Fatal("token dari kunci lain seharusnya ditolak")
	}
}

func TestBatasUnggahTerpisahDariBatasKirim(t *testing.T) {
	s := testService(time.Now())
	for i := 0; i < 15; i++ {
		if err := s.limitN("up:1.2.3.4", 15); err != nil {
			t.Fatalf("unggah ke-%d ditolak: %v", i+1, err)
		}
	}
	if err := s.limitN("up:1.2.3.4", 15); err == nil {
		t.Fatal("unggah ke-16 seharusnya ditolak")
	}
	if err := s.limit("1.2.3.4"); err != nil {
		t.Fatalf("kirim form tidak boleh ikut terblokir batas unggah: %v", err)
	}
}
