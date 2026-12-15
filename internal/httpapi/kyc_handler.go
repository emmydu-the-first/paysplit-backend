package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/emmydu-the-first/paysplit-backend/internal/auth"
	"github.com/emmydu-the-first/paysplit-backend/internal/kyc"
	"github.com/emmydu-the-first/paysplit-backend/internal/providers/verification"
)

type KYCHandler struct {
	service *kyc.Service
}

type identityVerificationRequest struct {
	IdentityType string `json:"identity_type" binding:"required"`
	Number       string `json:"number" binding:"required"`
}

type livenessRequest struct {
	Image string `json:"image" binding:"required"`
}

func NewKYCHandler(service *kyc.Service) *KYCHandler {
	return &KYCHandler{service: service}
}

func (h *KYCHandler) VerifyIdentity(c *gin.Context) {
	var request identityVerificationRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "identity_type and number are required"})
		return
	}
	identityType := verification.IdentityType(strings.ToLower(strings.TrimSpace(request.IdentityType)))
	if identityType != verification.IdentityBVN && identityType != verification.IdentityNIN {
		c.JSON(http.StatusBadRequest, gin.H{"error": "identity_type must be bvn or nin"})
		return
	}
	userID, ok := currentUserID(c)
	if !ok {
		return
	}

	record, err := h.service.VerifyIdentity(c.Request.Context(), userID, identityType, request.Number)
	if err != nil {
		if errors.Is(err, verification.ErrInvalidInput) || errors.Is(err, verification.ErrInvalidIdentityType) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "identity number is invalid"})
			return
		}
		if errors.Is(err, verification.ErrProviderNotConfigured) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "KYC provider is not configured"})
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": "identity verification provider is unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"verification": record})
}

func (h *KYCHandler) CheckLiveness(c *gin.Context) {
	var request livenessRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "image is required"})
		return
	}
	request.Image = strings.TrimSpace(request.Image)
	if request.Image == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "image is required"})
		return
	}
	if len(request.Image) > 6*1024*1024 {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "image payload exceeds 6 MB"})
		return
	}
	userID, ok := currentUserID(c)
	if !ok {
		return
	}

	record, err := h.service.CheckLiveness(c.Request.Context(), userID, request.Image)
	if err != nil {
		if errors.Is(err, verification.ErrInvalidInput) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "image is invalid"})
			return
		}
		if errors.Is(err, verification.ErrProviderNotConfigured) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "KYC provider is not configured"})
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": "liveness provider is unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"verification": record})
}

func (h *KYCHandler) Status(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	status, err := h.service.GetStatus(c.Request.Context(), userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load KYC status"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"kyc": status})
}

var _ = auth.ContextUserID
