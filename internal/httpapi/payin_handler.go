package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/emmydu-the-first/paysplit-backend/internal/providers/payments"
)

type PayInHandler struct {
	db       *pgxpool.Pool
	provider payments.Provider
}

type createPayInRequest struct {
	AmountKobo int64  `json:"amount_kobo" binding:"required"`
	Currency   string `json:"currency"`
	CallbackURL string `json:"callback_url"`
}

type payInResponse struct {
	ID                string `json:"id"`
	Reference         string `json:"reference"`
	AmountKobo        int64  `json:"amount_kobo"`
	Currency          string `json:"currency"`
	Status            string `json:"status"`
	AuthorizationURL  string `json:"authorization_url"`
	AccessCode        string `json:"access_code"`
}

func NewPayInHandler(db *pgxpool.Pool, provider payments.Provider) *PayInHandler {
	return &PayInHandler{db: db, provider: provider}
}

func (h *PayInHandler) Create(c *gin.Context) {
	if h.provider == nil || !h.provider.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Paystack test provider is not configured"})
		return
	}
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	var request createPayInRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.AmountKobo <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "amount_kobo must be greater than zero"})
		return
	}
	currency := strings.ToUpper(strings.TrimSpace(request.Currency))
	if currency == "" {
		currency = "NGN"
	}
	if currency != "NGN" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "only NGN is supported"})
		return
	}

	var email, walletID string
	err := h.db.QueryRow(c.Request.Context(), `
		SELECT users.email, wallets.id::text
		FROM users
		JOIN wallets ON wallets.user_id = users.id
		WHERE users.id::text = $1
		  AND users.status = 'active'
		  AND wallets.wallet_type = 'main'
		  AND wallets.currency = 'NGN'
		  AND wallets.status = 'active'
	`, userID).Scan(&email, &walletID)
	if errors.Is(err, pgx.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": "active main wallet was not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load payment account"})
		return
	}

	reference, err := newPaymentReference()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not generate payment reference"})
		return
	}
	var payInID string
	err = h.db.QueryRow(c.Request.Context(), `
		INSERT INTO payins (user_id, wallet_id, provider, provider_reference, amount_kobo, currency, status)
		VALUES ($1::text::uuid, $2::text::uuid, 'paystack', $3, $4, 'NGN', 'pending')
		RETURNING id::text
	`, userID, walletID, reference, request.AmountKobo).Scan(&payInID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create payment record"})
		return
	}

	result, err := h.provider.InitializePayIn(c.Request.Context(), payments.PayInRequest{
		Email: email,
		AmountKobo: request.AmountKobo,
		Currency: currency,
		Reference: reference,
		CallbackURL: strings.TrimSpace(request.CallbackURL),
	})
	if err != nil {
		_, _ = h.db.Exec(c.Request.Context(), `
			UPDATE payins SET status = 'failed', updated_at = now() WHERE id::text = $1
		`, payInID)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not initialize Paystack payment"})
		return
	}
	if result.Reference != "" && result.Reference != reference {
		_, _ = h.db.Exec(c.Request.Context(), `
			UPDATE payins SET status = 'failed', updated_at = now() WHERE id::text = $1
		`, payInID)
		c.JSON(http.StatusBadGateway, gin.H{"error": "payment provider returned an unexpected reference"})
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"payin": payInResponse{
			ID: payInID,
			Reference: reference,
			AmountKobo: request.AmountKobo,
			Currency: currency,
			Status: "pending",
			AuthorizationURL: result.AuthorizationURL,
			AccessCode: result.AccessCode,
		},
	})
}

func newPaymentReference() (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return "ps_" + hex.EncodeToString(random), nil
}

var _ context.Context
