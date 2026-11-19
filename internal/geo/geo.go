// Package geo: pencarian & reverse-geocoding alamat untuk form alamat home visit (PS-19).
// Penyedia: Photon (komoot, data OpenStreetMap) — tanpa API key. Aplikasi memanggil lewat backend
// (/v1/geo/*), jadi penyedia bisa diganti (mis. Google Places) tanpa mengubah aplikasi.
// Hasil disimpan sebentar di memori agar ketikan yang sama tidak memanggil penyedia berulang.
package geo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Place: satu saran alamat.
type Place struct {
	Title    string  `json:"title"`    // nama tempat / jalan
	Subtitle string  `json:"subtitle"` // kelurahan, kota, provinsi
	Address  string  `json:"address"`  // alamat lengkap untuk diisi ke form
	Lat      float64 `json:"lat"`
	Lng      float64 `json:"lng"`
}

type Service struct {
	BaseURL string // kosong = https://photon.komoot.io
	Client  *http.Client

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	at     time.Time
	places []Place
}

const cacheTTL = 10 * time.Minute

func New() *Service {
	return &Service{Client: &http.Client{Timeout: 8 * time.Second}, cache: map[string]cached{}}
}

func (s *Service) base() string {
	if s.BaseURL != "" {
		return s.BaseURL
	}
	return "https://photon.komoot.io"
}

// Search: saran alamat untuk teks [q], diutamakan yang dekat [lat],[lng] (mis. lokasi cabang/pasien).
func (s *Service) Search(ctx context.Context, q string, lat, lng *float64) ([]Place, error) {
	q = strings.TrimSpace(q)
	if len([]rune(q)) < 3 {
		return []Place{}, nil
	}
	v := url.Values{"q": {q}, "limit": {"8"}, "bbox": {"94.5,-11.5,141.5,6.5"}} // Indonesia
	if lat != nil && lng != nil {
		v.Set("lat", strconv.FormatFloat(*lat, 'f', 4, 64))
		v.Set("lon", strconv.FormatFloat(*lng, 'f', 4, 64))
	}
	return s.get(ctx, "/api/?"+v.Encode(), false)
}

// Reverse: alamat terdekat dari titik GPS.
func (s *Service) Reverse(ctx context.Context, lat, lng float64) (*Place, error) {
	v := url.Values{"lat": {strconv.FormatFloat(lat, 'f', 6, 64)}, "lon": {strconv.FormatFloat(lng, 'f', 6, 64)}, "limit": {"1"}}
	list, err := s.get(ctx, "/reverse?"+v.Encode(), true)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	p := list[0]
	p.Lat, p.Lng = lat, lng // titik GPS asli lebih tepat dari titik bangunan terdekat
	return &p, nil
}

// get: [streetOnly] = abaikan nama tempat (reverse GPS sering mengenai nama usaha tetangga; alamat rumah cukup jalan + wilayah).
func (s *Service) get(ctx context.Context, path string, streetOnly bool) ([]Place, error) {
	s.mu.Lock()
	if c, ok := s.cache[path]; ok && time.Since(c.at) < cacheTTL {
		s.mu.Unlock()
		return c.places, nil
	}
	s.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base()+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OneLotusClinicApp/1.0")
	req.Header.Set("Accept", "application/json")
	res, err := s.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("geo %d: %.200s", res.StatusCode, raw)
	}
	places, err := parse(raw, streetOnly)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if len(s.cache) > 2000 { // batas memori sederhana
		s.cache = map[string]cached{}
	}
	s.cache[path] = cached{at: time.Now(), places: places}
	s.mu.Unlock()
	return places, nil
}

// parse: GeoJSON Photon → Place (tanpa duplikat alamat).
func parse(raw []byte, streetOnly bool) ([]Place, error) {
	var fc struct {
		Features []struct {
			Geometry struct {
				Coordinates []float64 `json:"coordinates"` // [lng, lat]
			} `json:"geometry"`
			Properties map[string]any `json:"properties"`
		} `json:"features"`
	}
	if err := json.Unmarshal(raw, &fc); err != nil {
		return nil, err
	}
	out := []Place{}
	seen := map[string]bool{}
	for _, f := range fc.Features {
		if len(f.Geometry.Coordinates) < 2 {
			continue
		}
		p := f.Properties
		str := func(k string) string { v, _ := p[k].(string); return strings.TrimSpace(v) }
		street := strings.TrimSpace(strings.Join(nonEmpty(str("street"), str("housenumber")), " "))
		name := str("name")
		if streetOnly && street != "" {
			name = ""
		}
		title := name
		if title == "" {
			title = street
		}
		// Urutan alamat Indonesia: kelurahan, kecamatan, kota, provinsi (Photon: district/locality, county, city, state).
		area := nonEmpty(str("district"), str("locality"), str("county"), str("city"), str("state"))
		if title == "" && len(area) > 0 {
			title, area = area[0], area[1:]
		}
		if title == "" {
			continue
		}
		parts := nonEmpty(name, street)
		parts = append(parts, nonEmpty(str("district"), str("locality"), str("county"), str("city"), str("state"), str("postcode"))...)
		full := strings.Join(dedupe(parts), ", ")
		if seen[full] {
			continue
		}
		seen[full] = true
		sub := dedupe(append(nonEmpty(func() string {
			if name != "" && street != "" && street != name {
				return street
			}
			return ""
		}()), area...))
		out = append(out, Place{Title: title, Subtitle: strings.Join(dedupe(sub), ", "), Address: full,
			Lat: f.Geometry.Coordinates[1], Lng: f.Geometry.Coordinates[0]})
	}
	return out, nil
}

func nonEmpty(xs ...string) []string {
	out := []string{}
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			out = append(out, strings.TrimSpace(x))
		}
	}
	return out
}

func dedupe(xs []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, x := range xs {
		k := strings.ToLower(x)
		if !seen[k] {
			seen[k] = true
			out = append(out, x)
		}
	}
	return out
}
