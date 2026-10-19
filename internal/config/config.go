package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	Port                       string
	DatabaseURL                string
	CORSOrigin                 string
	AdminEmail                 string
	AdminPassword              string
	AdminName                  string
	AdminSessionExpiresMinutes int

	// One Lotus API v1 (docs/backend-spec.md). Versi minimum & pemeliharaan dibaca dari tabel app_config.
	// JWTPrivateKey: base64 seed Ed25519; bila kosong diturunkan dari JWTSecret (hanya pengembangan).
	JWTPrivateKey string
	JWTSecret     string
	// OTPDevLog: kode OTP pasien hanya ditulis ke log sampai penyedia WhatsApp dipilih (workshop §18).
	OTPDevLog bool
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	port := env("PORT", "8080")
	corsOrigin := env("CORS_ORIGIN", "http://localhost:3000")

	dbURL, err := resolveDatabaseURL()
	if err != nil {
		return nil, err
	}

	return &Config{
		Port:                       port,
		DatabaseURL:                dbURL,
		CORSOrigin:                 corsOrigin,
		AdminEmail:                 env("ADMIN_EMAIL", "admin@onelotuspt.com"),
		AdminPassword:              env("ADMIN_PASSWORD", ""),
		AdminName:                  env("ADMIN_NAME", "Admin One Lotus"),
		AdminSessionExpiresMinutes: envInt("ADMIN_SESSION_EXPIRES_MINUTES", 480),
		JWTPrivateKey:              env("JWT_PRIVATE_KEY", ""),
		JWTSecret:                  env("JWT_SECRET", ""),
		OTPDevLog:                  env("MOBILE_OTP_DEV_LOG", "false") == "true",
	}, nil
}

func env(key, fallback string) string {
	v := strings.TrimSpace(strings.TrimRight(os.Getenv(key), "\r"))
	if v == "" {
		return fallback
	}
	return v
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(strings.TrimRight(os.Getenv(key), "\r"))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func resolveDatabaseURL() (string, error) {
	password := env("DB_PASSWORD", "")
	if password != "" {
		user := env("DB_USER", "postgres.nycuvpbvozmihdnjstrl")
		host := env("DB_HOST", "aws-0-ap-southeast-2.pooler.supabase.com")
		port := env("DB_PORT", "5432") // session pooler — lebih stabil untuk Go backend
		dbName := env("DB_NAME", "postgres")

		u := &url.URL{
			Scheme: "postgresql",
			User:   url.UserPassword(user, password),
			Host:   fmt.Sprintf("%s:%s", host, port),
			Path:   "/" + dbName,
		}

		q := u.Query()
		q.Set("sslmode", "require")
		u.RawQuery = q.Encode()

		return u.String(), nil
	}

	raw := env("DATABASE_URL", "")
	if raw == "" {
		return "", fmt.Errorf("set DB_PASSWORD atau DATABASE_URL di .env")
	}

	return raw, nil
}
