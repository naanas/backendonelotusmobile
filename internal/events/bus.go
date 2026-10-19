// Package events: siaran event ringan di dalam proses untuk SSE GET /v1/events (payment.updated, intake.new,
// session.updated). Satu instance server; klien tetap bisa polling bila koneksi SSE putus.
package events

import (
	"sync"

	"github.com/google/uuid"
)

type Event struct {
	Type     string         `json:"type"`
	BranchID uuid.UUID      `json:"-"`
	// SubjectID: bila diisi hanya untuk subjek ini (mis. pasien pemilik pembayaran).
	SubjectID *uuid.UUID     `json:"-"`
	Data      map[string]any `json:"data"`
}

type Bus struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

func NewBus() *Bus { return &Bus{subs: map[chan Event]struct{}{}} }

func (b *Bus) Subscribe() (chan Event, func()) {
	ch := make(chan Event, 32)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}

// Publish tidak pernah memblokir: pelanggan yang lambat kehilangan event (klien polling ulang).
func (b *Bus) Publish(e Event) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}
