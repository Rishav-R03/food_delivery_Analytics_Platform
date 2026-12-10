package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"cdcworker/internal/config"
	"cdcworker/internal/consumer"
	"cdcworker/internal/metrics"
	"cdcworker/internal/service"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 1. Initialize Prometheus Metrics
	m := metrics.NewMetrics()

	cfg := config.Load()
	sourceDSN := cfg.SourceDatabaseURL

	sourcePool, err := pgxpool.New(ctx, sourceDSN)
	if err != nil {
		log.Fatal(err)
	}
	defer sourcePool.Close()

	targetPool, err := pgxpool.New(ctx, cfg.TargetDatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer targetPool.Close()

	// 2. Wire the pipeline: SyncService loads one order, OutboxProcessor guarantees
	// delivery, Reconciler proves OLTP and OLAP agree.
	syncService := service.NewSyncService(sourcePool, targetPool, m)
	processor := service.NewOutboxProcessor(sourcePool, syncService, m)
	reconciler := service.NewReconciler(sourcePool, targetPool, m)

	// 3. HTTP server (default port 8082): metrics, health and on-demand reconciliation
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("healthy"))
	})
	mux.HandleFunc("/reconciliation", func(w http.ResponseWriter, r *http.Request) {
		report, err := reconciler.Reconcile(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(report)
	})

	srv := &http.Server{
		Addr:              ":" + cfg.HTTPPort,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		// /reconciliation aggregates all of history in both databases, so it
		// gets more time than the order and analytics APIs.
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	go func() {
		log.Printf("cdc worker http server running on :%s (/metrics, /health, /reconciliation)", cfg.HTTPPort)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("failed to start http server: %v", err)
		}
	}()

	// 4. NOTIFY only wakes the processor early; the poll interval covers anything missed.
	wake := make(chan struct{}, 1)
	go func() {
		if err := consumer.Listen(ctx, sourceDSN, wake); err != nil {
			log.Printf("listener stopped, falling back to polling: %v", err)
		}
	}()

	go reconciler.Run(ctx)

	processor.Run(ctx, wake)

	log.Println("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(shutdownCtx)
}
