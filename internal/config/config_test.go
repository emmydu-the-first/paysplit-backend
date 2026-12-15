package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("APP_ENV", "")
	t.Setenv("APP_PORT", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("APP_READ_TIMEOUT", "")
	t.Setenv("APP_WRITE_TIMEOUT", "")
	t.Setenv("APP_SHUTDOWN_TIMEOUT", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Environment != "development" || cfg.Port != "8080" {
		t.Fatalf("unexpected defaults: environment=%q port=%q", cfg.Environment, cfg.Port)
	}
	if cfg.ReadTimeout != 10*time.Second {
		t.Fatalf("ReadTimeout = %v, want 10s", cfg.ReadTimeout)
	}
}

func TestLoadRejectsInvalidEnvironment(t *testing.T) {
	t.Setenv("APP_ENV", "staging")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid APP_ENV to fail")
	}
}

func TestLoadRejectsInvalidDuration(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("APP_READ_TIMEOUT", "not-a-duration")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid duration to fail")
	}
}

func TestLoadRejectsInvalidPort(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("APP_READ_TIMEOUT", "")
	t.Setenv("APP_PORT", "70000")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid port to fail")
	}
}

func TestLoadRejectsShortJWTSecret(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("JWT_SECRET", "too-short")
	if _, err := Load(); err == nil {
		t.Fatal("expected short JWT_SECRET to fail")
	}
}

func TestLoadRejectsLiveProviderKeys(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_not_allowed")
	t.Setenv("PREMBLY_API_KEY", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected live Paystack key to be rejected")
	}

	t.Setenv("PAYSTACK_SECRET_KEY", "")
	t.Setenv("PREMBLY_API_KEY", "live_prembly_key")
	if _, err := Load(); err == nil {
		t.Fatal("expected live Prembly key to be rejected")
	}
}

func TestLoadRequiresBeneficiaryEncryptionInProduction(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("JWT_SECRET", "production-secret-with-more-than-thirty-two-characters")
	t.Setenv("BENEFICIARY_ENCRYPTION_KEY", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected production configuration without beneficiary encryption key to fail")
	}
}
