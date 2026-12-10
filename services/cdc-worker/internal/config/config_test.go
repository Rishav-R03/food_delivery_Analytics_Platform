package config

import "testing"

func TestLoad(t *testing.T) {
	t.Run("defaults when unset", func(t *testing.T) {
		t.Setenv("HTTP_PORT", "")
		t.Setenv("SOURCE_DATABASE_URL", "")
		t.Setenv("TARGET_DATABASE_URL", "")

		cfg := Load()
		if cfg.HTTPPort != "8082" {
			t.Errorf("HTTPPort = %q, want 8082", cfg.HTTPPort)
		}
		// Source and target must never default to the same database.
		if cfg.SourceDatabaseURL == cfg.TargetDatabaseURL {
			t.Error("source and target default to the same database URL")
		}
	})

	t.Run("environment overrides defaults", func(t *testing.T) {
		t.Setenv("HTTP_PORT", "9999")
		t.Setenv("SOURCE_DATABASE_URL", "postgres://a")
		t.Setenv("TARGET_DATABASE_URL", "postgres://b")

		cfg := Load()
		if cfg.HTTPPort != "9999" || cfg.SourceDatabaseURL != "postgres://a" || cfg.TargetDatabaseURL != "postgres://b" {
			t.Errorf("Load() = %+v, environment values were not used", cfg)
		}
	})
}
