package gateway

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ChannelOption: satu kanal bayar dari daftar publik orchestrator (Dupay GET /v1/channels):
// nama, logo, dan biaya admin yang dibebankan ke pasien.
type ChannelOption struct {
	Code       string  `json:"code"`
	Label      string  `json:"label,omitempty"`
	Method     string  `json:"method,omitempty"`
	Group      string  `json:"group,omitempty"`
	Logo       string  `json:"logo,omitempty"`
	MinAmount  int64   `json:"min_amount,omitempty"`
	MaxAmount  int64   `json:"max_amount,omitempty"`
	FeeFlat    int64   `json:"fee_flat,omitempty"`
	FeePercent float64 `json:"fee_percent,omitempty"`
}

// Fee: biaya admin untuk nominal [amount] (flat + persen, dibulatkan ke atas ke rupiah).
func (c ChannelOption) Fee(amount int64) int64 {
	if amount <= 0 {
		return c.FeeFlat
	}
	return c.FeeFlat + int64(math.Ceil(float64(amount)*c.FeePercent/100))
}

// ChannelLister: gateway yang bisa memberi daftar kanal + biaya (saat ini Dupay).
type ChannelLister interface {
	Channels(ctx context.Context) ([]ChannelOption, error)
}

// FindChannel mencari kanal untuk kode yang dikirim ke gateway (mis. "BCAVA", "QRIS", "OVO").
// Sama seperti Dupay: kode dibandingkan tanpa peduli huruf besar/kecil; kode singkat bank
// ("bca" untuk "BCAVA") diterima sebagai cadangan.
func FindChannel(list []ChannelOption, code string) (ChannelOption, bool) {
	code = strings.TrimSpace(code)
	for _, c := range list {
		if strings.EqualFold(strings.TrimSpace(c.Code), code) {
			return c, true
		}
	}
	if short, ok := strings.CutSuffix(strings.ToLower(code), "va"); ok && short != "" {
		for _, c := range list {
			if strings.EqualFold(strings.TrimSpace(c.Code), short) {
				return c, true
			}
		}
	}
	return ChannelOption{}, false
}

// channelCache: daftar kanal jarang berubah; disimpan sebentar agar tiap ketukan metode
// di aplikasi tidak selalu memanggil Dupay.
type channelCache struct {
	mu   sync.Mutex
	at   time.Time
	list []ChannelOption
}

const channelTTL = 60 * time.Second

// Channels: GET /v1/channels (publik, tanpa gateway → gabungan gateway aktif sesuai prioritas charge).
func (d *Dupay) Channels(ctx context.Context) ([]ChannelOption, error) {
	d.channels.mu.Lock()
	defer d.channels.mu.Unlock()
	if d.channels.list != nil && time.Since(d.channels.at) < channelTTL {
		return d.channels.list, nil
	}
	raw, err := d.do(ctx, http.MethodGet, "/v1/channels", nil, "")
	if err != nil {
		return nil, err
	}
	var list []ChannelOption
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	d.channels.list, d.channels.at = list, time.Now()
	return list, nil
}
