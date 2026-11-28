package bookings

// HomeVisitInfo: data yang front desk perlukan untuk memutuskan booking home visit (KS-09).
type HomeVisitInfo struct {
	Address      string   `json:"address"`
	Landmark     string   `json:"landmark,omitempty"`
	Lat          *float64 `json:"lat"`
	Lng          *float64 `json:"lng"`
	DistanceKm   *float64 `json:"distance_km"`
	TransportFee int64    `json:"transport_fee"`
	RatePerKm    int64    `json:"rate_per_km"`
	InArea       bool     `json:"in_area"`
	MaxKm        *float64 `json:"max_km"`
}
