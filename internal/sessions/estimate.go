package sessions

import (
	"math"

	"github.com/onelotuspt/api/internal/db"
)

// TransportEstimate: jarak lurus cabang → alamat, biaya transport (km dibulatkan ke atas × tarif/km cabang),
// dan apakah masih dalam jangkauan home visit cabang (home_visit_max_km kosong = dilayani).
// Rumus yang sama dipakai saat sesi home visit dibuat, jadi estimasi = yang ditagihkan.
func TransportEstimate(branch db.Branch, lat, lng float64) (km float64, fee int64, inArea bool) {
	km = Haversine(branch.Lat, branch.Lng, lat, lng)
	fee = int64(math.Ceil(km)) * branch.TransportRatePerKm
	inArea = true
	if max, ok := numeric(branch.HomeVisitMaxKm); ok && km > max {
		inArea = false
	}
	return km, fee, inArea
}

// MaxKm: batas jangkauan home visit cabang (ok=false bila tidak dibatasi).
func MaxKm(branch db.Branch) (float64, bool) { return numeric(branch.HomeVisitMaxKm) }
