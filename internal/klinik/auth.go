package klinik

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

// User: pengguna yang sedang login. Role "admin" atau "user" (terapis), dari tabel roles/model_has_roles.
type User struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Role     string `json:"role"`
	tokenID  int64
}

func (u *User) IsAdmin() bool { return u != nil && u.Role == "admin" }

type userKey struct{}

const userRoleSQL = `coalesce((SELECT r.name FROM model_has_roles m JOIN roles r ON r.id = m.role_id
  WHERE m.model_id = u.id ORDER BY (r.name = 'admin') DESC LIMIT 1), 'user')`

// ---- login -------------------------------------------------------------------

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username   string `json:"username"`
		Password   string `json:"password"`
		DeviceName string `json:"device_name"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Username = strings.TrimSpace(in.Username)
	if in.Username == "" || in.Password == "" {
		failFields(w, map[string]string{"username": "Isi username dan password."})
		return
	}
	key := strings.ToLower(in.Username) + "|" + clientIP(r)
	if wait := s.login.blocked(key); wait > 0 {
		failCode(w, http.StatusTooManyRequests, "account_locked",
			"Terlalu banyak percobaan masuk. Coba lagi dalam "+strconv.Itoa(int(wait.Minutes())+1)+" menit.")
		return
	}

	var u User
	var hash string
	err := s.db.QueryRow(r.Context(), `SELECT u.id, u.name, u.username, u.password, `+userRoleSQL+`
		FROM users u WHERE lower(u.username) = lower($1)`, in.Username).Scan(&u.ID, &u.Name, &u.Username, &hash, &u.Role)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		serverError(w, r, err)
		return
	}
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		s.login.fail(key)
		failCode(w, http.StatusUnauthorized, "auth_invalid", "Username atau password salah.")
		return
	}
	s.login.reset(key)

	device := strings.TrimSpace(in.DeviceName)
	if device == "" {
		device = "aplikasi"
	}
	if len(device) > 100 {
		device = device[:100]
	}
	plain, err := randomToken(40)
	if err != nil {
		serverError(w, r, err)
		return
	}
	now := nowUTC()
	var tokenID int64
	err = s.db.QueryRow(r.Context(), `INSERT INTO personal_access_tokens
		(tokenable_id, name, token, abilities, expires_at, created_at, updated_at)
		VALUES ($1, $2, $3, '["*"]', $4, $5, $5) RETURNING id`,
		u.ID, device, hashToken(plain), now.Add(s.tokenTTL), now).Scan(&tokenID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	ok(w, map[string]any{"token": strconv.FormatInt(tokenID, 10) + "|" + plain, "user": u})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	u := ctxUser(r.Context())
	if _, err := s.db.Exec(r.Context(), `DELETE FROM personal_access_tokens WHERE id = $1`, u.tokenID); err != nil {
		serverError(w, r, err)
		return
	}
	ok(w, map[string]any{"logged_out": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) { ok(w, ctxUser(r.Context())) }

// ---- middleware --------------------------------------------------------------

// auth: header "Authorization: Bearer {id}|{token}" (format token Laravel Sanctum).
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		idPart, plain, found2 := strings.Cut(strings.TrimSpace(raw), "|")
		tokenID, err := strconv.ParseInt(idPart, 10, 64)
		if !found || !found2 || err != nil || plain == "" {
			fail(w, http.StatusUnauthorized, "Sesi berakhir. Silakan masuk lagi.")
			return
		}
		var u User
		var stored string
		var expires *time.Time
		var lastUsed *time.Time
		err = s.db.QueryRow(r.Context(), `SELECT t.token, t.expires_at, t.last_used_at, u.id, u.name, u.username, `+userRoleSQL+`
			FROM personal_access_tokens t JOIN users u ON u.id = t.tokenable_id WHERE t.id = $1`, tokenID).
			Scan(&stored, &expires, &lastUsed, &u.ID, &u.Name, &u.Username, &u.Role)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			serverError(w, r, err)
			return
		}
		now := nowUTC()
		if err != nil || subtle.ConstantTimeCompare([]byte(stored), []byte(hashToken(plain))) != 1 ||
			(expires != nil && now.After(*expires)) {
			fail(w, http.StatusUnauthorized, "Sesi berakhir. Silakan masuk lagi.")
			return
		}
		if lastUsed == nil || now.Sub(*lastUsed) > 5*time.Minute {
			_, _ = s.db.Exec(r.Context(), `UPDATE personal_access_tokens SET last_used_at = $2 WHERE id = $1`, tokenID, now)
		}
		u.tokenID = tokenID
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, &u)))
	})
}

func adminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ctxUser(r.Context()).IsAdmin() {
			fail(w, http.StatusForbidden, "Menu ini khusus admin.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---- token & password --------------------------------------------------------

const tokenAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	max := big.NewInt(int64(len(tokenAlphabet)))
	for i := range b {
		x, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = tokenAlphabet[x.Int64()]
	}
	return string(b), nil
}

func hashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// hashPassword: bcrypt cost 10 (sama dengan Hash::make Laravel), sehingga password lama tetap bisa dipakai.
func hashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), 10)
	return string(b), err
}

// ---- pembatas percobaan login ---------------------------------------------------

// loginGuard: 5 kali gagal per username+IP → dikunci 5 menit (di memori; cukup untuk satu instance).
type loginGuard struct {
	mu   sync.Mutex
	hits map[string]*loginHit
}

type loginHit struct {
	n     int
	until time.Time
}

func newLoginGuard() *loginGuard { return &loginGuard{hits: map[string]*loginHit{}} }

func (g *loginGuard) blocked(key string) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	if h := g.hits[key]; h != nil && time.Now().Before(h.until) {
		return time.Until(h.until)
	}
	return 0
}

func (g *loginGuard) fail(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	h := g.hits[key]
	if h == nil || (!h.until.IsZero() && time.Now().After(h.until)) {
		h = &loginHit{}
		g.hits[key] = h
	}
	h.n++
	if h.n >= 5 {
		h.until = time.Now().Add(5 * time.Minute)
		h.n = 0
	}
	if len(g.hits) > 10000 { // jaga memori
		g.hits = map[string]*loginHit{}
	}
}

func (g *loginGuard) reset(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.hits, key)
}
