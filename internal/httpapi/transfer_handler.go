package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/emmydu-the-first/paysplit-backend/internal/kyc"
	"github.com/emmydu-the-first/paysplit-backend/internal/providers/payments"
)

type TransferHandler struct {
	db       *pgxpool.Pool
	provider payments.Provider
	kyc      *kyc.Service
}

type createTransferRequest struct {
	BeneficiaryID string `json:"beneficiary_id" binding:"required"`
	AmountKobo    int64  `json:"amount_kobo" binding:"required"`
	Reason        string `json:"reason"`
}

type transferResponse struct {
	ID            string `json:"id"`
	Reference     string `json:"reference"`
	TransferCode  string `json:"transfer_code,omitempty"`
	BeneficiaryID string `json:"beneficiary_id"`
	AmountKobo    int64  `json:"amount_kobo"`
	Currency      string `json:"currency"`
	Status        string `json:"status"`
}

func NewTransferHandler(db *pgxpool.Pool, provider payments.Provider, kycService *kyc.Service) *TransferHandler {
	return &TransferHandler{db: db, provider: provider, kyc: kycService}
}

func (h *TransferHandler) Create(c *gin.Context) {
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
	var request createTransferRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.AmountKobo <= 0 || strings.TrimSpace(request.BeneficiaryID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "beneficiary_id and positive amount_kobo are required"})
		return
	}
	request.BeneficiaryID = strings.TrimSpace(request.BeneficiaryID)

	kycComplete, err := h.kyc.IsComplete(c.Request.Context(), userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not verify KYC status"})
		return
	}
	if !kycComplete {
		c.JSON(http.StatusForbidden, gin.H{"error": "completed identity and liveness verification are required before disbursement"})
		return
	}

	requestHash := transferRequestHash(request.BeneficiaryID, request.AmountKobo)
	scopedIdempotencyKey := userID + ":" + idempotencyKey
	reference, err := newTransferReference()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not generate transfer reference"})
		return
	}

	tx, err := h.db.Begin(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not start transfer"})
		return
	}
	defer func() { _ = tx.Rollback(c.Request.Context()) }()

	var existing transferResponse
	var existingHash string
	err = tx.QueryRow(c.Request.Context(), `
		SELECT id::text, provider_reference, COALESCE(provider_transfer_code, ''),
		       beneficiary_id::text, amount_kobo, currency, status, request_hash
		FROM transfers
		WHERE user_id::text = $1 AND idempotency_key = $2
		FOR UPDATE
	`, userID, scopedIdempotencyKey).Scan(
		&existing.ID, &existing.Reference, &existing.TransferCode, &existing.BeneficiaryID,
		&existing.AmountKobo, &existing.Currency, &existing.Status, &existingHash,
	)
	if err == nil {
		if existingHash != requestHash {
			c.JSON(http.StatusConflict, gin.H{"error": "Idempotency-Key was already used for a different transfer"})
			return
		}
		if err := tx.Commit(c.Request.Context()); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load existing transfer"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"transfer": existing})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not check existing transfer"})
		return
	}

	var walletID, walletAccountID string
	err = tx.QueryRow(c.Request.Context(), `
		SELECT id::text, ledger_account_id::text
		FROM wallets
		WHERE user_id::text = $1 AND wallet_type = 'main'
		  AND currency = 'NGN' AND status = 'active'
		FOR UPDATE
	`, userID).Scan(&walletID, &walletAccountID)
	if errors.Is(err, pgx.ErrNoRows) {
		c.JSON(http.StatusNotFound, gin.H{"error": "active main wallet was not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load main wallet"})
		return
	}

	var recipientCode string
	err = tx.QueryRow(c.Request.Context(), `
		SELECT provider_recipient_code
		FROM beneficiaries
		WHERE id::text = $1 AND user_id::text = $2 AND status = 'verified'
	`, request.BeneficiaryID, userID).Scan(&recipientCode)
	if errors.Is(err, pgx.ErrNoRows) || recipientCode == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "verified beneficiary was not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load beneficiary"})
		return
	}

	var availableBalance int64
	err = tx.QueryRow(c.Request.Context(), `
		SELECT COALESCE(SUM(
			CASE WHEN entry.direction = 'credit' THEN entry.amount_kobo ELSE -entry.amount_kobo END
		), 0)
		FROM ledger_entries AS entry
		JOIN ledger_transactions AS ledger_tx ON ledger_tx.id = entry.transaction_id
		WHERE entry.account_id::text = $1 AND ledger_tx.status = 'posted'
	`, walletAccountID).Scan(&availableBalance)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not calculate wallet balance"})
		return
	}
	if availableBalance < request.AmountKobo {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "insufficient wallet balance"})
		return
	}

	var clearingAccountID string
	err = tx.QueryRow(c.Request.Context(), `
		SELECT id::text FROM ledger_accounts
		WHERE account_code = 'system:paystack:clearing:NGN'
	`).Scan(&clearingAccountID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "system clearing account is not configured"})
		return
	}

	var transferID string
	err = tx.QueryRow(c.Request.Context(), `
		INSERT INTO transfers
			(user_id, wallet_id, beneficiary_id, provider, provider_reference,
			 amount_kobo, currency, status, idempotency_key, request_hash, initiated_at)
		VALUES ($1::text::uuid, $2::text::uuid, $3::text::uuid, 'paystack', $4,
		        $5, 'NGN', 'queued', $6, $7, now())
		RETURNING id::text
	`, userID, walletID, request.BeneficiaryID, reference,
		request.AmountKobo, scopedIdempotencyKey, requestHash).Scan(&transferID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create transfer record"})
		return
	}

	ledgerReference := "transfer:" + reference
	var ledgerTransactionID string
	err = tx.QueryRow(c.Request.Context(), `
		INSERT INTO ledger_transactions
			(transaction_type, status, currency, reference, description, idempotency_key)
		VALUES ('beneficiary_transfer', 'draft', 'NGN', $1, 'Beneficiary transfer initiated', $1)
		RETURNING id::text
	`, ledgerReference).Scan(&ledgerTransactionID)
	if err != nil {
		returnTransferError(c, "could not reserve wallet funds")
		return
	}
	_, err = tx.Exec(c.Request.Context(), `
		INSERT INTO ledger_entries (transaction_id, account_id, direction, amount_kobo)
		VALUES
			($1::text::uuid, $2::text::uuid, 'debit', $4),
			($1::text::uuid, $3::text::uuid, 'credit', $4)
	`, ledgerTransactionID, walletAccountID, clearingAccountID, request.AmountKobo)
	if err != nil {
		returnTransferError(c, "could not reserve wallet funds")
		return
	}
	_, err = tx.Exec(c.Request.Context(), `
		UPDATE ledger_transactions SET status = 'posted' WHERE id::text = $1
	`, ledgerTransactionID)
	if err != nil {
		returnTransferError(c, "could not reserve wallet funds")
		return
	}
	_, err = tx.Exec(c.Request.Context(), `
		UPDATE transfers
		SET ledger_transaction_id = $2::text::uuid, status = 'pending', updated_at = now()
		WHERE id::text = $1
	`, transferID, ledgerTransactionID)
	if err != nil {
		returnTransferError(c, "could not link transfer ledger transaction")
		return
	}
	if err := tx.Commit(c.Request.Context()); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not reserve wallet funds"})
		return
	}

	providerResult, providerErr := h.provider.InitiateTransfer(c.Request.Context(), payments.TransferRequest{
		AmountKobo: request.AmountKobo,
		RecipientCode: recipientCode,
		Reference: reference,
		Reason: strings.TrimSpace(request.Reason),
		Currency: "NGN",
	})
	if providerErr != nil {
		var definitive payments.DefinitiveError
		if errors.As(providerErr, &definitive) && definitive.Definitive() {
			if err := reverseTransferFunds(c.Request.Context(), h.db, transferID, "failed"); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "provider rejected transfer but wallet reversal requires reconciliation"})
				return
			}
			providerResult.Status = "failed"
		} else {
			providerResult, providerErr = h.provider.VerifyTransfer(c.Request.Context(), reference)
			if providerErr != nil {
				_, _ = h.db.Exec(c.Request.Context(), `
					UPDATE transfers SET failure_reason = 'provider_confirmation_pending', updated_at = now()
					WHERE id::text = $1
				`, transferID)
				c.JSON(http.StatusAccepted, gin.H{"transfer": transferResponse{
					ID: transferID, Reference: reference, BeneficiaryID: request.BeneficiaryID,
					AmountKobo: request.AmountKobo, Currency: "NGN", Status: "pending",
				}, "message": "transfer status is pending provider confirmation"})
				return
			}
		}
	}

	status := normalizeTransferStatus(providerResult.Status)
	if providerResult.Reference != "" && providerResult.Reference != reference {
		status = "pending"
	}
	if (status == "failed" || status == "reversed") && providerErr == nil {
		if err := reverseTransferFunds(c.Request.Context(), h.db, transferID, status); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "transfer failed and wallet reversal requires reconciliation"})
			return
		}
	}
	tag, err := h.db.Exec(c.Request.Context(), `
		UPDATE transfers
		SET provider_transfer_code = NULLIF($2, ''),
		    status = $3,
		    failure_reason = CASE WHEN $3 = 'pending' THEN 'awaiting_provider_confirmation' ELSE NULL END,
		    completed_at = CASE WHEN $3 IN ('successful', 'failed', 'reversed') THEN now() ELSE NULL END,
		    updated_at = now()
		WHERE id::text = $1 AND status NOT IN ('successful', 'failed', 'reversed')
	`, transferID, providerResult.TransferCode, status)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not update transfer status"})
		return
	}
	if tag.RowsAffected() == 0 {
		if err := h.db.QueryRow(c.Request.Context(), `
			SELECT status FROM transfers WHERE id::text = $1
		`, transferID).Scan(&status); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not reload final transfer status"})
			return
		}
	}

	c.JSON(http.StatusCreated, gin.H{"transfer": transferResponse{
		ID: transferID, Reference: reference, TransferCode: providerResult.TransferCode,
		BeneficiaryID: request.BeneficiaryID, AmountKobo: request.AmountKobo,
		Currency: "NGN", Status: status,
	}})
}

