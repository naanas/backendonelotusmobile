package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	Port                       string
	DatabaseURL                string
	DBSchema                   string
	CORSOrigin                 string
	AdminEmail                 string
	AdminPassword              string
	AdminName                  string
	AdminSessionExpiresMinutes int

	// Aplikasi One Lotus Mobile (/v1)
	MobileMinAppVersion    string
	MobileMaintenance      bool
	MobileMaintenanceUntil *time.Time
	MobileTokenTTLDays     int
	// Masuk pasien: kode OTP hanya ditulis ke log (pengembangan) sampai penyedia WhatsApp dipilih.
	MobileOTPDevLog     bool
	MobilePolicyVersion string
	// Alamat website untuk QR form intake (WB-01)
	MobileIntakeBaseURL string
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	port := env("PORT", "8080")
	corsOrigin := env("CORS_ORIGIN", "http://localhost:3000")
	dbSchema := env("DB_SCHEMA", "website")

	dbURL, err := resolveDatabaseURL()
	if err != nil {
		return nil, err
	}

	return &Config{
		Port:                       port,
		DatabaseURL:                dbURL,
		DBSchema:                   dbSchema,
		CORSOrigin:                 corsOrigin,
		AdminEmail:                 env("ADMIN_EMAIL", "admin@onelotuspt.com"),
		AdminPassword:              env("ADMIN_PASSWORD", ""),
		AdminName:                  env("ADMIN_NAME", "Admin One Lotus"),
		AdminSessionExpiresMinutes: envInt("ADMIN_SESSION_EXPIRES_MINUTES", 480),
		MobileMinAppVersion:        env("MOBILE_MIN_APP_VERSION", "1.0.0"),
		MobileMaintenance:          env("MOBILE_MAINTENANCE", "false") == "true",
		MobileMaintenanceUntil:     envTime("MOBILE_MAINTENANCE_UNTIL"),
		MobileTokenTTLDays:         envInt("MOBILE_TOKEN_TTL_DAYS", 90),
		MobileOTPDevLog:            env("MOBILE_OTP_DEV_LOG", "false") == "true",
		MobilePolicyVersion:        env("MOBILE_POLICY_VERSION", "2026-10"),
		MobileIntakeBaseURL:        env("MOBILE_INTAKE_BASE_URL", "http://localhost:3000"),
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

// envTime membaca waktu RFC3339, mis. 2026-10-08T22:00:00+07:00.
func envTime(key string) *time.Time {
	t, err := time.Parse(time.RFC3339, env(key, ""))
	if err != nil {
		return nil
	}
	return &t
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
