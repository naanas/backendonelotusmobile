package http

import (
	nethttp "net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// ---- isi lampiran (di luar spec; enkripsi di server) ----

// staffRequest: rute di luar strict handler tidak melewati requireAuth; cek token & peran staf di sini.
func staffRequest(w nethttp.ResponseWriter, r *nethttp.Request) bool {
	ctx := r.Context()
	if err, _ := ctx.Value(authErrKey{}).(error); err != nil {
		apperr.Write(w, r, err)
		return false
	}
	p := principal.From(ctx)
	switch {
	case p == nil:
		apperr.Write(w, r, apperr.ErrAuthExpired)
	case p.MustChangePassword:
		apperr.Write(w, r, apperr.ErrPwChange)
	case !p.IsStaff():
		apperr.Write(w, r, apperr.Forbidden(""))
	default:
		return true
	}
	return false
}

func (s *Server) attachmentContent(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !staffRequest(w, r) {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		apperr.Write(w, r, apperr.NotFound("Lampiran tidak ditemukan."))
		return
	}
	mime, data, err := s.svc.Uploads.Content(r.Context(), id)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	// Data medis: jangan disimpan cache/proxy, jangan ditebak jenisnya oleh klien.
	h.Set("Cache-Control", "no-store, private")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", "inline")
	_, _ = w.Write(data)
}
