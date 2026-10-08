package mobile

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

const (
	userKey  = "staff_user"
	tokenKey = "staff_token"

	maxLoginAttempts = 5
	lockDuration     = 15 * time.Minute
	minPasswordLen   = 8
)

var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("onelotus-dummy"), bcrypt.DefaultCost)

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func bearer(c *gin.Context) string {
	h := c.GetHeader("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
}

// requireAuth: token tidak ada/tidak berlaku → 401 (aplikasi menampilkan ST-15, data lokal tetap aman).
func (h *Handler) requireAuth(c *gin.Context) {
	token := bearer(c)
	if token == "" {
		abort(c, http.StatusUnauthorized, "auth_expired", "Sesi kamu berakhir. Masuk lagi.")
		return
	}
	u, err := h.store.userByToken(c.Request.Context(), token)
	if errors.Is(err, errNotFound) {
		abort(c, http.StatusUnauthorized, "auth_expired", "Sesi kamu berakhir. Masuk lagi.")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	c.Set(userKey, u)
	c.Set(tokenKey, token)
	c.Next()
}

func currentUser(c *gin.Context) *StaffUser { return c.MustGet(userKey).(*StaffUser) }

// requireRole: menu yang tidak diizinkan disembunyikan di aplikasi, API tetap menolak (§7).
func requireRole(roles ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := currentUser(c)
		for _, r := range roles {
			if u.Has(r) {
				c.Next()
				return
			}
		}
		forbidden(c)
	}
}

// GET /v1/app/status — dibaca splash (UM-01 → UM-02/UM-03).
func (h *Handler) appStatus(c *gin.Context) {
	data(c, http.StatusOK, gin.H{
		"min_version":       h.cfg.MinAppVersion,
		"maintenance":       h.cfg.Maintenance,
		"maintenance_until": h.cfg.MaintenanceUntil,
	})
}

type loginRequest struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	DeviceName string `json:"device_name"`
}

// POST /v1/auth/login. Kredensial salah → 422 (bukan 401, agar aplikasi tidak menganggap sesi berakhir);
// pesan tidak membedakan username vs password (UM-04).
func (h *Handler) login(c *gin.Context) {
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Username) == "" || req.Password == "" {
		badRequest(c, map[string][]string{"username": {"Isi username dan password."}})
		return
	}
	ctx := c.Request.Context()
	invalid := func() {
		abort(c, http.StatusUnprocessableEntity, "validation", "Username atau password salah.")
	}

	row, err := h.store.loginRow(ctx, strings.TrimSpace(req.Username))
	if errors.Is(err, errNotFound) {
		// Samakan waktu respons dengan jalur password salah.
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(req.Password))
		invalid()
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if row.LockedUntil != nil && row.LockedUntil.After(time.Now()) {
		abort(c, http.StatusTooManyRequests, "rate_limited", "Terlalu banyak percobaan. Coba lagi dalam 15 menit.")
		return
	}
	if err := checkPassword(row.PasswordHash, req.Password); err != nil {
		if err := h.store.recordFailedLogin(ctx, row.UserID, maxLoginAttempts, lockDuration); err != nil {
			serverError(c, err)
			return
		}
		invalid()
		return
	}
	if !row.StaffActive || (row.UserStatus != nil && *row.UserStatus != "aktif") {
		abort(c, http.StatusForbidden, "account_disabled", "Akun kamu dinonaktifkan. Hubungi owner.")
		return
	}
	if err := h.store.resetFailedLogins(ctx, row.UserID); err != nil {
		serverError(c, err)
		return
	}

	token, err := newToken()
	if err != nil {
		serverError(c, err)
		return
	}
	device := req.DeviceName
	if device == "" {
		device = "onelotus-staff"
	}
	if err := h.store.createToken(ctx, row.UserID, token, device, h.cfg.TokenTTL); err != nil {
		serverError(c, err)
		return
	}
	user, err := h.store.staffUser(ctx, row.UserID)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, gin.H{"token": token, "user": user})
}

// Hash Laravel memakai prefiks $2y$; Go bcrypt menerimanya, tapi normalisasi ke $2a$ agar pasti.
func checkPassword(hash, password string) error {
	if strings.HasPrefix(hash, "$2y$") {
		hash = "$2a$" + hash[4:]
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	Password        string `json:"password"`
}

// POST /v1/auth/password — ganti password sementara (UM-05) atau biasa (UM-12).
// Password dipakai bersama sistem Laravel (public.users). Token perangkat lain dicabut.
func (h *Handler) changePassword(c *gin.Context) {
	var req changePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, map[string][]string{"password": {"Isi password baru."}})
		return
	}
	u := currentUser(c)
	ctx := c.Request.Context()
	uid := mustID(u.ID)

	hash, err := h.store.passwordHash(ctx, uid)
	if err != nil {
		serverError(c, err)
		return
	}
	if checkPassword(hash, req.CurrentPassword) != nil {
		badRequest(c, map[string][]string{"current_password": {"Password lama salah."}})
		return
	}
	if utf8.RuneCountInString(req.Password) < minPasswordLen {
		badRequest(c, map[string][]string{"password": {"Minimal 8 karakter."}})
		return
	}
	if req.Password == req.CurrentPassword {
		badRequest(c, map[string][]string{"password": {"Password baru harus berbeda dari yang lama."}})
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		serverError(c, err)
		return
	}
	if err := h.store.setPassword(ctx, uid, string(newHash), c.GetString(tokenKey)); err != nil {
		serverError(c, err)
		return
	}
	noContent(c, http.StatusNoContent)
}

type resetRequest struct {
	Username string  `json:"username"`
	Note     *string `json:"note"`
}

// POST /v1/auth/password-reset-requests — selalu 202, juga untuk username tak terdaftar (UM-06).
func (h *Handler) requestPasswordReset(c *gin.Context) {
	var req resetRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Username) == "" {
		badRequest(c, map[string][]string{"username": {"Isi username kamu."}})
		return
	}
	if err := h.store.createPasswordResetRequest(c.Request.Context(), strings.TrimSpace(req.Username), req.Note); err != nil {
		serverError(c, err)
		return
	}
	noContent(c, http.StatusAccepted)
}

// POST /v1/auth/logout — cabut token perangkat ini saja.
func (h *Handler) logout(c *gin.Context) {
	if err := h.store.deleteToken(c.Request.Context(), c.GetString(tokenKey)); err != nil {
		serverError(c, err)
		return
	}
	noContent(c, http.StatusNoContent)
}
