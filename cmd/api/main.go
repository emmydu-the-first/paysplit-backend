package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"

	"github.com/emmydu-the-first/paysplit-backend/internal/config"
	"github.com/emmydu-the-first/paysplit-backend/internal/encryption"
	"github.com/emmydu-the-first/paysplit-backend/internal/httpapi"
	"github.com/emmydu-the-first/paysplit-backend/internal/providers/prembly"
	"github.com/emmydu-the-first/paysplit-backend/internal/providers/paystack"
)

func main() {
	_ = godotenv.Load()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load configuration: %v", err)
	}

	var beneficiaryCipher *encryption.Cipher
	if cfg.BeneficiaryEncryptionKey != "" {
		beneficiaryCipher, err = encryption.NewFromBase64(cfg.BeneficiaryEncryptionKey)
		if err != nil {
			log.Fatalf("configure beneficiary encryption: %v", err)
		}
	}

	var pool *pgxpool.Pool
	if cfg.DatabaseURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		pool, err = pgxpool.New(ctx, cfg.DatabaseURL)
		if err != nil {
			log.Fatalf("create database pool: %v", err)
		}
		defer pool.Close()
	}

	if cfg.Environment == "production" && pool == nil {
		log.Fatal("DATABASE_URL is required in production")
	}
	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler: httpapi.NewRouter(httpapi.Dependencies{
			DB: pool,
			JWTSecret: cfg.JWTSecret,
			JWTIssuer: cfg.JWTIssuer,
			JWTAccessTokenTTL: cfg.JWTAccessTokenTTL,
			KYCProvider: prembly.NewClient(cfg.PremblyAPIKey, cfg.PremblyBaseURL, 15*time.Second),
			PaymentProvider: paystack.NewClient(cfg.PaystackSecretKey, cfg.PaystackBaseURL, 20*time.Second),
			BeneficiaryCipher: beneficiaryCipher,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       60 * time.Second,
	}

	serverErrors := make(chan error, 1)
	go func() {
		log.Printf("PaySplit API listening on :%s (%s)", cfg.Port, cfg.Environment)
		serverErrors <- server.ListenAndServe()
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP server: %v", err)
		}
	case sig := <-stop:
		log.Printf("received signal %s; shutting down", sig)
		ctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Printf("graceful shutdown failed: %v", err)
			_ = server.Close()
		}
	}
}
