package klinik

import (
	"strings"
	"testing"
)

func TestNormalTanggal(t *testing.T) {
	for in, want := range map[string]string{"7/12/2026": "07-12-2026", "07-12": "07-12", "1990-01-02": "02-01-1990", "12.2026": "12-2026"} {
		if got := normalTanggal(in); got != want {
			t.Errorf("normalTanggal(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCariPasien(t *testing.T) {
	cek := func(cari string, admin bool, ada, tidak []string) {
		t.Helper()
		where, _, args, n := cariPasien(cari, admin, 1)
		teks := where
		for _, a := range args[:n] {
			teks += " " + a.(string)
		}
		for _, s := range ada {
			if !strings.Contains(teks, s) {
				t.Errorf("%q: tidak ada %q dalam %s", cari, s, teks)
			}
		}
		for _, s := range tidak {
			if strings.Contains(teks, s) {
				t.Errorf("%q: seharusnya tidak ada %q dalam %s", cari, s, teks)
			}
		}
	}
	cek("6105", false, []string{"p.number::text LIKE", "6105%"}, []string{"p.phone", "birth_date"})
	cek("Budi", false, []string{"lower(p.name) LIKE", "%budi%"}, []string{"p.number", "gender"})
	cek("07-12-1990", false, []string{"birth_date", "record_date", "%07-12-1990%"}, nil)
	cek("7/12", false, []string{"%07-12%"}, nil)
	cek("1990", false, []string{"birth_date", "p.number::text"}, nil)
	cek("Laki - Laki", false, []string{"p.gender =", "male"}, nil)
	cek("perempuan", false, []string{"female"}, nil)
	cek("ani batu", false, []string{"%ani%", "%batu%", ") AND ("}, nil)
	cek("0812 3456", true, []string{"p.phone", "%812%"}, nil)
	cek("0812 3456", false, nil, []string{"p.phone"})
	cek("081234567890", true, []string{"+6281234567890"}, nil)
	if w, _, _, _ := cariPasien("  ", true, 1); w != "" {
		t.Errorf("kosong: %q", w)
	}
}

func TestCariKolom(t *testing.T) {
	w, o, a, n, ok := cariKolom("nomor", "61", 1)
	if !ok || !strings.Contains(w, "p.number::text") || n != 1 || len(a) != 2 || o == "" {
		t.Fatalf("nomor: %s %s %v", w, o, a)
	}
	w, _, a, _, _ = cariKolom("ttl", "7/12", 1)
	if !strings.Contains(w, "birth_date") || a[0] != "%07-12%" {
		t.Fatalf("ttl: %s %v", w, a)
	}
	w, _, a, _, _ = cariKolom("gender", "Laki-Laki", 1)
	if a[0] != "%laki - laki%" || strings.Count(w, "LIKE") != 1 {
		t.Fatalf("gender: %s %v", w, a)
	}
	_, _, a, _, _ = cariKolom("nama", "50%_", 1)
	if a[0] != `%50\%\_%` {
		t.Fatalf("escape: %v", a)
	}
	if w, _, _, _, ok := cariKolom("nama", "  ", 1); !ok || w != "" {
		t.Fatalf("kosong")
	}
	if _, _, _, _, ok := cariKolom("hp", "0812", 1); ok {
		t.Fatalf("kolom tak dikenal harus fallback")
	}
}
