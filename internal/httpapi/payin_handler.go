package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"log"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
}

type payInResponse struct {
	ID               string `json:"id"`
	Reference        string `json:"reference"`
	AmountKobo       int64  `json:"amount_kobo"`
	Currency         string `json:"currency"`
	Status           string `json:"status"`
	AuthorizationURL string `json:"authorization_url,omitempty"`
	AccessCode       string `json:"access_code,omitempty"`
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
	idempotencyKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if len(idempotencyKey) < 8 || len(idempotencyKey) > 128 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Idempotency-Key header must be between 8 and 128 characters"})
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
		INSERT INTO payins
			(user_id, wallet_id, provider, provider_reference, idempotency_key, amount_kobo, currency, status)
		VALUES ($1::text::uuid, $2::text::uuid, 'paystack', $3, $4, $5, 'NGN', 'pending')
		RETURNING id::text
	`, userID, walletID, reference, idempotencyKey, request.AmountKobo).Scan(&payInID)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			var existing payInResponse
			loadErr := h.db.QueryRow(c.Request.Context(), `
				SELECT id::text, provider_reference, amount_kobo, currency, status,
				       COALESCE(provider_metadata->>'authorization_url', ''),
				       COALESCE(provider_metadata->>'access_code', '')
				FROM payins
				WHERE user_id::text = $1 AND idempotency_key = $2
			`, userID, idempotencyKey).Scan(
				&existing.ID, &existing.Reference, &existing.AmountKobo, &existing.Currency,
				&existing.Status, &existing.AuthorizationURL, &existing.AccessCode,
			)
			if loadErr == nil {
				if existing.AmountKobo != request.AmountKobo || existing.Currency != currency {
					c.JSON(http.StatusConflict, gin.H{"error": "Idempotency-Key was already used with a different request"})
					return
				}
				c.JSON(http.StatusOK, gin.H{"payin": existing})
				return
			}
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create payment record"})
		return
	}

	result, err := h.provider.InitializePayIn(c.Request.Context(), payments.PayInRequest{
		Email: email,
		AmountKobo: request.AmountKobo,
		Currency: currency,
		Reference: reference,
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
	if result.AuthorizationURL == "" {
		_, _ = h.db.Exec(c.Request.Context(), `
			UPDATE payins SET status = 'failed', updated_at = now() WHERE id::text = $1
		`, payInID)
		c.JSON(http.StatusBadGateway, gin.H{"error": "payment provider did not return a checkout URL"})
		return
	}

	_, err = h.db.Exec(c.Request.Context(), `
		UPDATE payins
		SET provider_metadata = jsonb_build_object(
			'authorization_url', $2::text,
			'access_code', $3::text
		),
		updated_at = now()
		WHERE id::text = $1
	`, payInID, result.AuthorizationURL, result.AccessCode)
	if err != nil {
		log.Printf("Pay-in session database update failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save payment session"})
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

type payInHistoryItem struct {
	ID         string `json:"id"`
	Reference  string `json:"reference"`
	AmountKobo int64  `json:"amount_kobo"`
	Currency   string `json:"currency"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
	ReceivedAt string `json:"received_at,omitempty"`
}

func (h *PayInHandler) List(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	rows, err := h.db.Query(c.Request.Context(), `
		SELECT id::text, provider_reference, amount_kobo, currency, status,
		       to_char(created_at, 'YYYY-MM-DD"T"HH24:MI:SSOF'),
		       COALESCE(to_char(received_at, 'YYYY-MM-DD"T"HH24:MI:SSOF'), '')
		FROM payins
		WHERE user_id::text = $1
		ORDER BY created_at DESC
		LIMIT 100
	`, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load pay-in history"})
		return
	}
	defer rows.Close()

	items := make([]payInHistoryItem, 0)
	for rows.Next() {
		var item payInHistoryItem
		if err := rows.Scan(&item.ID, &item.Reference, &item.AmountKobo, &item.Currency,
			&item.Status, &item.CreatedAt, &item.ReceivedAt); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read pay-in history"})
			return
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read pay-in history"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"payins": items})
}
