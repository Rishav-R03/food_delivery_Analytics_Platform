package main

import (
	"context"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"analyticsservice/internal/config"
	"analyticsservice/internal/handler"
	"analyticsservice/internal/metrics"
	"analyticsservice/internal/middleware"
	"analyticsservice/internal/repository"
	"analyticsservice/internal/service"
)

// Same server settings as order-service; see the comments there.
const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 10 * time.Second
	idleTimeout       = 60 * time.Second
	shutdownTimeout   = 5 * time.Second
)

func main() {
	// Cancelled on SIGINT (Ctrl+C) or SIGTERM (`docker stop`).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()

	// 1. Initialize Prometheus Metrics
	m := metrics.NewMetrics()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	// 2. Pass metrics instance into repository
	repo := repository.NewAnalyticsRepository(pool, m)
	svc := service.NewAnalyticsService(repo)
	h := handler.NewAnalyticsHandler(svc)

	r := chi.NewRouter()

	// 3. Register global HTTP request metrics middleware
	r.Use(middleware.MetricsMiddleware(m))

	// 4. Expose Prometheus metrics scrape route
	r.Handle("/metrics", promhttp.Handler())

	r.Get("/health", handler.Health)
	r.Get("/analytics/dashboard", h.Dashboard)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Println("analytics service started on: " + cfg.Port)
		serverErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		log.Fatalf("server error: %v", err)
	case <-ctx.Done():
		log.Println("shutdown signal received, draining in-flight requests")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("graceful shutdown did not complete: %v", err)
	}
	log.Println("server stopped")
}
