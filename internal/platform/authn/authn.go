// Package authn: token akses JWT EdDSA, refresh token opaque, dan hash password (backend-spec §4).
package authn

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alexedwards/argon2id"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

const (
	AccessTTL  = 15 * time.Minute
	RefreshTTL = 30 * 24 * time.Hour

	SubjectStaff   = "staff"
	SubjectPatient = "patient"
)

var ErrTokenExpired = errors.New("token kedaluwarsa")

// Claims JWT: sub, typ (staff/patient), sid (id auth_sessions). Peran tidak disimpan di token.
type Claims struct {
	Type      string `json:"typ"`
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}

type Signer struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
	now  func() time.Time
}

// NewSigner membaca kunci Ed25519: base64 dari seed 32 byte atau kunci privat 64 byte.
func NewSigner(key string, now func() time.Time) (*Signer, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(key))
	if err != nil {
		return nil, fmt.Errorf("JWT_PRIVATE_KEY bukan base64: %w", err)
	}
	var priv ed25519.PrivateKey
	switch len(raw) {
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(raw)
	case ed25519.PrivateKeySize:
		priv = ed25519.PrivateKey(raw)
	default:
		return nil, fmt.Errorf("JWT_PRIVATE_KEY harus 32 atau 64 byte, dapat %d", len(raw))
	}
	return &Signer{priv: priv, pub: priv.Public().(ed25519.PublicKey), now: now}, nil
}

// SignerFromSecret: kunci turunan dari rahasia teks (hanya untuk pengembangan bila JWT_PRIVATE_KEY kosong).
func SignerFromSecret(secret string, now func() time.Time) *Signer {
	seed := sha256.Sum256([]byte("onelotus-jwt:" + secret))
	priv := ed25519.NewKeyFromSeed(seed[:])
	return &Signer{priv: priv, pub: priv.Public().(ed25519.PublicKey), now: now}
}

func (s *Signer) Access(subjectType string, subjectID, sessionID uuid.UUID) (string, time.Time, error) {
	now := s.now()
	exp := now.Add(AccessTTL)
	tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, Claims{
		Type:      subjectType,
		SessionID: sessionID.String(),
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   subjectID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
			Issuer:    "onelotus-api",
		},
	})
	signed, err := tok.SignedString(s.priv)
	return signed, exp, err
}

// Parse memverifikasi token akses. ErrTokenExpired bila hanya kedaluwarsa (klien perlu refresh).
func (s *Signer) Parse(token string) (*Claims, error) {
	var c Claims
	_, err := jwt.ParseWithClaims(token, &c, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodEdDSA {
			return nil, fmt.Errorf("algoritma tidak didukung")
		}
		return s.pub, nil
	}, jwt.WithTimeFunc(s.now), jwt.WithIssuer("onelotus-api"))
	if errors.Is(err, jwt.ErrTokenExpired) {
		return nil, ErrTokenExpired
	}
	if err != nil {
		return nil, err
	}
	if c.Type != SubjectStaff && c.Type != SubjectPatient {
		return nil, fmt.Errorf("typ tidak dikenal")
	}
	return &c, nil
}

// NewRefreshToken: 32 byte acak; hanya hash SHA-256 yang disimpan di auth_sessions.
func NewRefreshToken() (token, hash string, err error) {
	var b [32]byte
	if _, err = rand.Read(b[:]); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b[:])
	return token, HashToken(token), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

var argonParams = &argon2id.Params{Memory: 64 * 1024, Iterations: 1, Parallelism: 2, SaltLength: 16, KeyLength: 32}

func HashPassword(pw string) (string, error) { return argon2id.CreateHash(pw, argonParams) }

// CheckPassword mendukung argon2id (baru) dan bcrypt Laravel ($2y$/$2a$/$2b$).
// needsRehash=true bila hash lama (bcrypt) sehingga perlu disimpan ulang sebagai argon2id.
func CheckPassword(hash, pw string) (ok, needsRehash bool) {
	switch {
	case strings.HasPrefix(hash, "$argon2id$"):
		match, err := argon2id.ComparePasswordAndHash(pw, hash)
		return err == nil && match, false
	case strings.HasPrefix(hash, "$2y$"), strings.HasPrefix(hash, "$2a$"), strings.HasPrefix(hash, "$2b$"):
		h := hash
		if strings.HasPrefix(h, "$2y$") {
			h = "$2a$" + h[4:]
		}
		return bcrypt.CompareHashAndPassword([]byte(h), []byte(pw)) == nil, true
	}
	return false, false
}

// dummyHash dipakai saat username tidak ada agar waktu respons sama dengan password salah.
var dummyHash, _ = HashPassword("onelotus-dummy-password")

func BurnTime(pw string) { _, _ = argon2id.ComparePasswordAndHash(pw, dummyHash) }

// TempPassword: password sementara 10 karakter tanpa huruf yang mudah tertukar.
func TempPassword() (string, error) {
	const alphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	out := make([]byte, len(b))
	for i, v := range b {
		out[i] = alphabet[int(v)%len(alphabet)]
	}
	return string(out), nil
}

// Secret: kunci turunan (HMAC) untuk tanda tangan internal lain, diturunkan dari seed Ed25519.
func (s *Signer) Secret() []byte {
	sum := sha256.Sum256(append([]byte("onelotus-hmac:"), s.priv.Seed()...))
	return sum[:]
}
