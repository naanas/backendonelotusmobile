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
	Port        string
	DatabaseURL string
	// CORSOrigin: asal yang boleh memanggil API dari browser (aplikasi mobile & Next.js server tidak butuh CORS).
	CORSOrigin string
	// TokenDays: masa berlaku token login aplikasi (hari).
	TokenDays int
}

func Load() (*Config, error) {
	_ = godotenv.Load()
	dbURL, err := resolveDatabaseURL()
	if err != nil {
		return nil, err
	}
	return &Config{
		Port:        env("PORT", "8080"),
		DatabaseURL: dbURL,
		CORSOrigin:  env("CORS_ORIGIN", ""),
		TokenDays:   envInt("TOKEN_DAYS", 90),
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
