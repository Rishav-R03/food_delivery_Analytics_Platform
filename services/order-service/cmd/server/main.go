package main

import (
	"context"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"orderservice/internal/config"
	"orderservice/internal/handler"
	"orderservice/internal/metrics"
	"orderservice/internal/middleware"
	"orderservice/internal/repository"
	"orderservice/internal/service"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	// Server timeouts stop slow or stuck clients from holding connections forever.
	// WriteTimeout must stay above CREATE_ORDER_TIMEOUT, or a slow order would be
	// cut off before its 504 response could be written.
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 10 * time.Second
	idleTimeout       = 60 * time.Second

	// shutdownTimeout is how long in-flight requests get to finish after a stop
	// signal. It is below Docker's default 10s stop grace period, so we finish
	// cleanly before Docker resorts to SIGKILL.
	shutdownTimeout = 5 * time.Second
)

func main() {
	// ctx is cancelled when the process receives SIGINT (Ctrl+C) or SIGTERM
	// (sent by `docker stop` and by cloud orchestrators before a restart).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	m := metrics.NewMetrics()
	repo := repository.NewOrderRepository(m)
	orderService := service.NewOrderService(pool, repo)
	orderHandler := handler.NewOrderHandler(orderService, m, cfg.CreateOrderTimeout)

	r := chi.NewRouter()

	// 1. Declare ALL middlewares FIRST
	r.Use(middleware.MetricsMiddleware(m))

	// 2. Register metric scrape routes
	r.Handle("/metrics", promhttp.Handler())

	// 3. Register application business routes
	r.Post("/orders", orderHandler.CreateOrder)
	r.Get("/health", handler.Health)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}

	// ListenAndServe blocks, so it runs in its own goroutine while main waits
	// for either a server error or a stop signal.
	serverErr := make(chan error, 1)
	go func() {
		log.Println("server started on: " + cfg.Port)
		serverErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		// The server failed on its own, for example because the port is taken.
		log.Fatalf("server error: %v", err)
	case <-ctx.Done():
		log.Println("shutdown signal received, draining in-flight requests")
	}

	// Shutdown stops accepting new connections and waits for active requests
	// to finish, up to shutdownTimeout. The deferred pool.Close() then runs,
	// so no request loses its database connection mid-transaction.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// Usually context.DeadlineExceeded: some requests outlived shutdownTimeout.
		log.Printf("graceful shutdown did not complete: %v", err)
	}
	log.Println("server stopped")
}
