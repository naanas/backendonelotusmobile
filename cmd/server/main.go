package main

import (
	"context"
	"crypto/sha256"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/onelotuspt/api/internal/klinik"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onelotuspt/api/internal/app"
	authsvc "github.com/onelotuspt/api/internal/auth"
	billingsvc "github.com/onelotuspt/api/internal/billing"
	bookingsvc "github.com/onelotuspt/api/internal/bookings"
	catalogsvc "github.com/onelotuspt/api/internal/catalog"
	"github.com/onelotuspt/api/internal/config"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/events"
	"github.com/onelotuspt/api/internal/gateway"
	"github.com/onelotuspt/api/internal/geo"
	apihttp "github.com/onelotuspt/api/internal/http"
	"github.com/onelotuspt/api/internal/jobs"
	patientappsvc "github.com/onelotuspt/api/internal/patientapp"
	patientsvc "github.com/onelotuspt/api/internal/patients"
	"github.com/onelotuspt/api/internal/platform/authn"
	"github.com/onelotuspt/api/internal/platform/filecrypt"
	sessionsvc "github.com/onelotuspt/api/internal/sessions"
	"github.com/onelotuspt/api/internal/storage"
	uploadsvc "github.com/onelotuspt/api/internal/uploads"
	"github.com/onelotuspt/api/internal/webform"
)

