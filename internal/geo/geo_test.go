package geo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const sample = `{"features":[
 {"geometry":{"coordinates":[112.6326,-7.9666]},"properties":{"name":"Alun-Alun Malang","street":"Jalan Merdeka Selatan","district":"Kiduldalem","city":"Malang","state":"Jawa Timur","postcode":"65119"}},
 {"geometry":{"coordinates":[112.62,-7.95]},"properties":{"street":"Jalan Ijen","housenumber":"25","district":"Oro-oro Dowo","city":"Malang","state":"Jawa Timur"}},
 {"geometry":{"coordinates":[112.62,-7.95]},"properties":{"street":"Jalan Ijen","housenumber":"25","district":"Oro-oro Dowo","city":"Malang","state":"Jawa Timur"}},
 {"geometry":{"coordinates":[]},"properties":{"name":"tanpa titik"}}
]}`

func TestParse(t *testing.T) {
	p, err := parse([]byte(sample), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 2 {
		t.Fatalf("len = %d, mau 2 (duplikat & tanpa titik dibuang): %+v", len(p), p)
	}
	if p[0].Title != "Alun-Alun Malang" || p[0].Lat != -7.9666 || p[0].Lng != 112.6326 {
		t.Fatalf("p0 = %+v", p[0])
	}
	if !strings.Contains(p[0].Subtitle, "Jalan Merdeka Selatan") || !strings.Contains(p[0].Address, "Malang") {
		t.Fatalf("p0 subtitle/alamat = %+v", p[0])
	}
	if p[1].Title != "Jalan Ijen 25" || !strings.HasPrefix(p[1].Address, "Jalan Ijen 25, Oro-oro Dowo, Malang") {
		t.Fatalf("p1 = %+v", p[1])
	}
}

func TestSearchCachesAndBiases(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/" || r.URL.Query().Get("q") != "ijen" || r.URL.Query().Get("lat") == "" {
			t.Errorf("permintaan tak terduga: %s", r.URL)
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("User-Agent kosong")
		}
		_, _ = w.Write([]byte(sample))
	}))
	defer srv.Close()
	s := New()
	s.BaseURL = srv.URL
	lat, lng := -7.96, 112.63
	for i := 0; i < 2; i++ {
		p, err := s.Search(context.Background(), "ijen", &lat, &lng)
		if err != nil || len(p) != 2 {
			t.Fatalf("search: %v %+v", err, p)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("penyedia dipanggil %d kali, mau 1 (cache)", calls.Load())
	}
	if p, _ := s.Search(context.Background(), "ij", nil, nil); len(p) != 0 {
		t.Fatal("ketikan < 3 huruf tidak boleh mencari")
	}
}

func TestReverseKeepsGPSPoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sample))
	}))
	defer srv.Close()
	s := New()
	s.BaseURL = srv.URL
	p, err := s.Reverse(context.Background(), -7.9701, 112.6301)
	if err != nil || p == nil {
		t.Fatalf("reverse: %v", err)
	}
	if p.Lat != -7.9701 || p.Lng != 112.6301 || p.Address == "" {
		t.Fatalf("reverse = %+v", p)
	}
	// Alamat dari GPS: nama tempat diabaikan bila ada jalan.
	if p.Title != "Jalan Merdeka Selatan" || strings.Contains(p.Address, "Alun-Alun") {
		t.Fatalf("reverse harus pakai jalan, bukan nama tempat: %+v", p)
	}
}