func returnTransferError(c *gin.Context, message string) {
	c.JSON(http.StatusInternalServerError, gin.H{"error": message})
}

func transferRequestHash(beneficiaryID string, amountKobo int64) string {
	hash := sha256.Sum256([]byte(beneficiaryID + ":" + strconv.FormatInt(amountKobo, 10)))
	return hex.EncodeToString(hash[:])
}

func newTransferReference() (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return "ps_tr_" + hex.EncodeToString(random), nil
}

func normalizeTransferStatus(providerStatus string) string {
	switch strings.ToLower(strings.TrimSpace(providerStatus)) {
	case "success", "successful":
		return "successful"
	case "failed":
		return "failed"
	case "reversed":
		return "reversed"
	default:
		return "pending"
	}
}

func reverseTransferFunds(ctx context.Context, db *pgxpool.Pool, transferID, finalStatus string) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var reference, walletID, currency, status string
	var amountKobo int64
	err = tx.QueryRow(ctx, `
		SELECT provider_reference, wallet_id::text, currency, status, amount_kobo
		FROM transfers WHERE id::text = $1 FOR UPDATE
	`, transferID).Scan(&reference, &walletID, &currency, &status, &amountKobo)
	if err != nil {
		return err
	}
	if status == "failed" || status == "reversed" {
		if status == "failed" && finalStatus == "reversed" {
			_, err = tx.Exec(ctx, `UPDATE transfers SET status = 'reversed', updated_at = now() WHERE id::text = $1`, transferID)
			if err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}
	if status == "successful" && finalStatus == "failed" {
		return tx.Commit(ctx)
	}

	var walletAccountID, clearingAccountID string
	err = tx.QueryRow(ctx, `
		SELECT ledger_account_id::text FROM wallets WHERE id::text = $1 FOR UPDATE
	`, walletID).Scan(&walletAccountID)
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM ledger_accounts
		WHERE account_code = 'system:paystack:clearing:NGN'
	`).Scan(&clearingAccountID)
	if err != nil {
		return err
	}

	ledgerReference := "transfer-reversal:" + reference
	var ledgerTransactionID string
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger_transactions
			(transaction_type, status, currency, reference, description, idempotency_key)
		VALUES ('transfer_reversal', 'draft', $2, $1, 'Reverse failed beneficiary transfer', $1)
		RETURNING id::text
	`, ledgerReference, currency).Scan(&ledgerTransactionID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO ledger_entries (transaction_id, account_id, direction, amount_kobo)
		VALUES
			($1::text::uuid, $2::text::uuid, 'debit', $4),
			($1::text::uuid, $3::text::uuid, 'credit', $4)
	`, ledgerTransactionID, clearingAccountID, walletAccountID, amountKobo)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE ledger_transactions SET status = 'posted' WHERE id::text = $1
	`, ledgerTransactionID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE transfers
		SET status = $2, failure_reason = 'provider_transfer_failed',
		    completed_at = now(), updated_at = now()
		WHERE id::text = $1
	`, transferID, finalStatus)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}


type transferHistoryItem struct {
	ID            string `json:"id"`
	Reference     string `json:"reference"`
	TransferCode  string `json:"transfer_code,omitempty"`
	BeneficiaryID string `json:"beneficiary_id"`
	AmountKobo    int64  `json:"amount_kobo"`
	Currency      string `json:"currency"`
	Status        string `json:"status"`
	CreatedAt     string `json:"created_at"`
	CompletedAt   string `json:"completed_at,omitempty"`
}

func (h *TransferHandler) List(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	rows, err := h.db.Query(c.Request.Context(), `
		SELECT id::text, provider_reference, COALESCE(provider_transfer_code, ''),
		       beneficiary_id::text, amount_kobo, currency, status,
		       to_char(created_at, 'YYYY-MM-DD"T"HH24:MI:SSOF'),
		       COALESCE(to_char(completed_at, 'YYYY-MM-DD"T"HH24:MI:SSOF'), '')
		FROM transfers
		WHERE user_id::text = $1
		ORDER BY created_at DESC
		LIMIT 100
	`, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not load transfer history"})
		return
	}
	defer rows.Close()

	items := make([]transferHistoryItem, 0)
	for rows.Next() {
		var item transferHistoryItem
		if err := rows.Scan(&item.ID, &item.Reference, &item.TransferCode, &item.BeneficiaryID,
			&item.AmountKobo, &item.Currency, &item.Status, &item.CreatedAt, &item.CompletedAt); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read transfer history"})
			return
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read transfer history"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"transfers": items})
}
