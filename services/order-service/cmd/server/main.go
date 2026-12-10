package main

import (
	"context"
	"log"
	"net/http"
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

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	pool, err := pgxpool.New(context.Background(), cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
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
	log.Println("server started on: " + cfg.Port)
	log.Fatal(http.ListenAndServe(":"+cfg.Port, r))
}
