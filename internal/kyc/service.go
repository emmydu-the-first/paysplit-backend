package kyc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/emmydu-the-first/paysplit-backend/internal/providers/verification"
)

var ErrConsentRequired = errors.New("user consent is required for KYC verification")

type Verification struct {
	ID             string  `json:"id"`
	Type           string  `json:"type"`
	Status         string  `json:"status"`
	Provider       string  `json:"provider"`
	ProviderStatus string  `json:"provider_status,omitempty"`
	Confidence     float64 `json:"confidence,omitempty"`
}

type Status struct {
	IdentityVerified bool `json:"identity_verified"`
	LivenessVerified bool `json:"liveness_verified"`
	Complete         bool `json:"complete"`
}

type Service struct {
	db       *pgxpool.Pool
	provider verification.Provider
}

func NewService(db *pgxpool.Pool, provider verification.Provider) *Service {
	return &Service{db: db, provider: provider}
}

func (s *Service) VerifyIdentity(ctx context.Context, userID string, identityType verification.IdentityType, number string, consent bool) (Verification, error) {
	if !consent {
		return Verification{}, ErrConsentRequired
	}
	if s.provider == nil || !s.provider.Configured() {
		return Verification{}, verification.ErrProviderNotConfigured
	}
	if identityType != verification.IdentityBVN && identityType != verification.IdentityNIN {
		return Verification{}, verification.ErrInvalidIdentityType
	}
	record, err := s.createRecord(ctx, userID, string(identityType))
	if err != nil {
		return Verification{}, err
	}

	result, providerErr := s.provider.VerifyIdentity(ctx, identityType, number)
	if providerErr != nil {
		_ = s.markFailed(ctx, record.ID, "provider_request_failed")
		return Verification{}, providerErr
	}
	status := "rejected"
	failureReason := "identity_not_verified"
	if result.Verified {
		status = "verified"
		failureReason = ""
	}
	if err := s.finishRecord(ctx, record.ID, status, result, failureReason); err != nil {
		return Verification{}, err
	}
	record.Status = status
	record.ProviderStatus = result.ProviderStatus
	return record, nil
}

func (s *Service) CheckLiveness(ctx context.Context, userID, image string, consent bool) (Verification, error) {
	if !consent {
		return Verification{}, ErrConsentRequired
	}
	if s.provider == nil {
		return Verification{}, verification.ErrProviderNotConfigured
	}
	record, err := s.createRecord(ctx, userID, "liveness")
	if err != nil {
		return Verification{}, err
	}

	result, providerErr := s.provider.CheckLiveness(ctx, image)
	if providerErr != nil {
		_ = s.markFailed(ctx, record.ID, "provider_request_failed")
		return Verification{}, providerErr
	}
	status := "rejected"
	failureReason := "liveness_threshold_not_met"
	if result.Verified {
		status = "verified"
		failureReason = ""
	}
	if err := s.finishRecord(ctx, record.ID, status, result, failureReason); err != nil {
		return Verification{}, err
	}
	record.Status = status
	record.ProviderStatus = result.ProviderStatus
	record.Confidence = result.Confidence
	return record, nil
}

func (s *Service) GetStatus(ctx context.Context, userID string) (Status, error) {
	var status Status
	err := s.db.QueryRow(ctx, `
		SELECT
			COALESCE(bool_or(status = 'verified' AND verification_type IN ('bvn', 'nin')), false),
			COALESCE(bool_or(status = 'verified' AND verification_type = 'liveness'), false)
		FROM kyc_verifications
		WHERE user_id::text = $1
	`, userID).Scan(&status.IdentityVerified, &status.LivenessVerified)
	if err != nil {
		return Status{}, fmt.Errorf("load KYC status: %w", err)
	}
	status.Complete = status.IdentityVerified && status.LivenessVerified
	return status, nil
}

func (s *Service) IsComplete(ctx context.Context, userID string) (bool, error) {
	status, err := s.GetStatus(ctx, userID)
	if err != nil {
		return false, err
	}
	return status.Complete, nil
}

func (s *Service) createRecord(ctx context.Context, userID, verificationType string) (Verification, error) {
	var record Verification
	err := s.db.QueryRow(ctx, `
		INSERT INTO kyc_verifications
			(user_id, provider, verification_type, status, consent_obtained, consent_recorded_at, submitted_at)
		VALUES ($1::text::uuid, 'prembly', $2, 'processing', true, now(), now())
		RETURNING id::text, verification_type, status, provider
	`, userID, verificationType).Scan(&record.ID, &record.Type, &record.Status, &record.Provider)
	if err != nil {
		return Verification{}, fmt.Errorf("create KYC record: %w", err)
	}
	return record, nil
}

func (s *Service) finishRecord(ctx context.Context, recordID, status string, result verification.Result, failureReason string) error {
	var verifiedAt any
	if status == "verified" {
		verifiedAt = time.Now()
	}
	_, err := s.db.Exec(ctx, `
		UPDATE kyc_verifications
		SET status = $2,
		    provider_reference = NULLIF($3, ''),
		    provider_status = NULLIF($4, ''),
		    failure_reason = NULLIF($5, ''),
		    verified_at = $6,
		    updated_at = now()
		WHERE id::text = $1
	`, recordID, status, result.Reference, result.ProviderStatus, failureReason, verifiedAt)
	if err != nil {
		return fmt.Errorf("update KYC record: %w", err)
	}
	return nil
}

func (s *Service) markFailed(ctx context.Context, recordID, reason string) error {
	_, err := s.db.Exec(ctx, `
		UPDATE kyc_verifications
		SET status = 'failed', failure_reason = $2, updated_at = now()
		WHERE id::text = $1
	`, recordID, reason)
	if err != nil {
		return fmt.Errorf("mark KYC record failed: %w", err)
	}
	return nil
}
