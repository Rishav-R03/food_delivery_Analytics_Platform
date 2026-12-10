package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	// t.Setenv sets a variable for this test only and restores it afterwards.
	// An empty value counts as unset, so the defaults apply.
	t.Setenv("PORT", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("CREATE_ORDER_TIMEOUT", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Port != "8000" {
		t.Errorf("Port = %q, want 8000", cfg.Port)
	}
	if cfg.CreateOrderTimeout != 2*time.Second {
		t.Errorf("CreateOrderTimeout = %v, want 2s", cfg.CreateOrderTimeout)
	}
	if cfg.DatabaseURL == "" {
		t.Error("DatabaseURL default is empty")
	}
}

func TestLoadFromEnvironment(t *testing.T) {
	t.Setenv("PORT", "9000")
	t.Setenv("DATABASE_URL", "postgres://u:p@db:5432/x")
	t.Setenv("CREATE_ORDER_TIMEOUT", "750ms")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Port != "9000" || cfg.DatabaseURL != "postgres://u:p@db:5432/x" || cfg.CreateOrderTimeout != 750*time.Millisecond {
		t.Errorf("Load() = %+v, environment values were not used", cfg)
	}
}

// A bad timeout must stop the service at startup instead of running with a
// surprise value: fail fast.
func TestLoadRejectsInvalidTimeout(t *testing.T) {
	t.Setenv("CREATE_ORDER_TIMEOUT", "abc")

	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted an invalid CREATE_ORDER_TIMEOUT")
	}
}
