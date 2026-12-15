package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/emmydu-the-first/paysplit-backend/internal/providers/payments"
)

type PaystackWebhookHandler struct {
	db       *pgxpool.Pool
	provider payments.Provider
}

type paystackWebhookData struct {
	ID        int64  `json:"id"`
	Reference string `json:"reference"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
	Status       string `json:"status"`
	TransferCode string `json:"transfer_code"`
}

type paystackWebhookEvent struct {
	Event string             `json:"event"`
	Data  paystackWebhookData `json:"data"`
}

type normalizedWebhookPayload struct {
	Event     string `json:"event"`
	DataID    int64  `json:"data_id,omitempty"`
	Reference string `json:"reference,omitempty"`
	Amount    int64  `json:"amount,omitempty"`
	Currency  string `json:"currency,omitempty"`
}

func NewPaystackWebhookHandler(db *pgxpool.Pool, provider payments.Provider) *PaystackWebhookHandler {
	return &PaystackWebhookHandler{db: db, provider: provider}
}

func (h *PaystackWebhookHandler) Handle(c *gin.Context) {
	if h.db == nil || h.provider == nil || !h.provider.Configured() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Paystack webhook is not configured"})
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 2*1024*1024+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "could not read webhook body"})
		return
	}
	if len(rawBody) > 2*1024*1024 {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "webhook payload exceeds 2 MB"})
		return
	}
	if !h.provider.VerifyWebhookSignature(rawBody, c.GetHeader("x-paystack-signature")) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid webhook signature"})
		return
	}

	var event paystackWebhookEvent
	if err := json.Unmarshal(rawBody, &event); err != nil || strings.TrimSpace(event.Event) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid Paystack event payload"})
		return
	}
	providerEventID := event.Event + ":" + event.Data.Reference
	if event.Data.ID > 0 {
		providerEventID = fmt.Sprintf("%s:%d", event.Event, event.Data.ID)
	}
	if strings.HasSuffix(providerEventID, ":") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "webhook event has no stable identifier"})
		return
	}

	safePayload, _ := json.Marshal(normalizedWebhookPayload{
		Event: event.Event,
		DataID: event.Data.ID,
		Reference: event.Data.Reference,
		Amount: event.Data.Amount,
		Currency: event.Data.Currency,
	})
	eventID, duplicate, err := h.beginEvent(c.Request.Context(), providerEventID, event.Event, safePayload)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not record webhook event"})
		return
	}
	if duplicate {
		c.JSON(http.StatusOK, gin.H{"status": "duplicate"})
		return
	}

	status, processErr := h.processEvent(c.Request.Context(), event)
	if processErr != nil {
		_, _ = h.db.Exec(c.Request.Context(), `
			UPDATE webhook_events
			SET processing_status = 'failed', processing_started_at = NULL, last_error = $2
			WHERE id::text = $1
		`, eventID, "event_processing_failed")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "webhook event processing failed"})
		return
	}
	_, err = h.db.Exec(c.Request.Context(), `
		UPDATE webhook_events
		SET processing_status = $2, processing_started_at = NULL, processed_at = now(), last_error = NULL
		WHERE id::text = $1
	`, eventID, status)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not finalize webhook event"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": status})
}

func (h *PaystackWebhookHandler) beginEvent(ctx context.Context, providerEventID, eventType string, payload []byte) (string, bool, error) {
	var eventID string
	err := h.db.QueryRow(ctx, `
		INSERT INTO webhook_events
			(provider, provider_event_id, event_type, payload, signature_valid, processing_status, attempts, processing_started_at)
		VALUES ('paystack', $1, $2, $3::jsonb, true, 'processing', 1, now())
		ON CONFLICT (provider, provider_event_id) DO UPDATE
		SET processing_status = 'processing',
		    attempts = webhook_events.attempts + 1,
		    processing_started_at = now(),
		    last_error = NULL
		WHERE webhook_events.processing_status IN ('received', 'failed')
		   OR (webhook_events.processing_status = 'processing'
		       AND webhook_events.processing_started_at < now() - interval '5 minutes')
		RETURNING id::text
	`, providerEventID, eventType, string(payload)).Scan(&eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", true, nil
	}
	if err != nil {
		return "", false, err
	}
	return eventID, false, nil
}

func (h *PaystackWebhookHandler) processEvent(ctx context.Context, event paystackWebhookEvent) (string, error) {
	switch event.Event {
	case "charge.success":
		if err := h.processSuccessfulPayIn(ctx, event.Data); err != nil {
			return "", err
		}
		return "processed", nil
	case "charge.failed":
		if err := h.processFailedPayIn(ctx, event.Data.Reference); err != nil {
			return "", err
		}
		return "processed", nil
	case "transfer.success":
		if err := h.processTransferEvent(ctx, event.Data, "successful"); err != nil {
			return "", err
		}
		return "processed", nil
	case "transfer.failed":
		if err := h.processTransferEvent(ctx, event.Data, "failed"); err != nil {
			return "", err
		}
		return "processed", nil
	case "transfer.reversed":
		if err := h.processTransferEvent(ctx, event.Data, "reversed"); err != nil {
			return "", err
		}
		return "processed", nil
	default:
		return "ignored", nil
	}
}

func (h *PaystackWebhookHandler) processSuccessfulPayIn(ctx context.Context, data paystackWebhookData) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var payInID, userID, walletID, currency, status string
	var amountKobo int64
	err = tx.QueryRow(ctx, `
		SELECT id::text, user_id::text, wallet_id::text, amount_kobo, currency, status
		FROM payins
		WHERE provider = 'paystack' AND provider_reference = $1
		FOR UPDATE
	`, data.Reference).Scan(&payInID, &userID, &walletID, &amountKobo, &currency, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}
	if status == "successful" {
		return tx.Commit(ctx)
	}
	if status != "pending" && status != "processing" && status != "failed" {
		return tx.Commit(ctx)
	}
	if amountKobo != data.Amount || currency != strings.ToUpper(data.Currency) || currency != "NGN" {
		return fmt.Errorf("Paystack pay-in amount or currency mismatch")
	}

	var walletAccountID, clearingAccountID string
	err = tx.QueryRow(ctx, `
		SELECT ledger_account_id::text FROM wallets
		WHERE id::text = $1 AND status = 'active'
		FOR UPDATE
	`, walletID).Scan(&walletAccountID)
	if err != nil {
		return fmt.Errorf("load wallet ledger account: %w", err)
	}
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM ledger_accounts
		WHERE account_code = 'system:paystack:clearing:NGN'
	`).Scan(&clearingAccountID)
	if err != nil {
		return fmt.Errorf("load Paystack clearing account: %w", err)
	}

	var ledgerTransactionID string
	ledgerReference := "payin:" + data.Reference
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger_transactions
			(transaction_type, status, currency, reference, description, idempotency_key)
		VALUES ('salary_payin', 'draft', $2, $1, 'Salary pay-in received', $1)
		RETURNING id::text
	`, ledgerReference, currency).Scan(&ledgerTransactionID)
	if err != nil {
		return fmt.Errorf("create pay-in ledger transaction: %w", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO ledger_entries (transaction_id, account_id, direction, amount_kobo)
		VALUES
			($1::text::uuid, $2::text::uuid, 'debit', $4),
			($1::text::uuid, $3::text::uuid, 'credit', $4)
	`, ledgerTransactionID, clearingAccountID, walletAccountID, amountKobo)
	if err != nil {
		return fmt.Errorf("create pay-in ledger entries: %w", err)
	}
	_, err = tx.Exec(ctx, `
		UPDATE ledger_transactions SET status = 'posted' WHERE id::text = $1
	`, ledgerTransactionID)
	if err != nil {
		return fmt.Errorf("post pay-in ledger transaction: %w", err)
	}
	_, err = tx.Exec(ctx, `
		UPDATE payins SET status = 'successful', received_at = now(), updated_at = now()
		WHERE id::text = $1
	`, payInID)
	if err != nil {
		return fmt.Errorf("mark pay-in successful: %w", err)
	}
	return tx.Commit(ctx)
}

