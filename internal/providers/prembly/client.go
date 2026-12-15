package prembly

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/emmydu-the-first/paysplit-backend/internal/providers/verification"
)

var (
	ErrNotConfigured = verification.ErrProviderNotConfigured
	ErrInvalidInput  = verification.ErrInvalidInput
)

var elevenDigits = regexp.MustCompile(`^\d{11}$`)

type Client struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

type apiResponse struct {
	Status       bool    `json:"status"`
	ResponseCode string  `json:"response_code"`
	Message      string  `json:"message"`
	ReferenceID  string  `json:"reference_id"`
	Verification struct {
		Reference string `json:"reference"`
		Status    string `json:"status"`
	} `json:"verification"`
	Data struct {
		Confidence              float64 `json:"confidence"`
		ConfidenceInPercentage  float64 `json:"confidence_in_percentage"`
	} `json:"data"`
}

func NewClient(apiKey, baseURL string, timeout time.Duration) *Client {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.prembly.com"
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{
		apiKey: strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Timeout: timeout},
	}
}

func (c *Client) Configured() bool {
	return strings.HasPrefix(c.apiKey, "test_sk_")
}

func (c *Client) VerifyIdentity(ctx context.Context, identityType verification.IdentityType, number string) (verification.Result, error) {
	if !c.Configured() {
		return verification.Result{}, ErrNotConfigured
	}
	number = strings.TrimSpace(number)
	if !elevenDigits.MatchString(number) {
		return verification.Result{}, ErrInvalidInput
	}

	path := ""
	payload := map[string]string{}
	switch identityType {
	case verification.IdentityBVN:
		path = "/api/v1/verification/api/bvn/"
		payload["number"] = number
	case verification.IdentityNIN:
		path = "/api/v1/verification/api/nin/"
		payload["number_nin"] = number
	default:
		return verification.Result{}, ErrInvalidInput
	}
	return c.post(ctx, path, payload, false)
}

func (c *Client) CheckLiveness(ctx context.Context, image string) (verification.Result, error) {
	if c.apiKey == "" {
		return verification.Result{}, ErrNotConfigured
	}
	image = strings.TrimSpace(image)
	if image == "" {
		return verification.Result{}, ErrInvalidInput
	}
	return c.post(ctx, "/api/v1/verification/api/liveliness_check/", map[string]string{
		"image": image,
	}, true)
}

func (c *Client) post(ctx context.Context, path string, payload any, requireLivenessThreshold bool) (verification.Result, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return verification.Result{}, fmt.Errorf("encode Prembly request: %w", err)
	}
	endpoint, err := url.JoinPath(c.baseURL, path)
	if err != nil {
		return verification.Result{}, fmt.Errorf("build Prembly URL: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return verification.Result{}, fmt.Errorf("create Prembly request: %w", err)
	}
	request.Header.Set("X-API-Key", c.apiKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")

	response, err := c.httpClient.Do(request)
	if err != nil {
		return verification.Result{}, fmt.Errorf("call Prembly: %w", err)
	}
	defer response.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return verification.Result{}, fmt.Errorf("read Prembly response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return verification.Result{}, fmt.Errorf("Prembly returned HTTP %d", response.StatusCode)
	}

	var decoded apiResponse
	if err := json.Unmarshal(responseBody, &decoded); err != nil {
		return verification.Result{}, fmt.Errorf("decode Prembly response: %w", err)
	}
	confidence := decoded.Data.ConfidenceInPercentage
	if confidence == 0 && decoded.Data.Confidence > 0 {
		confidence = decoded.Data.Confidence
		if confidence <= 1 {
			confidence *= 100
		}
	}
	providerStatus := decoded.ResponseCode
	if providerStatus == "" {
		providerStatus = decoded.Verification.Status
	}
	reference := decoded.ReferenceID
	if reference == "" {
		reference = decoded.Verification.Reference
	}

	verified := decoded.Status && decoded.ResponseCode == "00"
	if requireLivenessThreshold && confidence < 90 {
		verified = false
	}
	return verification.Result{
		Verified: verified,
		Reference: reference,
		ProviderStatus: providerStatus,
		ResponseCode: decoded.ResponseCode,
		Confidence: confidence,
	}, nil
}
