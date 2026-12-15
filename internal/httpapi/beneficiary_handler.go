package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/emmydu-the-first/paysplit-backend/internal/encryption"
	"github.com/emmydu-the-first/paysplit-backend/internal/providers/payments"
)

var (
	nigerianAccountNumber = regexp.MustCompile(`^\d{10}$`)
	nigerianBankCode      = regexp.MustCompile(`^\d{3}$`)
)

type BeneficiaryHandler struct {
	db       *pgxpool.Pool
	provider payments.Provider
	cipher   *encryption.Cipher
}

type createBeneficiaryRequest struct {
	AccountNumber string `json:"account_number" binding:"required"`
	BankCode      string `json:"bank_code" binding:"required"`
	BankName      string `json:"bank_name"`
	Consent       bool   `json:"consent"`
}

type beneficiaryResponse struct {
	ID                  string `json:"id"`
	BankCode            string `json:"bank_code"`
	BankName            string `json:"bank_name,omitempty"`
	AccountNumberLast4  string `json:"account_number_last4"`
	AccountName         string `json:"account_name"`
	Status              string `json:"status"`
}

func NewBeneficiaryHandler(db *pgxpool.Pool, provider payments.Provider, cipher *encryption.Cipher) *BeneficiaryHandler {
	return &BeneficiaryHandler{db: db, provider: provider, cipher: cipher}
}

func (h *BeneficiaryHandler) List(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	rows, err := h.db.Query(c.Request.Context(), `
		SELECT id::text, bank_code, COALESCE(bank_name, ''),
		       account_number_last4, account_name, status
		FROM beneficiaries
		WHERE user_id::text = $1
		ORDER BY created_at DESC, id DESC
	`, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load beneficiaries"})
		return
	}
	defer rows.Close()

	items := make([]beneficiaryResponse, 0)
	for rows.Next() {
		var item beneficiaryResponse
		if err := rows.Scan(&item.ID, &item.BankCode, &item.BankName, &item.AccountNumberLast4, &item.AccountName, &item.Status); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read beneficiaries"})
			return
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read beneficiaries"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"beneficiaries": items})
}

func (h *BeneficiaryHandler) Create(c *gin.Context) {
	if h.provider == nil || !h.provider.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Paystack test provider is not configured"})
		return
	}
	if h.cipher == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "beneficiary encryption is not configured"})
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

	var request createBeneficiaryRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "account_number and bank_code are required"})
		return
	}
	if !request.Consent {
		c.JSON(http.StatusBadRequest, gin.H{"error": "consent is required before verifying bank account details"})
		return
	}
	accountNumber := strings.TrimSpace(request.AccountNumber)
	bankCode := strings.TrimSpace(request.BankCode)
	bankName := strings.TrimSpace(request.BankName)
	if !nigerianAccountNumber.MatchString(accountNumber) || !nigerianBankCode.MatchString(bankCode) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a valid 10-digit account number and 3-digit bank code are required"})
		return
	}

	fingerprint := h.cipher.Fingerprint(bankCode + ":" + accountNumber)
	encryptedAccount, err := h.cipher.Encrypt(accountNumber)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not protect beneficiary account details"})
		return
	}

	tx, err := h.db.Begin(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not start beneficiary creation"})
		return
	}
	defer func() { _ = tx.Rollback(c.Request.Context()) }()

	var lockedUserID string
	if err := tx.QueryRow(c.Request.Context(), `
		SELECT id::text FROM users WHERE id::text = $1 FOR UPDATE
	`, userID).Scan(&lockedUserID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not validate account"})
		return
	}

	var existing beneficiaryResponse
	var existingHash string
	err = tx.QueryRow(c.Request.Context(), `
		SELECT id::text, bank_code, COALESCE(bank_name, ''),
		       account_number_last4, account_name, status, request_hash
		FROM beneficiaries
		WHERE user_id::text = $1 AND idempotency_key = $2
		FOR UPDATE
	`, userID, idempotencyKey).Scan(
		&existing.ID, &existing.BankCode, &existing.BankName,
		&existing.AccountNumberLast4, &existing.AccountName, &existing.Status, &existingHash,
	)
	if err == nil {
		if existingHash != fingerprint {
			c.JSON(http.StatusConflict, gin.H{"error": "Idempotency-Key was already used for different bank details"})
			return
		}
		if err := tx.Commit(c.Request.Context()); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read existing beneficiary"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"beneficiary": existing})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not check existing beneficiary"})
		return
	}

	var beneficiaryID string
	err = tx.QueryRow(c.Request.Context(), `
		INSERT INTO beneficiaries
			(user_id, bank_code, bank_name, account_number_encrypted,
			 account_number_last4, account_name, consent_obtained, consent_recorded_at,
			 idempotency_key, request_hash, status)
		VALUES ($1::text::uuid, $2, NULLIF($3, ''), $4, $5, 'Pending verification', true, now(), $6, $7, 'pending')
		RETURNING id::text
	`, userID, bankCode, bankName, encryptedAccount, accountNumber[len(accountNumber)-4:], idempotencyKey, fingerprint).Scan(&beneficiaryID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create beneficiary record"})
		return
	}
	if err := tx.Commit(c.Request.Context()); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save beneficiary record"})
		return
	}

	resolved, err := h.provider.ResolveBankAccount(c.Request.Context(), accountNumber, bankCode)
	if err != nil {
		h.markBeneficiaryFailed(c.Request.Context(), beneficiaryID)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not verify bank account details"})
		return
	}
	if resolved.AccountName == "" {
		h.markBeneficiaryFailed(c.Request.Context(), beneficiaryID)
		c.JSON(http.StatusBadGateway, gin.H{"error": "bank account verification returned no account name"})
		return
	}
	if resolved.AccountNumber != "" && resolved.AccountNumber != accountNumber {
		h.markBeneficiaryFailed(c.Request.Context(), beneficiaryID)
		c.JSON(http.StatusBadGateway, gin.H{"error": "bank account verification returned mismatched details"})
		return
	}
	resolved.AccountNumber = accountNumber
	resolved.BankCode = bankCode

	recipient, err := h.provider.CreateTransferRecipient(c.Request.Context(), resolved)
	if err != nil || recipient.RecipientCode == "" {
		h.markBeneficiaryFailed(c.Request.Context(), beneficiaryID)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not register verified bank recipient"})
		return
	}
	if bankName == "" {
		bankName = "Bank " + bankCode
	}

	var result beneficiaryResponse
	err = h.db.QueryRow(c.Request.Context(), `
		UPDATE beneficiaries
		SET account_name = $2,
		    bank_name = COALESCE(NULLIF($3, ''), bank_name),
		    provider_recipient_code = $4,
		    status = 'verified',
		    updated_at = now()
		WHERE id::text = $1
		RETURNING id::text, bank_code, COALESCE(bank_name, ''),
		          account_number_last4, account_name, status
	`, beneficiaryID, resolved.AccountName, bankName, recipient.RecipientCode).Scan(
		&result.ID, &result.BankCode, &result.BankName,
		&result.AccountNumberLast4, &result.AccountName, &result.Status,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save verified beneficiary"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"beneficiary": result})
}

