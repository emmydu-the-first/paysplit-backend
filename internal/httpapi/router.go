package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/emmydu-the-first/paysplit-backend/internal/auth"
	"github.com/emmydu-the-first/paysplit-backend/internal/encryption"
	"github.com/emmydu-the-first/paysplit-backend/internal/kyc"
	"github.com/emmydu-the-first/paysplit-backend/internal/providers/verification"
	"github.com/emmydu-the-first/paysplit-backend/internal/providers/payments"
)

type Dependencies struct {
	DB                *pgxpool.Pool
	JWTSecret         string
	JWTIssuer         string
	JWTAccessTokenTTL time.Duration
	KYCProvider       verification.Provider
	PaymentProvider   payments.Provider
	BeneficiaryCipher *encryption.Cipher
}

func NewRouter(deps Dependencies) *gin.Engine {
	router := gin.New()
	router.Use(gin.Logger(), gin.Recovery())
	router.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
		c.Next()
	})

	router.GET("/health/live", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "paysplit-api"})
	})

	router.GET("/health/ready", func(c *gin.Context) {
		if deps.DB == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"status": "not_ready",
				"database": "not_configured",
			})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		if err := deps.DB.Ping(ctx); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"status": "not_ready",
				"database": "unavailable",
			})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready", "database": "connected"})
	})

	api := router.Group("/api/v1")
	api.GET("/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"name": "PaySplit API", "version": "v1"})
	})

	webhookHandler := NewPaystackWebhookHandler(deps.DB, deps.PaymentProvider)
	router.POST("/webhooks/paystack", webhookHandler.Handle)

	var authService *auth.Service
	if deps.DB != nil && len(deps.JWTSecret) >= 32 && deps.JWTIssuer != "" && deps.JWTAccessTokenTTL > 0 {
		authService = auth.NewService(deps.DB, deps.JWTSecret, deps.JWTIssuer, deps.JWTAccessTokenTTL)
	}
	authHandler := NewAuthHandler(authService, deps.DB, deps.JWTAccessTokenTTL)
	api.POST("/auth/register", authHandler.Register)
	api.POST("/auth/login", authHandler.Login)
	if authService != nil {
		api.GET("/auth/me", authService.Middleware(), authHandler.Me)

		splitHandler := NewSplitHandler(deps.DB)
		api.GET("/split-rules", authService.Middleware(), splitHandler.List)
		api.POST("/split-rules", authService.Middleware(), splitHandler.Create)
		api.DELETE("/split-rules/:id", authService.Middleware(), splitHandler.Delete)
		api.POST("/split-rules/preview", authService.Middleware(), splitHandler.Preview)

		beneficiaryHandler := NewBeneficiaryHandler(deps.DB, deps.PaymentProvider, deps.BeneficiaryCipher)
		api.GET("/beneficiaries", authService.Middleware(), beneficiaryHandler.List)
		api.POST("/beneficiaries", authService.Middleware(), beneficiaryHandler.Create)
		api.DELETE("/beneficiaries/:id", authService.Middleware(), beneficiaryHandler.Delete)

		payInHandler := NewPayInHandler(deps.DB, deps.PaymentProvider)
		api.POST("/payments/payins", authService.Middleware(), payInHandler.Create)
		api.GET("/payments/payins", authService.Middleware(), payInHandler.List)

		kycService := kyc.NewService(deps.DB, deps.KYCProvider)
		kycHandler := NewKYCHandler(kycService)
		transferHandler := NewTransferHandler(deps.DB, deps.PaymentProvider, kycService)
		api.POST("/transfers", authService.Middleware(), transferHandler.Create)
		api.GET("/transfers", authService.Middleware(), transferHandler.List)
		api.POST("/kyc/identity", authService.Middleware(), kycHandler.VerifyIdentity)
		api.POST("/kyc/liveness", authService.Middleware(), kycHandler.CheckLiveness)
		api.GET("/kyc/status", authService.Middleware(), kycHandler.Status)
	} else {
		unavailable := func(c *gin.Context) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "authentication service is not configured"})
		}
		api.GET("/auth/me", unavailable)
		api.GET("/split-rules", unavailable)
		api.POST("/split-rules", unavailable)
		api.DELETE("/split-rules/:id", unavailable)
		api.POST("/split-rules/preview", unavailable)
		api.POST("/kyc/identity", unavailable)
		api.POST("/kyc/liveness", unavailable)
		api.GET("/kyc/status", unavailable)
		api.POST("/payments/payins", unavailable)
		api.GET("/payments/payins", unavailable)
		api.POST("/transfers", unavailable)
		api.GET("/transfers", unavailable)
		api.GET("/beneficiaries", unavailable)
		api.POST("/beneficiaries", unavailable)
		api.DELETE("/beneficiaries/:id", unavailable)
	}

	return router
}
