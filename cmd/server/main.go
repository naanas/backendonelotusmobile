package main

import (
	"context"
	"crypto/sha256"
	"github.com/onelotuspt/api/internal/klinik"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onelotuspt/api/internal/app"
	approvalsvc "github.com/onelotuspt/api/internal/approvals"
	authsvc "github.com/onelotuspt/api/internal/auth"
	billingsvc "github.com/onelotuspt/api/internal/billing"
	bookingsvc "github.com/onelotuspt/api/internal/bookings"
	cashsvc "github.com/onelotuspt/api/internal/cash"
	catalogsvc "github.com/onelotuspt/api/internal/catalog"
	commissionsvc "github.com/onelotuspt/api/internal/commissions"
	"github.com/onelotuspt/api/internal/config"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/events"
	exercisesvc "github.com/onelotuspt/api/internal/exercises"
	"github.com/onelotuspt/api/internal/gateway"
	"github.com/onelotuspt/api/internal/geo"
	"github.com/onelotuspt/api/internal/handler"
	apihttp "github.com/onelotuspt/api/internal/http"
	"github.com/onelotuspt/api/internal/jobs"
	"github.com/onelotuspt/api/internal/middleware"
	"github.com/onelotuspt/api/internal/notify"
	patientappsvc "github.com/onelotuspt/api/internal/patientapp"
	patientsvc "github.com/onelotuspt/api/internal/patients"
	"github.com/onelotuspt/api/internal/platform/authn"
	"github.com/onelotuspt/api/internal/platform/filecrypt"
	recordsvc "github.com/onelotuspt/api/internal/records"
	reportsvc "github.com/onelotuspt/api/internal/reports"
	"github.com/onelotuspt/api/internal/repository"
	sessionsvc "github.com/onelotuspt/api/internal/sessions"
	settingssvc "github.com/onelotuspt/api/internal/settings"
	staffsvc "github.com/onelotuspt/api/internal/staff"
	"github.com/onelotuspt/api/internal/storage"
	uploadsvc "github.com/onelotuspt/api/internal/uploads"
	"github.com/onelotuspt/api/internal/webauth"
	"github.com/onelotuspt/api/internal/webform"
)

