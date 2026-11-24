package klinik

import "testing"

func TestIntakeOfCatatanLama(t *testing.T) {
	note := "Keluhan: nyeri lutut · sejak 2 minggu · penyebab: olahraga · rontgen: ada · Catatan: sore saja (form web)"
	in := intakeOf(nil, &note)
	if val(in.Keluhan) != "nyeri lutut" || val(in.LamaCedera) != "2 minggu" || val(in.Penyebab) != "olahraga" ||
		val(in.Rontgen) != "ada" || val(in.Catatan) != "sore saja" {
		t.Fatalf("intake salah: %+v", in)
	}
	free := "pinggang pegal"
	if in := intakeOf(nil, &free); val(in.Keluhan) != "pinggang pegal" {
		t.Fatalf("catatan bebas = keluhan, dapat %+v", in)
	}
	in = intakeOf([]byte(`{"keluhan":"bahu","penyebab":"","rontgen":"tidak"}`), &note)
	if val(in.Keluhan) != "bahu" || in.Penyebab != nil || val(in.Rontgen) != "tidak" {
		t.Fatalf("intake json salah: %+v", in)
	}
}

func TestValidatePasien(t *testing.T) {
	s := func(v string) *string { return &v }
	in := pasienInput{Nama: s("Budi"), TTL: s("1990-01-02"), Tlp: &flexStr{s("0812 3456 7890")}, Alamat: s("Malang"),
		Gender: s("Laki-laki"), Instansi: s("-"), BB: &flexStr{s("60,5")}, TB: &flexStr{s("170")}}
	v, f := in.validate(false, true)
	if len(f) > 0 {
		t.Fatalf("tidak boleh error: %v", f)
	}
	if v.gender != "male" || val(v.tlp) != "+6281234567890" || *v.bb != 60.5 || *v.tb != 170 || v.nomor != nil {
		t.Fatalf("nilai salah: %+v", v)
	}
	_, f = pasienInput{}.validate(true, true)
	for _, k := range []string{"nama", "ttl", "tlp", "alamat", "gender", "instansi", "nomor"} {
		if f[k] == "" {
			t.Errorf("field %s harus wajib", k)
		}
	}
}