func (h *BeneficiaryHandler) Delete(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	beneficiaryID := strings.TrimSpace(c.Param("id"))
	if beneficiaryID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "beneficiary ID is required"})
		return
	}
	tx, err := h.db.Begin(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not disable beneficiary"})
		return
	}
	defer func() { _ = tx.Rollback(c.Request.Context()) }()

	tag, err := tx.Exec(c.Request.Context(), `
		UPDATE beneficiaries
		SET status = 'disabled', updated_at = now()
		WHERE id::text = $1 AND user_id::text = $2 AND status <> 'disabled'
	`, beneficiaryID, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not disable beneficiary"})
		return
	}
	if tag.RowsAffected() == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "beneficiary not found"})
		return
	}
	_, err = tx.Exec(c.Request.Context(), `
		UPDATE split_rules
		SET is_active = false, updated_at = now()
		WHERE user_id::text = $1 AND beneficiary_id::text = $2
	`, userID, beneficiaryID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not deactivate beneficiary split rules"})
		return
	}
	if err := tx.Commit(c.Request.Context()); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not disable beneficiary"})
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *BeneficiaryHandler) markBeneficiaryFailed(ctx context.Context, beneficiaryID string) {
	_, _ = h.db.Exec(ctx, `
		UPDATE beneficiaries SET status = 'failed', updated_at = now()
		WHERE id::text = $1 AND status = 'pending'
	`, beneficiaryID)
}
