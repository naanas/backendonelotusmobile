package mobile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// Format error seragam aplikasi (spec §12.7):
// { "code": "validation", "message": "…", "errors": { "field": ["…"] }, "ref": "OL-7F3A" }
type apiError struct {
	Code    string              `json:"code"`
	Message string              `json:"message"`
	Errors  map[string][]string `json:"errors,omitempty"`
	Ref     string              `json:"ref"`
	Server  any                 `json:"server,omitempty"`
	// 409 duplicate_patient: pasien yang mirip, untuk sheet pasien ganda.
	Candidates any `json:"candidates,omitempty"`
}

const refKey = "request_ref"

// RequestRef memberi tiap request kode referensi pendek (header X-Request-Ref) untuk dilaporkan pengguna.
func RequestRef() gin.HandlerFunc {
	return func(c *gin.Context) {
		b := make([]byte, 2)
		_, _ = rand.Read(b)
		ref := "OL-" + strings.ToUpper(hex.EncodeToString(b))
		c.Set(refKey, ref)
		c.Header("X-Request-Ref", ref)
		c.Next()
	}
}

func ref(c *gin.Context) string { return c.GetString(refKey) }

func abort(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, apiError{Code: code, Message: message, Ref: ref(c)})
}

func badRequest(c *gin.Context, errs map[string][]string) {
	c.AbortWithStatusJSON(http.StatusUnprocessableEntity, apiError{
		Code: "validation", Message: "Periksa lagi isian yang ditandai.", Errors: errs, Ref: ref(c),
	})
}

func forbidden(c *gin.Context) {
	abort(c, http.StatusForbidden, "forbidden", "Kamu tidak punya akses ke data ini.")
}

func notFound(c *gin.Context) {
	abort(c, http.StatusNotFound, "not_found", "Data tidak ditemukan.")
}

func serverError(c *gin.Context, err error) {
	log.Printf("[%s] %s %s: %v", ref(c), c.Request.Method, c.FullPath(), err)
	abort(c, http.StatusInternalServerError, "server_error", "Terjadi kendala di server.")
}

// errUser = aturan bisnis dilanggar; dikirim sebagai 422 validation dengan pesan di field terkait
// (aplikasi menampilkannya inline / toast, outbox tidak mencoba ulang).
type errUser struct {
	Field   string
	Message string
}

func (e *errUser) Error() string { return e.Message }

// storeError memetakan error dari Store ke respons (422 / 403 / 404 / 500).
func storeError(c *gin.Context, err error) {
	var ue *errUser
	var te *errTransition
	switch {
	case errors.As(err, &ue):
		badRequest(c, map[string][]string{ue.Field: {ue.Message}})
	case errors.As(err, &te):
		badRequest(c, map[string][]string{"status": {te.Error()}})
	case errors.Is(err, errForbidden):
		forbidden(c)
	case errors.Is(err, errNotFound):
		notFound(c)
	default:
		serverError(c, err)
	}
}

// data membungkus respons resource seperti Laravel API Resource.
func data(c *gin.Context, status int, v any) {
	c.JSON(status, gin.H{"data": v})
}

func noContent(c *gin.Context, status int) {
	c.Status(status)
}