func (h *PaystackWebhookHandler) processFailedPayIn(ctx context.Context, reference string) error {
	_, err := h.db.Exec(ctx, `
		UPDATE payins
		SET status = 'failed', updated_at = now()
		WHERE provider = 'paystack'
		  AND provider_reference = $1
		  AND status IN ('pending', 'processing')
	`, reference)
	return err
}

func (h *PaystackWebhookHandler) processTransferEvent(ctx context.Context, data paystackWebhookData, finalStatus string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var transferID, walletID, currency, currentStatus string
	var amountKobo int64
	err = tx.QueryRow(ctx, `
		SELECT id::text, wallet_id::text, currency, status, amount_kobo
		FROM transfers
		WHERE provider = 'paystack' AND provider_reference = $1
		FOR UPDATE
	`, data.Reference).Scan(&transferID, &walletID, &currency, &currentStatus, &amountKobo)
	if errors.Is(err, pgx.ErrNoRows) {
		return tx.Commit(ctx)
	}
	if err != nil {
		return err
	}

	if amountKobo != data.Amount || currency != strings.ToUpper(data.Currency) {
		return fmt.Errorf("Paystack transfer amount or currency mismatch")
	}

	if finalStatus == "successful" {
		if currentStatus == "failed" || currentStatus == "reversed" {
			return tx.Commit(ctx)
		}
		_, err = tx.Exec(ctx, `
			UPDATE transfers
			SET status = 'successful',
			    provider_transfer_code = COALESCE(NULLIF($2, ''), provider_transfer_code),
			    completed_at = now(), failure_reason = NULL, updated_at = now()
			WHERE id::text = $1
		`, transferID, data.TransferCode)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}

	if currentStatus == "reversed" {
		return tx.Commit(ctx)
	}
	if currentStatus == "failed" {
		if finalStatus == "reversed" {
			_, err = tx.Exec(ctx, `
				UPDATE transfers SET status = $2, updated_at = now()
				WHERE id::text = $1
			`, transferID, finalStatus)
			if err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}

	var walletAccountID, clearingAccountID string
	err = tx.QueryRow(ctx, `
		SELECT ledger_account_id::text FROM wallets
		WHERE id::text = $1 FOR UPDATE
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

	ledgerReference := "transfer-reversal:" + data.Reference
	var reversalID string
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger_transactions
			(transaction_type, status, currency, reference, description, idempotency_key)
		VALUES ('transfer_reversal', 'draft', $2, $1, 'Reverse failed beneficiary transfer', $1)
		RETURNING id::text
	`, ledgerReference, currency).Scan(&reversalID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO ledger_entries (transaction_id, account_id, direction, amount_kobo)
		VALUES
			($1::text::uuid, $2::text::uuid, 'debit', $4),
			($1::text::uuid, $3::text::uuid, 'credit', $4)
	`, reversalID, clearingAccountID, walletAccountID, amountKobo)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE ledger_transactions SET status = 'posted' WHERE id::text = $1
	`, reversalID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE transfers
		SET status = $2,
		    provider_transfer_code = COALESCE(NULLIF($3, ''), provider_transfer_code),
		    failure_reason = 'provider_transfer_failed',
		    completed_at = now(), updated_at = now()
		WHERE id::text = $1
	`, transferID, finalStatus, data.TransferCode)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
