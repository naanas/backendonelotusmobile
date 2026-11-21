// Server One Lotus API — alur sistem Laravel lama (admin & terapis). Lihat internal/klinik.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onelotuspt/api/internal/config"
	"github.com/onelotuspt/api/internal/klinik"
)

func main() {
	// Laravel menyimpan waktu UTC (app.timezone = UTC); backend mengikuti agar data lama & baru konsisten.
	time.Local = time.UTC
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	pc, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("database config: %v", err)
	}
	pc.MinConns, pc.MaxConns = 1, 10
	pc.MaxConnLifetime = 30 * time.Minute
	pc.HealthCheckPeriod = 30 * time.Second
	if pc.ConnConfig.RuntimeParams == nil {
		pc.ConnConfig.RuntimeParams = map[string]string{}
	}
	pc.ConnConfig.RuntimeParams["timezone"] = "UTC"
	// Supabase transaction pooler (port 6543) tidak mendukung prepared statement.
	if strings.Contains(cfg.DatabaseURL, ":6543") {
		pc.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	}
	ctx := context.Background()
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		log.Fatalf("database ping: %v", err)
	}
	log.Printf("terhubung ke database")

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           klinik.New(pool, cfg.TokenDays).Routes(cfg.CORSOrigin),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		log.Printf("One Lotus API berjalan di :%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}
