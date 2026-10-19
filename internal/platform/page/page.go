// Package page: paging kursor (backend-spec §3: ?cursor=&limit=20, maks 100, terbaru dulu).
package page

import (
	"encoding/base64"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/platform/apperr"
)

// Cursor menunjuk baris terakhir halaman sebelumnya (created_at, id).
type Cursor struct {
	At *time.Time
	ID *uuid.UUID
}

func Limit(l *int) int {
	if l == nil || *l <= 0 {
		return 20
	}
	if *l > 100 {
		return 100
	}
	return *l
}

func Decode(c *string) (Cursor, error) {
	if c == nil || *c == "" {
		return Cursor{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(*c)
	if err != nil {
		return Cursor{}, apperr.Field("cursor", "Kursor tidak valid.")
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return Cursor{}, apperr.Field("cursor", "Kursor tidak valid.")
	}
	t, err1 := time.Parse(time.RFC3339Nano, parts[0])
	id, err2 := uuid.Parse(parts[1])
	if err1 != nil || err2 != nil {
		return Cursor{}, apperr.Field("cursor", "Kursor tidak valid.")
	}
	return Cursor{At: &t, ID: &id}, nil
}

func Encode(at time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id.String()))
}

// Info: hasil untuk field "page" respons daftar. Query mengambil limit+1 baris untuk tahu has_more.
type Info struct {
	NextCursor *string
	HasMore    bool
}

// Trim memotong rows ke limit dan membuat kursor dari baris terakhir.
func Trim[T any](rows []T, limit int, key func(T) (time.Time, uuid.UUID)) ([]T, Info) {
	if len(rows) <= limit {
		return rows, Info{}
	}
	rows = rows[:limit]
	at, id := key(rows[len(rows)-1])
	c := Encode(at, id)
	return rows, Info{NextCursor: &c, HasMore: true}
}
