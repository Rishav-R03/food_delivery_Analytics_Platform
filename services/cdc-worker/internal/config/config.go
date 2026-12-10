// Package config reads the worker's settings from environment variables.
// Defaults let the worker run against local databases with no setup;
// docker-compose (or a cloud deployment) overrides them.
package config

import "os"

type Config struct {
	HTTPPort string
	// SourceDatabaseURL is the OLTP database (orders); TargetDatabaseURL is the OLAP database (analytics).
	SourceDatabaseURL string
	TargetDatabaseURL string
}

func Load() *Config {
	return &Config{
		HTTPPort:          getEnv("HTTP_PORT", "8082"),
		SourceDatabaseURL: getEnv("SOURCE_DATABASE_URL", "postgres://postgres:postgres@localhost:5432/orders?sslmode=disable"),
		TargetDatabaseURL: getEnv("TARGET_DATABASE_URL", "postgres://postgres:postgres@localhost:5433/analytics?sslmode=disable"),
	}
}

func getEnv(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok && value != "" {
		return value
	}
	return fallback
}
