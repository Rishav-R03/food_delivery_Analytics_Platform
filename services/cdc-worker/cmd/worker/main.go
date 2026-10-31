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

	// Works cleanly both in container and locally if run from app root
	cfg, err := config.Load("config/worker.yaml")
	if err != nil {
		log.Fatal(err)
	}

	sourceDSN := config.BuildDSN(
		cfg.SourceDB.Host,
		cfg.SourceDB.Port,
		cfg.SourceDB.User,
		cfg.SourceDB.Password,
		cfg.SourceDB.DBName,
	)

	sourcePool, err := pgxpool.New(
		ctx,
		sourceDSN,
	)
	if err != nil {
		log.Fatal(err)
	}
	defer sourcePool.Close()

	targetDSN := config.BuildDSN(
		cfg.TargetDB.Host,
		cfg.TargetDB.Port,
		cfg.TargetDB.User,
		cfg.TargetDB.Password,
		cfg.TargetDB.DBName,
	)

	targetPool, err := pgxpool.New(
		ctx,
		targetDSN,
	)
	if err != nil {
		log.Fatal(err)
	}
	defer targetPool.Close()

	// 2. Wire the pipeline: SyncService loads one order, OutboxProcessor guarantees
	// delivery, Reconciler proves OLTP and OLAP agree.
	syncService := service.NewSyncService(sourcePool, targetPool, m)
	processor := service.NewOutboxProcessor(sourcePool, syncService, m)
	reconciler := service.NewReconciler(sourcePool, targetPool, m)

	// 3. HTTP server on port 8082: metrics, health and on-demand reconciliation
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

	srv := &http.Server{Addr: ":8082", Handler: mux}
	go func() {
		log.Println("cdc worker http server running on :8082 (/metrics, /health, /reconciliation)")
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