func main() {
	// Semua waktu dari DB dibaca sebagai UTC (§3); konversi WIB dilakukan eksplisit.
	time.Local = time.UTC
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	ctx := context.Background()

	poolConfig, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("database config: %v", err)
	}

	poolConfig.MinConns = 2
	poolConfig.MaxConns = 10
	poolConfig.MaxConnLifetime = 30 * time.Minute
	poolConfig.HealthCheckPeriod = 30 * time.Second
	if poolConfig.ConnConfig.RuntimeParams == nil {
		poolConfig.ConnConfig.RuntimeParams = map[string]string{}
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = "public,sys,extensions"

	if strings.Contains(cfg.DatabaseURL, ":6543") {
		poolConfig.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		log.Fatalf("database connection: %v", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		log.Fatalf("database warmup: %v", err)
	}
	log.Printf("connected to database")

	// One Lotus API v1: router chi. Hanya endpoint yang dipakai aplikasi mobile, website (formulir booking) & webhook.
	var signer *authn.Signer
	if cfg.JWTPrivateKey != "" {
		if signer, err = authn.NewSigner(cfg.JWTPrivateKey, time.Now); err != nil {
			log.Fatalf("jwt: %v", err)
		}
	} else {
		if cfg.JWTSecret == "" {
			log.Fatal("set JWT_PRIVATE_KEY (base64 seed Ed25519) atau JWT_SECRET")
		}
		log.Println("WARNING: JWT_PRIVATE_KEY kosong — kunci JWT diturunkan dari JWT_SECRET (hanya untuk pengembangan)")
		signer = authn.SignerFromSecret(cfg.JWTSecret, time.Now)
	}
	deps := app.New(pool, signer, time.Now)
	deps.OTPDevLog = cfg.OTPDevLog
	if cfg.OTPDevLog {
		log.Println("WARNING: MOBILE_OTP_DEV_LOG aktif — kode OTP pasien ditulis ke log, jangan dipakai di produksi")
	}
	authService := authsvc.New(deps)
	bus := events.NewBus()
	patientService, sessionService := patientsvc.New(deps), sessionsvc.New(deps)
	sessionService.Bus = bus
	store := storage.New(cfg.SupabaseURL, cfg.SupabaseServiceKey)
	if !store.Enabled() {
		log.Printf("WARNING: SUPABASE_SERVICE_ROLE_KEY kosong — unggah lampiran, struk PDF & ekspor nonaktif")
	}
	fileBox, err := filecrypt.New(cfg.FileEncryptionKey)
	if err != nil {
		log.Fatalf("FILE_ENCRYPTION_KEY: %v", err)
	}
	if !fileBox.Enabled() {
		log.Printf("WARNING: FILE_ENCRYPTION_KEY kosong — unggah lampiran (rontgen, foto, bukti transfer) nonaktif")
	}
	var pgGateway gateway.PaymentGateway
	dupayGw := gateway.NewDupay(cfg.DupayBaseURL, cfg.DupayAPIKey, cfg.DupaySecretKey)
	if dupayGw.Enabled() {
		pgGateway = dupayGw
		log.Printf("Payment Gateway aktif: Dupay (%s)", cfg.DupayBaseURL)
	} else {
		tripay := gateway.NewTripay(cfg.TripayAPIKey, cfg.TripayPrivateKey, cfg.TripayMerchantCode, cfg.TripayProduction)
		if !tripay.Enabled() {
			log.Printf("WARNING: DUPAY_* & TRIPAY_* kosong — QRIS/VA/e-wallet/link bayar nonaktif")
		} else {
			log.Printf("Payment Gateway aktif: Tripay Direct")
		}
		pgGateway = tripay
	}
	billingService := billingsvc.New(deps, pgGateway, store, bus)
	if cfg.TripayCustomerEmail != "" {
		billingService.CustomerEmail = cfg.TripayCustomerEmail
	}
	uploadService := uploadsvc.New(deps, store, fileBox)
	bookingService := bookingsvc.New(deps, sessionService, bus)
	// Kunci tanda tangan candidate_id penautan pasien: diturunkan dari kunci JWT.
	patientAppService := patientappsvc.New(deps, authService, patientService, sessionService, bookingService, signer.Secret())
	klinikService := klinik.New(deps, bookingService, uploadService)
	router := apihttp.NewRouter(deps, apihttp.Services{
		Auth:       authService,
		Sessions:   sessionService,
		Uploads:    uploadService,
		Catalog:    catalogsvc.New(deps),
		Billing:    billingService,
		PatientApp: patientAppService,
		Geo:        geo.New(),
		WebForm: webform.New(deps, patientService, bookingService, sessionService, billingService, uploadService,
			webFormKey(cfg.WebFormSecret, cfg.JWTPrivateKey+cfg.JWTSecret)),
		Klinik: klinikService,
	}, bus, cfg.WAWebhookSecret, map[string]http.Handler{"/api": healthHandler()})

	// Job terjadwal (§15) di dalam proses.
	var senders []jobs.Sender
	switch {
	case cfg.WAProvider == "log":
		senders = append(senders, jobs.LogSender{Ch: db.ChannelWhatsapp})
	case cfg.WAProvider == "fonnte" && cfg.FonnteToken != "":
		allow := map[string]bool{}
		for _, n := range strings.Split(cfg.WAAllowlist, ",") {
			if n = jobs.NormalizePhone(n); n != "" {
				allow[n] = true
			}
		}
		if len(allow) > 0 {
			log.Printf("WA via Fonnte hanya ke %d nomor WA_ALLOWLIST", len(allow))
		} else {
			log.Println("WA via Fonnte ke SEMUA pasien (WA_ALLOWLIST kosong)")
		}
		senders = append(senders, jobs.FonnteSender{Token: cfg.FonnteToken, Q: deps.Q, Allow: allow})
	case cfg.WAProvider == "fonnte":
		log.Println("WARNING: WA_PROVIDER=fonnte tapi FONNTE_TOKEN kosong — WhatsApp tidak dikirim")
	}
	switch cfg.PushProvider {
	case "log":
		senders = append(senders, jobs.LogSender{Ch: db.ChannelPush})
	case "fcm":
		if fcm, err := jobs.NewFCMSender(cfg.FCMCredentialsJSON, cfg.FCMProjectID, deps.Q); err != nil {
			log.Printf("WARNING: PUSH_PROVIDER=fcm tapi kredensial tidak valid — push tidak dikirim: %v", err)
		} else {
			log.Printf("Push via FCM (project %s)", fcm.ProjectID)
			senders = append(senders, fcm)
		}
	}
	jobCtx, stopJobs := context.WithCancel(context.Background())
	defer stopJobs()
	go jobs.Run(jobCtx, []jobs.Task{
		{Name: "outbox.send", Every: 15 * time.Second, Run: func(ctx context.Context) error { return jobs.SendOutbox(ctx, deps, senders) }},
		{Name: "payments.expire", Every: time.Minute, Run: billingService.ExpirePayments},
		{Name: "payments.recheck", Every: 2 * time.Minute, Run: billingService.RecheckPending},
		{Name: "bookings.expire", Every: 5 * time.Minute, Run: bookingService.Expire},
		// Sesi yang sedang ditangani otomatis selesai saat durasi layanannya habis.
		{Name: "sessions.autostop", Every: time.Minute, Run: klinikService.AutoStop},
		// Unggahan rontgen form web yang tidak pernah dikirim (> 24 jam): hapus objek terenkripsi + barisnya.
		{Name: "intake.cleanup", Every: time.Hour, Run: uploadService.CleanupIntake},
		{Name: "reminders.h1", At: "10:00", Run: jobs.Reminders(deps, "reminder_h1", 1)},
		{Name: "followup.h3", At: "10:00", Run: jobs.Reminders(deps, "followup_h3", -3)},
		{Name: "packages.expire", At: "00:30", Run: func(ctx context.Context) error { return deps.Q.ExpirePackages(ctx) }},
		{Name: "notifications.cleanup", At: "03:00", Run: func(ctx context.Context) error {
			days := 90
			_, _ = deps.ConfigValue(ctx, "notification_retention_days", &days)
			return deps.Q.CleanupNotifications(ctx, int32(days))
		}},
	})

	srv := &http.Server{
		Addr:    ":" + cfg.Port,
		Handler: router,
	}

	go func() {
		log.Printf("server listening on :%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("shutting down...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Fatalf("shutdown: %v", err)
	}
}

// healthHandler: GET /api/v1/health (cek hidup untuk hosting).
func healthHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/health" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"service":"onelotus-api","status":"ok"}`))
	})
}

// webFormKey: kunci HMAC token halaman bayar form web. Tanpa WEB_FORM_SECRET diturunkan dari kunci JWT
// (berbeda dari kunci JWT itu sendiri, jadi token form tidak bisa dipakai sebagai token login).
func webFormKey(secret, jwt string) []byte {
	if secret != "" {
		return []byte(secret)
	}
	sum := sha256.Sum256([]byte("onelotus-webform:" + jwt))
	return sum[:]
}
