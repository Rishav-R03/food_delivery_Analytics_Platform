// Package config reads the service's settings from environment variables.
// Defaults let the service run against a local database with no setup;
// docker-compose (or a cloud deployment) overrides them.
package config

import (
	"fmt"
	"os"
	"time"
)

type Config struct {
	Port               string
	DatabaseURL        string
	CreateOrderTimeout time.Duration
}

func Load() (*Config, error) {
	timeout, err := time.ParseDuration(getEnv("CREATE_ORDER_TIMEOUT", "2s"))
	if err != nil {
		return nil, fmt.Errorf("invalid CREATE_ORDER_TIMEOUT: %w", err)
	}

	return &Config{
		Port:               getEnv("PORT", "8000"),
		DatabaseURL:        getEnv("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/orders?sslmode=disable"),
		CreateOrderTimeout: timeout,
	}, nil
}

func getEnv(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok && value != "" {
		return value
	}
	return fallback
}
