package http

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// idempotent (§9.2): kunci sama + isi sama → respons pertama diulang; isi beda → 409 idempotency_mismatch.
// Tanpa kunci → fn langsung. Respons disimpan 24 jam di idempotency_keys.
func idempotent[T any](ctx context.Context, s *Server, key *string, op string, req any, fn func() (T, error)) (T, error) {
	var zero T
	if key == nil || strings.TrimSpace(*key) == "" {
		return fn()
	}
	k := strings.TrimSpace(*key)
	if len(k) > 100 {
		return zero, apperr.Field("Idempotency-Key", "Idempotency-Key terlalu panjang.")
	}
	p := principal.From(ctx)
	raw, err := json.Marshal(req)
	if err != nil {
		return zero, err
	}
	sum := sha256.Sum256(append([]byte(op+"\n"), raw...))
	hash := hex.EncodeToString(sum[:])
	method, path, _ := strings.Cut(op, " ")
	q := s.d.Q
	_, err = q.ReserveIdempotencyKey(ctx, db.ReserveIdempotencyKeyParams{Key: k, SubjectID: p.ID, Method: method, Path: path, RequestHash: hash})
	if app.IsNoRows(err) {
		prev, err := q.GetIdempotencyKey(ctx, db.GetIdempotencyKeyParams{SubjectID: p.ID, Key: k})
		if err != nil {
			return zero, err
		}
		if prev.RequestHash != hash {
			return zero, apperr.Conflict("idempotency_mismatch", "Kunci permintaan sudah dipakai untuk isi yang berbeda.")
		}
		if prev.ResponseBody == nil {
			return zero, apperr.Conflict("conflict", "Permintaan yang sama masih diproses. Coba lagi sebentar.")
		}
		var out T
		if err := json.Unmarshal(prev.ResponseBody, &out); err != nil {
			return zero, err
		}
		return out, nil
	}
	if err != nil {
		return zero, err
	}
	out, err := fn()
	if err != nil {
		// Gagal tidak disimpan: klien boleh mengulang dengan kunci yang sama.
		_ = q.DeleteIdempotencyKey(context.WithoutCancel(ctx), db.DeleteIdempotencyKeyParams{SubjectID: p.ID, Key: k})
		return zero, err
	}
	body, err := json.Marshal(out)
	if err != nil {
		return zero, err
	}
	code := int32(200)
	if err := q.SaveIdempotencyResponse(context.WithoutCancel(ctx), db.SaveIdempotencyResponseParams{SubjectID: p.ID, Key: k,
		StatusCode: &code, ResponseBody: body}); err != nil {
		return zero, err
	}
	return out, nil
}

// ifMatch: header If-Match berisi version (boleh berkutip seperti ETag).
func ifMatch(h *string) (*int, error) {
	if h == nil || strings.TrimSpace(*h) == "" {
		return nil, nil
	}
	v, err := strconv.Atoi(strings.Trim(strings.TrimPrefix(strings.TrimSpace(*h), "W/"), `"`))
	if err != nil {
		return nil, apperr.Field("If-Match", "If-Match harus berisi version.")
	}
	return &v, nil
}
