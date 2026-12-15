package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const developmentJWTSecret = "development-only-change-me-use-at-least-32-characters"

type Config struct {
	Environment               string
	Port                      string
	DatabaseURL               string
	PremblyAPIKey             string
	PremblyBaseURL            string
	PaystackSecretKey         string
	PaystackBaseURL           string
	BeneficiaryEncryptionKey string
	JWTSecret                 string
	JWTIssuer                 string
	JWTAccessTokenTTL         time.Duration
	ReadTimeout               time.Duration
	WriteTimeout              time.Duration
	ShutdownTimeout           time.Duration
}

func Load() (Config, error) {
	cfg := Config{
		Environment:               getEnv("APP_ENV", "development"),
		Port:                      getEnv("APP_PORT", "8080"),
		DatabaseURL:               os.Getenv("DATABASE_URL"),
		PremblyAPIKey:             os.Getenv("PREMBLY_API_KEY"),
		PremblyBaseURL:            getEnv("PREMBLY_BASE_URL", "https://api.prembly.com"),
		PaystackSecretKey:         os.Getenv("PAYSTACK_SECRET_KEY"),
		PaystackBaseURL:           getEnv("PAYSTACK_BASE_URL", "https://api.paystack.co"),
		BeneficiaryEncryptionKey: os.Getenv("BENEFICIARY_ENCRYPTION_KEY"),
		JWTSecret:                 getEnv("JWT_SECRET", developmentJWTSecret),
		JWTIssuer:                 getEnv("JWT_ISSUER", "paysplit-api"),
		JWTAccessTokenTTL:         15 * time.Minute,
		ReadTimeout:               10 * time.Second,
		WriteTimeout:              15 * time.Second,
		ShutdownTimeout:           10 * time.Second,
	}

	var err error
	if cfg.ReadTimeout, err = durationEnv("APP_READ_TIMEOUT", cfg.ReadTimeout); err != nil {
		return Config{}, err
	}
	if cfg.WriteTimeout, err = durationEnv("APP_WRITE_TIMEOUT", cfg.WriteTimeout); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = durationEnv("APP_SHUTDOWN_TIMEOUT", cfg.ShutdownTimeout); err != nil {
		return Config{}, err
	}
	if cfg.JWTAccessTokenTTL, err = durationEnv("JWT_ACCESS_TOKEN_TTL", cfg.JWTAccessTokenTTL); err != nil {
		return Config{}, err
	}
	if cfg.Environment != "development" && cfg.Environment != "test" && cfg.Environment != "production" {
		return Config{}, fmt.Errorf("APP_ENV must be development, test, or production")
	}
	port, err := strconv.Atoi(cfg.Port)
	if err != nil || port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("APP_PORT must be a valid TCP port")
	}
	if cfg.JWTIssuer == "" || len(cfg.JWTSecret) < 32 {
		return Config{}, fmt.Errorf("JWT_ISSUER is required and JWT_SECRET must contain at least 32 characters")
	}
	if cfg.Environment == "production" && (os.Getenv("JWT_SECRET") == "" || cfg.JWTSecret == developmentJWTSecret || strings.Contains(strings.ToLower(cfg.JWTSecret), "replace-this")) {
		return Config{}, fmt.Errorf("JWT_SECRET must be explicitly configured in production")
	}
	if cfg.Environment == "production" && cfg.BeneficiaryEncryptionKey == "" {
		return Config{}, fmt.Errorf("BENEFICIARY_ENCRYPTION_KEY must be configured in production")
	}
	if cfg.PaystackSecretKey != "" && !strings.HasPrefix(cfg.PaystackSecretKey, "sk_test_") {
		return Config{}, fmt.Errorf("PAYSTACK_SECRET_KEY must be a test-mode key beginning with sk_test_")
	}
	if cfg.PremblyAPIKey != "" && !strings.HasPrefix(cfg.PremblyAPIKey, "test_sk_") {
		return Config{}, fmt.Errorf("PREMBLY_API_KEY must be a sandbox key beginning with test_sk_")
	}
	return cfg, nil
}

func getEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func durationEnv(key string, fallback time.Duration) (time.Duration, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", key)
	}
	return parsed, nil
}
