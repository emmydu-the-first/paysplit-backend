package httpapi

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/emmydu-the-first/paysplit-backend/internal/auth"
)

type AuthHandler struct {
	service  *auth.Service
	db       *pgxpool.Pool
	tokenTTL time.Duration
}

type registerRequest struct {
	Email    string `json:"email" binding:"required"`
	FullName string `json:"full_name" binding:"required"`
	Password string `json:"password" binding:"required"`
}

type loginRequest struct {
	Email    string `json:"email" binding:"required"`
	Password string `json:"password" binding:"required"`
}

func NewAuthHandler(service *auth.Service, db *pgxpool.Pool, tokenTTL time.Duration) *AuthHandler {
	return &AuthHandler{service: service, db: db, tokenTTL: tokenTTL}
}

func (h *AuthHandler) Register(c *gin.Context) {
	if h.service == nil || h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "authentication service is not configured"})
		return
	}
	var request registerRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email, full_name, and password are required"})
		return
	}
	request.Email = strings.TrimSpace(request.Email)
	request.FullName = strings.TrimSpace(request.FullName)

	parsedEmail, err := mail.ParseAddress(request.Email)
	if err != nil || parsedEmail.Address != request.Email {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a valid email address is required"})
		return
	}
	if len(request.FullName) < 2 || len(request.FullName) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "full_name must be between 2 and 100 characters"})
		return
	}
	if len(request.Password) < 10 || len(request.Password) > 72 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "password must be between 10 and 72 bytes"})
		return
	}

	user, token, err := h.service.Register(c.Request.Context(), request.Email, request.FullName, request.Password)
	if err != nil {
		if errors.Is(err, auth.ErrEmailExists) {
			c.JSON(http.StatusConflict, gin.H{"error": "an account with this email already exists"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create account"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"user": user,
		"access_token": token,
		"token_type": "Bearer",
		"expires_in": int64(h.tokenTTL.Seconds()),
	})
}

func (h *AuthHandler) Login(c *gin.Context) {
	if h.service == nil || h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "authentication service is not configured"})
		return
	}
	var request loginRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email and password are required"})
		return
	}
	if len(request.Password) > 72 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "email or password is incorrect"})
		return
	}

	user, token, err := h.service.Login(c.Request.Context(), request.Email, request.Password)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "email or password is incorrect"})
			return
		}
		if errors.Is(err, auth.ErrAccountUnavailable) {
			c.JSON(http.StatusForbidden, gin.H{"error": "account is unavailable"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not sign in"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"user": user,
		"access_token": token,
		"token_type": "Bearer",
		"expires_in": int64(h.tokenTTL.Seconds()),
	})
}

func (h *AuthHandler) Me(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "database is not configured"})
		return
	}
	userID, ok := c.Get(auth.ContextUserID)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
		return
	}
	var user auth.User
	err := h.db.QueryRow(c.Request.Context(), `
		SELECT id::text, email, full_name, status
		FROM users
		WHERE id::text = $1 AND status = 'active'
	`, userID).Scan(&user.ID, &user.Email, &user.FullName, &user.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "account is unavailable"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load account"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"user": user})
}
