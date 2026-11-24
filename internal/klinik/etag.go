package klinik

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
)

// etagWriter menampung respons GET untuk dihitung ETag-nya.
type etagWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (e *etagWriter) WriteHeader(code int)        { e.status = code }
func (e *etagWriter) Write(b []byte) (int, error) { return e.buf.Write(b) }

// withETag: GET JSON yang sukses diberi ETag (hash isi + peran, karena admin melihat nomor HP). Aplikasi mengirim
// If-None-Match; bila data tidak berubah server menjawab 304 tanpa isi, aplikasi memakai cache-nya.
func withETag(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || strings.HasSuffix(r.URL.Path, "/export") {
			next.ServeHTTP(w, r)
			return
		}
		ew := &etagWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(ew, r)
		h := w.Header()
		if ew.status != http.StatusOK || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
			w.WriteHeader(ew.status)
			_, _ = w.Write(ew.buf.Bytes())
			return
		}
		role := "t"
		if isAdmin(r.Context()) {
			role = "a"
		}
		sum := sha256.Sum256(append([]byte(role), ew.buf.Bytes()...))
		tag := `W/"` + base64.RawURLEncoding.EncodeToString(sum[:12]) + `"`
		h.Set("ETag", tag)
		h.Set("Cache-Control", "private, no-cache")
		if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, tag) {
			h.Del("Content-Type")
			h.Del("Content-Length")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(ew.buf.Bytes())
	})
}
