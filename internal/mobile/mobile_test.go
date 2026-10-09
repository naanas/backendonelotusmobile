package mobile

import (
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// Rute statis (/sessions/bulk-move) dan berparameter (/sessions/:id) tidak boleh bentrok saat didaftarkan.
func TestRegisterRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r, nil, Config{})
	if len(r.Routes()) < 50 {
		t.Fatalf("rute terdaftar = %d", len(r.Routes()))
	}
}

func TestCanTransition(t *testing.T) {
	terapis := &StaffUser{ID: "7", Roles: []string{RoleTerapis}, Branches: []Branch{{ID: "mlg"}}}
	kasir := &StaffUser{ID: "8", Roles: []string{RoleKasir}, Branches: []Branch{{ID: "mlg"}}}
	kasirLain := &StaffUser{ID: "9", Roles: []string{RoleKasir}, Branches: []Branch{{ID: "sby"}}}
	own := func(status string, hv bool) *Session {
		s := &Session{Status: status, TherapistID: "7", BranchID: "mlg"}
		if hv {
			s.HomeVisit = &HomeVisit{Address: "Jl. Ijen"}
		}
		return s
	}
	other := &Session{Status: "arrived", TherapistID: "99", BranchID: "mlg"}

	cases := []struct {
		name string
		u    *StaffUser
		s    *Session
		to   string
		want bool
	}{
		{"terapis mulai sesi pasien hadir", terapis, own("arrived", false), "running", true},
		{"terapis mulai sebelum hadir", terapis, own("scheduled", false), "running", false},
		{"terapis home visit mulai setelah check-in", terapis, own("scheduled", true), "running", true},
		{"terapis mulai sesi terapis lain", terapis, other, "running", false},
		{"terapis tidak bisa membatalkan", terapis, own("scheduled", false), "cancelled", false},
		{"kasir tandai hadir", kasir, own("scheduled", false), "arrived", true},
		{"kasir tidak bisa menyelesaikan sesi", kasir, own("running", false), "done", false},
		{"kasir cabang lain", kasirLain, own("scheduled", false), "arrived", false},
		{"kasir terima booking", kasir, own("awaiting_confirmation", false), "scheduled", true},
		{"status akhir tidak bisa diubah", kasir, own("cancelled", false), "scheduled", false},
	}
	for _, c := range cases {
		if got := canTransition(c.u, c.s, c.to); got != c.want {
			t.Errorf("%s: canTransition = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestNormalizePhone(t *testing.T) {
	for in, want := range map[string]string{
		"0812 3456 7890":    "6281234567890",
		"+62 812-3456-7890": "6281234567890",
		"81234567890":       "6281234567890",
		"":                  "",
	} {
		if got := normalizePhone(in); got != want {
			t.Errorf("normalizePhone(%q) = %q, want %q", in, got, want)
		}
	}
	if validPhone("12345") || !validPhone("0812 3456 7890") || !validPhone("+6281234567890") {
		t.Error("validPhone salah")
	}
}

func TestMaskName(t *testing.T) {
	if got := maskName("Andi Pratama"); got != "An** Pr*****" {
		t.Errorf("maskName = %q", got)
	}
}

func TestOpeningHoursWindow(t *testing.T) {
	o := openingHours{"1": {"08:00", "20:00"}, "7": {"09:00", "17:00"}}
	mon := time.Date(2026, 10, 5, 10, 0, 0, 0, wib) // Senin
	open, close, ok := o.window(mon)
	if !ok || open.Hour() != 8 || close.Hour() != 20 {
		t.Fatalf("Senin = %v–%v %v", open, close, ok)
	}
	if _, _, ok := o.window(mon.AddDate(0, 0, 1)); ok {
		t.Error("Selasa tidak ada di jadwal → tutup")
	}
	if open, _, ok := o.window(mon.AddDate(0, 0, 6)); !ok || open.Hour() != 9 {
		t.Error("Minggu buka 09.00")
	}
}

func TestPatientInputValidate(t *testing.T) {
	h, w := 170, 1
	in := patientInput{Name: "  Dewi   Lestari ", BirthDate: "1999-05-12", Gender: "P", Phone: "0812 3456 7890", HeightCm: &h, WeightKg: &w}
	errs := in.validate(true)
	if _, ok := errs["weight_kg"]; !ok {
		t.Error("berat 1 kg harus ditolak")
	}
	if _, ok := errs["health_consent"]; !ok {
		t.Error("pasien baru wajib persetujuan data")
	}
	if in.Name != "Dewi Lestari" || in.phone != "6281234567890" || in.phone0() != "081234567890" {
		t.Errorf("normalisasi: %q %q %q", in.Name, in.phone, in.phone0())
	}
	future := patientInput{Name: "A", BirthDate: time.Now().AddDate(1, 0, 0).Format("2006-01-02"), Gender: "X", Phone: "123"}
	errs = future.validate(false)
	for _, f := range []string{"name", "birth_date", "gender", "phone"} {
		if _, ok := errs[f]; !ok {
			t.Errorf("field %s harus ditolak", f)
		}
	}
}
