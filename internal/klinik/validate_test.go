package klinik

import (
	"encoding/json"
	"testing"
)

func sp(s string) *string  { return &s }
func fp(s string) *flexStr { f := flexStr(s); return &f }

func TestPasienValidateLaravelRules(t *testing.T) {
	_, f := pasienInput{}.validate(false, true)
	for _, k := range []string{"nama", "ttl", "tlp", "alamat", "gender", "instansi"} {
		if f[k] == "" {
			t.Errorf("%s harus wajib", k)
		}
	}
	if f["nomor"] != "" {
		t.Errorf("nomor opsional saat tambah")
	}
	_, f = pasienInput{}.validate(true, false)
	if f["nomor"] == "" || f["tlp"] != "" {
		t.Errorf("edit: nomor wajib, tlp opsional untuk terapis: %v", f)
	}

	v, f := pasienInput{
		Nama: sp("  Budi   Santoso "), TTL: sp("1990-01-02"), Tlp: fp("0812-3456 7890"), Alamat: sp("Malang"),
		Gender: sp("Laki - Laki"), Instansi: sp("-"), BB: fp("70,5"), TB: fp("172"), Nomor: fp("12"),
	}.validate(false, true)
	if len(f) != 0 {
		t.Fatalf("tidak boleh ada error: %v", f)
	}
	if v.nama != "Budi Santoso" || *v.tlp != "081234567890" || v.gender != "L" || *v.bb != 71 || *v.tb != 172 || *v.nomor != 12 {
		t.Errorf("nilai salah: %+v", v)
	}

	_, f = pasienInput{Tlp: fp("08xx"), BB: fp("abc"), TTL: sp("2999-01-01")}.validate(false, true)
	if f["tlp"] == "" || f["bb"] == "" || f["ttl"] == "" {
		t.Errorf("tlp/bb/ttl harus ditolak: %v", f)
	}
}

func TestPerawatanValidate(t *testing.T) {
	v, f := perawatanInput{Keluhan: sp(" Nyeri "), TglPeriksa: sp("2025-03-04")}.validate()
	if len(f) != 0 || *v.fields[0] != "Nyeri" || v.tgl.Format(layoutDate) != "2025-03-04" {
		t.Errorf("hasil salah: %v %v", f, v)
	}
	long := make([]byte, 256)
	for i := range long {
		long[i] = 'a'
	}
	_, f = perawatanInput{Analisa: sp(string(long)), TglPeriksa: sp("04-03-2025")}.validate()
	if f["analisa"] == "" || f["tgl_periksa"] == "" {
		t.Errorf("harus ditolak: %v", f)
	}
}

func TestFlexStr(t *testing.T) {
	var in struct {
		A *flexStr `json:"a"`
		B *flexStr `json:"b"`
		C *flexStr `json:"c"`
	}
	if err := json.Unmarshal([]byte(`{"a":60,"b":"170","c":null}`), &in); err != nil {
		t.Fatal(err)
	}
	if *in.A.ptr() != "60" || *in.B.ptr() != "170" || in.C.ptr() != nil {
		t.Errorf("flexStr salah: %v %v %v", in.A, in.B, in.C)
	}
}

func TestToken(t *testing.T) {
	a, _ := randomToken(40)
	b, _ := randomToken(40)
	if len(a) != 40 || a == b || len(hashToken(a)) != 64 {
		t.Errorf("token tidak acak / panjang salah")
	}
}