func main() {
	// Semua waktu dari DB dibaca sebagai UTC (§3); konversi WIB dilakukan eksplisit.
	time.Local = time.UTC
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	webauth.SetSessionDuration(time.Duration(cfg.AdminSessionExpiresMinutes) * time.Minute)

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

	repo := repository.New(pool)

	if err := repo.Warmup(ctx); err != nil {
		log.Fatalf("database warmup: %v", err)
	}
	log.Printf("connected to database")

	if err := bootstrapAdmin(ctx, repo, cfg); err != nil {
		log.Printf("admin bootstrap warning: %v", err)
	}

	h := handler.New(repo)

	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	r.Use(cors.New(cors.Config{
		AllowOrigins:     []string{cfg.CORSOrigin, "http://localhost:3000"},
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "Authorization", "X-App-Version"},
		ExposeHeaders:    []string{"Content-Length", "X-Request-Ref"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))

	public := r.Group("/api/v1")
	public.Use(middleware.CachePublic(60))
	{
		public.GET("/health", h.Health)
		public.GET("/home", h.GetHome)
		public.GET("/settings", h.GetSettings)
		public.GET("/services", h.GetServices)
		public.GET("/services/:slug", h.GetServiceBySlug)
		public.GET("/pricelist", h.GetPricelist)
		public.GET("/testimonials", h.GetTestimonials)
		public.GET("/posts", h.GetPosts)
		public.GET("/posts/:slug", h.GetPostBySlug)
		public.GET("/faqs", h.GetFAQs)
		public.POST("/inquiries", h.CreateInquiry)
	}

	admin := r.Group("/api/v1/admin")
	{
		admin.POST("/login", h.AdminLogin)

		protected := admin.Group("")
		protected.Use(middleware.AdminAuth())
		{
			protected.GET("/me", h.AdminMe)
			protected.GET("/dashboard", h.AdminDashboard)
			protected.GET("/inquiries", h.AdminGetInquiries)
			protected.PATCH("/inquiries/:id", h.AdminUpdateInquiry)
			protected.GET("/services", h.AdminGetServices)
			protected.POST("/services", h.AdminCreateService)
			protected.PUT("/services/:id", h.AdminUpdateService)
			protected.DELETE("/services/:id", h.AdminDeleteService)
			protected.GET("/packages", h.AdminGetPackages)
			protected.POST("/packages", h.AdminCreatePackage)
			protected.PUT("/packages/:id", h.AdminUpdatePackage)
			protected.DELETE("/packages/:id", h.AdminDeletePackage)
			protected.GET("/testimonials", h.AdminGetTestimonials)
			protected.POST("/testimonials", h.AdminCreateTestimonial)
			protected.PUT("/testimonials/:id", h.AdminUpdateTestimonial)
			protected.DELETE("/testimonials/:id", h.AdminDeleteTestimonial)
			protected.GET("/posts", h.AdminGetPosts)
			protected.POST("/posts", h.AdminCreatePost)
			protected.PUT("/posts/:id", h.AdminUpdatePost)
			protected.DELETE("/posts/:id", h.AdminDeletePost)
			protected.GET("/faqs", h.AdminGetFAQs)
			protected.POST("/faqs", h.AdminCreateFAQ)
			protected.PUT("/faqs/:id", h.AdminUpdateFAQ)
			protected.DELETE("/faqs/:id", h.AdminDeleteFAQ)
			protected.PUT("/settings", h.AdminUpdateSettings)
		}
	}

	// One Lotus API v1 (docs/backend-spec.md, docs/openapi.yaml): router chi; website company profile
	// (gin, /api/v1/*) dipasang di bawah /api apa adanya.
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
	staffService := staffsvc.New(deps, authService.Forget)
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
	commissionService := commissionsvc.New(deps)
	sessionService.OnCompleted = commissionService.EstimateForSession
	approvalService := approvalsvc.New(deps, staffService)
	approvalService.Handle(db.ApprovalTypeManualDiscount, billingService.DecideDiscount)
	approvalService.Handle(db.ApprovalTypeRefund, billingService.DecideRefund)
	reportService := reportsvc.New(deps, store, pgGateway)
	settingsService := settingssvc.New(deps)
	uploadService := uploadsvc.New(deps, store, fileBox)
	bookingService := bookingsvc.New(deps, sessionService, bus)
	cashService := cashsvc.New(deps)
	exerciseService := exercisesvc.New(deps)
	approvalService.Handle(db.ApprovalTypeExerciseProposal, exerciseService.DecideProposal)
	// Kunci tanda tangan candidate_id penautan pasien: diturunkan dari kunci JWT.
	patientAppService := patientappsvc.New(deps, authService, patientService, sessionService, bookingService, signer.Secret())
	router := apihttp.NewRouter(deps, apihttp.Services{
		Auth:        authService,
		Staff:       staffService,
		Approvals:   approvalService,
		Notify:      &notify.Service{Q: deps.Q},
		Patients:    patientService,
		Sessions:    sessionService,
		Records:     recordsvc.New(deps),
		Uploads:     uploadService,
		Catalog:     catalogsvc.New(deps),
		Billing:     billingService,
		Cash:        cashService,
		Commissions: commissionService,
		Bookings:    bookingService,
		Reports:     reportService,
		Settings:    settingsService,
		Exercises:   exerciseService,
		PatientApp:  patientAppService,
		Geo:         geo.New(),
		WebForm: webform.New(deps, patientService, bookingService, sessionService, billingService, uploadService,
			webFormKey(cfg.WebFormSecret, cfg.JWTPrivateKey+cfg.JWTSecret)),
		Klinik: klinik.New(deps, bookingService, uploadService),
	}, bus, cfg.WAWebhookSecret, map[string]http.Handler{"/api": r})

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
		// Unggahan rontgen form web yang tidak pernah dikirim (> 24 jam): hapus objek terenkripsi + barisnya.
		{Name: "intake.cleanup", Every: time.Hour, Run: uploadService.CleanupIntake},
		{Name: "announcements.send", Every: time.Minute, Run: settingsService.SendDueAnnouncements},
		{Name: "reminders.h1", At: "10:00", Run: jobs.Reminders(deps, "reminder_h1", 1)},
		{Name: "followup.h3", At: "10:00", Run: jobs.Reminders(deps, "followup_h3", -3)},
		{Name: "cash.handover_overdue", At: "08:00", Run: cashService.RemindOverdue},
		{Name: "packages.expire", At: "00:30", Run: func(ctx context.Context) error { return deps.Q.ExpirePackages(ctx) }},
		{Name: "points.expire", At: "00:30", Run: func(ctx context.Context) error { return deps.Q.ExpirePoints(ctx) }},
		{Name: "notifications.cleanup", At: "03:00", Run: func(ctx context.Context) error {
			days := 90
			_, _ = deps.ConfigValue(ctx, "notification_retention_days", &days)
			return deps.Q.CleanupNotifications(ctx, int32(days))
		}},
		{Name: "settlement.import", At: "07:00", Run: reportService.ImportSettlements},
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

func bootstrapAdmin(ctx context.Context, repo *repository.Repository, cfg *config.Config) error {
	count, err := repo.CountAdmins(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	if cfg.AdminEmail == "" || cfg.AdminPassword == "" {
		log.Println("no admin user found — set ADMIN_EMAIL and ADMIN_PASSWORD in .env to create one")
		return nil
	}
	hash, err := webauth.HashPassword(cfg.AdminPassword)
	if err != nil {
		return err
	}
	if err := repo.CreateAdmin(ctx, cfg.AdminEmail, cfg.AdminName, hash); err != nil {
		return err
	}
	log.Printf("created default admin: %s", cfg.AdminEmail)
	return nil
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
