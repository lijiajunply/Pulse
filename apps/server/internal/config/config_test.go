package config

import (
	"strings"
	"testing"
)

func TestLoadDefaultsAndValidation(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("DB_PASSWORD", "test_pw")
	t.Setenv("APP_PORT", "8080")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Auth.SessionSecret == "" || !cfg.Auth.DevAuth {
		t.Fatalf("unexpected dev auth config: %+v", cfg.Auth)
	}
	if cfg.Ingest.DedupDays < 14 {
		t.Fatalf("dedup days too small: %d", cfg.Ingest.DedupDays)
	}
	dsn := cfg.DB.DSN()
	if !strings.Contains(dsn, "TimeZone=UTC") || !strings.Contains(dsn, "dbname='pulse'") {
		t.Fatalf("unexpected dsn: %s", dsn)
	}
}

func TestProductionForbidsDevAuth(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("DB_PASSWORD", "test_pw")
	t.Setenv("DEV_AUTH_ENABLED", "true")
	if _, err := Load(); err == nil {
		t.Fatal("expected production dev auth rejection")
	}
}

func TestInvalidDurationRejected(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("DB_PASSWORD", "test_pw")
	t.Setenv("WORKER_POLL_INTERVAL", "nope")
	if _, err := Load(); err == nil {
		t.Fatal("expected duration validation error")
	}
}
