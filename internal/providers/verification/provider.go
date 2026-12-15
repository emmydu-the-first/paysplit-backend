package verification

import (
	"context"
	"errors"
)

var (
	ErrInvalidIdentityType = errors.New("identity type must be bvn or nin")
	ErrProviderNotConfigured = errors.New("verification provider is not configured")
	ErrInvalidInput = errors.New("invalid identity verification input")
)

type IdentityType string

const (
	IdentityBVN IdentityType = "bvn"
	IdentityNIN IdentityType = "nin"
)

type Result struct {
	Verified       bool
	Reference      string
	ProviderStatus string
	ResponseCode   string
	Confidence     float64
}

type Provider interface {
	Configured() bool
	VerifyIdentity(ctx context.Context, identityType IdentityType, number string) (Result, error)
	CheckLiveness(ctx context.Context, image string) (Result, error)
}
