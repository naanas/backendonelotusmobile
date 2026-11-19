// Package apperr: error API dengan kode tetap (backend-spec §6). Service mengembalikan *Error;
// handler HTTP menuliskannya sebagai {"error":{code,message,fields,details,ref}}.
package apperr

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
)

type Error struct {
	Status  int
	Code    string
	Message string
	Fields  map[string]string
	Details map[string]any
	// Header tambahan, mis. Retry-After untuk rate_limited.
	Header http.Header
	cause  error
}

func (e *Error) Error() string {
	if e.cause != nil {
		return e.Code + ": " + e.Message + ": " + e.cause.Error()
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.cause }

func New(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// WithCause menyimpan error asal; hanya tercatat di log (status >= 500), tidak dikirim ke klien.
func (e *Error) WithCause(err error) *Error {
	c := *e
	c.cause = err
	return &c
}

// WithDetails menambah details (mis. kandidat pasien ganda, versi server saat edit_conflict).
func (e *Error) WithDetails(kv map[string]any) *Error {
	c := *e
	c.Details = map[string]any{}
	for k, v := range e.Details {
		c.Details[k] = v
	}
	for k, v := range kv {
		c.Details[k] = v
	}
	return &c
}

// Validation: 422 dengan pesan per field. Pesan utama diambil dari field pertama bila kosong.
func Validation(fields map[string]string) *Error {
	msg := "Periksa lagi isianmu."
	if len(fields) == 1 {
		for _, v := range fields {
			msg = v
		}
	}
	return &Error{Status: http.StatusUnprocessableEntity, Code: "validation", Message: msg, Fields: fields}
}

func Field(field, message string) *Error { return Validation(map[string]string{field: message}) }

func Forbidden(message string) *Error {
	if message == "" {
		message = "Kamu tidak punya akses untuk aksi ini."
	}
	return New(http.StatusForbidden, "forbidden", message)
}

func NotFound(message string) *Error {
	if message == "" {
		message = "Data tidak ditemukan."
	}
	return New(http.StatusNotFound, "not_found", message)
}

func Conflict(code, message string) *Error { return New(http.StatusConflict, code, message) }

var (
	ErrAuthExpired = New(http.StatusUnauthorized, "auth_expired", "Sesi berakhir. Masuk lagi.")
	ErrAuthInvalid = New(http.StatusUnauthorized, "auth_invalid", "Username atau password salah.")
	ErrInactive    = New(http.StatusForbidden, "account_inactive", "Akun kamu dinonaktifkan. Hubungi owner.")
	ErrPwChange    = New(http.StatusForbidden, "password_change_required", "Ganti password sementara dulu.")
	ErrMaintenance = New(http.StatusServiceUnavailable, "maintenance", "Aplikasi sedang dalam pemeliharaan.")
	ErrOutdated    = New(http.StatusUpgradeRequired, "app_outdated", "Perbarui aplikasi untuk melanjutkan.")
	ErrNotImpl     = New(http.StatusNotImplemented, "not_implemented", "Fitur ini belum tersedia.")
	ErrBadRequest  = New(http.StatusBadRequest, "validation", "Format permintaan tidak dikenali.")
)

// Locked: 423 account_locked dengan details.retry_after_sec.
func Locked(retryAfterSec int) *Error {
	e := New(http.StatusLocked, "account_locked", "Terlalu banyak percobaan. Coba lagi sebentar lagi.")
	e.Details = map[string]any{"retry_after_sec": retryAfterSec}
	return e
}

func RateLimited(retryAfterSec int, message string) *Error {
	if message == "" {
		message = "Terlalu banyak permintaan. Coba lagi sebentar lagi."
	}
	e := New(http.StatusTooManyRequests, "rate_limited", message)
	e.Header = http.Header{"Retry-After": {strconv.Itoa(retryAfterSec)}}
	e.Details = map[string]any{"retry_after_sec": retryAfterSec}
	return e
}

// Internal membungkus error tak terduga → 500 server_error; detail hanya di log.
func Internal(err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: "server_error",
		Message: "Terjadi kesalahan di server. Coba lagi.", cause: err}
}

// Ref membuat kode referensi log OL-XXXX.
func Ref() string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("OL-%04X", int(b[0])<<8|int(b[1]))
}

type body struct {
	Error payload `json:"error"`
}

type payload struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
	Details map[string]any    `json:"details,omitempty"`
	Ref     string            `json:"ref"`
}

// From mengubah error apa pun menjadi *Error (selain *Error → server_error).
func From(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return Internal(err)
}

// Write menulis error sebagai JSON dan mencatatnya ke log dengan ref yang sama.
func Write(w http.ResponseWriter, r *http.Request, err error) {
	e := From(err)
	ref := Ref()
	attrs := []any{"ref", ref, "code", e.Code, "status", e.Status, "method", r.Method, "path", r.URL.Path}
	if e.Status >= 500 {
		slog.Error("request gagal", append(attrs, "err", err.Error())...)
	} else {
		slog.Info("request ditolak", attrs...)
	}
	for k, v := range e.Header {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Ref", ref)
	w.WriteHeader(e.Status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(body{Error: payload{Code: e.Code, Message: e.Message, Fields: e.Fields, Details: e.Details, Ref: ref}})
}
