package paystack

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/emmydu-the-first/paysplit-backend/internal/providers/payments"
)

var ErrNotConfigured = errors.New("Paystack test secret key is not configured")

type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("Paystack API rejected request (HTTP %d): %s", e.StatusCode, e.Message)
}

func (e *APIError) Definitive() bool {
	return true
}

type Client struct {
	secretKey  string
	baseURL    string
	httpClient *http.Client
}

type envelope struct {
	Status  bool            `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type initializePayInRequest struct {
	Email       string `json:"email"`
	Amount      string `json:"amount"`
	Currency    string `json:"currency,omitempty"`
	Reference   string `json:"reference,omitempty"`
	CallbackURL string `json:"callback_url,omitempty"`
}

type initializePayInResponse struct {
	AuthorizationURL string `json:"authorization_url"`
	AccessCode       string `json:"access_code"`
	Reference        string `json:"reference"`
}

type resolveAccountResponse struct {
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"`
	BankID        int    `json:"bank_id"`
}

type recipientRequest struct {
	Type          string `json:"type"`
	Name          string `json:"name"`
	AccountNumber string `json:"account_number"`
	BankCode      string `json:"bank_code"`
	Currency      string `json:"currency"`
}

type recipientResponse struct {
	RecipientCode string `json:"recipient_code"`
}

type transferRequest struct {
	Source        string `json:"source"`
	Amount        int64  `json:"amount"`
	Recipient     string `json:"recipient"`
	Reference     string `json:"reference"`
	Reason        string `json:"reason,omitempty"`
	Currency      string `json:"currency"`
}

type transferResponse struct {
	Reference    string `json:"reference"`
	TransferCode string `json:"transfer_code"`
	Status       string `json:"status"`
}

type transactionResponse struct {
	Status string `json:"status"`
}

func NewClient(secretKey, baseURL string, timeout time.Duration) *Client {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.paystack.co"
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &Client{
		secretKey: strings.TrimSpace(secretKey),
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Timeout: timeout},
	}
}

func (c *Client) Configured() bool {
	return strings.HasPrefix(c.secretKey, "sk_test_")
}

func (c *Client) InitializePayIn(ctx context.Context, request payments.PayInRequest) (payments.PayInResult, error) {
	if err := c.ensureConfigured(); err != nil {
		return payments.PayInResult{}, err
	}
	if request.AmountKobo <= 0 || strings.TrimSpace(request.Email) == "" {
		return payments.PayInResult{}, errors.New("pay-in email and positive amount are required")
	}
	currency := request.Currency
	if currency == "" {
		currency = "NGN"
	}
	payload := initializePayInRequest{
		Email: strings.TrimSpace(request.Email),
		Amount: fmt.Sprintf("%d", request.AmountKobo),
		Currency: currency,
		Reference: request.Reference,
		CallbackURL: request.CallbackURL,
	}
	var data initializePayInResponse
	if err := c.request(ctx, http.MethodPost, "/transaction/initialize", nil, payload, &data); err != nil {
		return payments.PayInResult{}, err
	}
	return payments.PayInResult{
		AuthorizationURL: data.AuthorizationURL,
		AccessCode: data.AccessCode,
		Reference: data.Reference,
	}, nil
}

func (c *Client) ResolveBankAccount(ctx context.Context, accountNumber, bankCode string) (payments.BankAccount, error) {
	if err := c.ensureConfigured(); err != nil {
		return payments.BankAccount{}, err
	}
	query := url.Values{}
	query.Set("account_number", strings.TrimSpace(accountNumber))
	query.Set("bank_code", strings.TrimSpace(bankCode))
	var data resolveAccountResponse
	if err := c.request(ctx, http.MethodGet, "/bank/resolve", query, nil, &data); err != nil {
		return payments.BankAccount{}, err
	}
	return payments.BankAccount{
		AccountNumber: data.AccountNumber,
		BankCode: bankCode,
		AccountName: data.AccountName,
	}, nil
}

func (c *Client) CreateTransferRecipient(ctx context.Context, account payments.BankAccount) (payments.RecipientResult, error) {
	if err := c.ensureConfigured(); err != nil {
		return payments.RecipientResult{}, err
	}
	if account.AccountNumber == "" || account.BankCode == "" || account.AccountName == "" {
		return payments.RecipientResult{}, errors.New("verified bank account details are required")
	}
	payload := recipientRequest{
		Type: "nuban",
		Name: account.AccountName,
		AccountNumber: account.AccountNumber,
		BankCode: account.BankCode,
		Currency: "NGN",
	}
	var data recipientResponse
	if err := c.request(ctx, http.MethodPost, "/transferrecipient", nil, payload, &data); err != nil {
		return payments.RecipientResult{}, err
	}
	return payments.RecipientResult{RecipientCode: data.RecipientCode}, nil
}

func (c *Client) InitiateTransfer(ctx context.Context, request payments.TransferRequest) (payments.TransferResult, error) {
	if err := c.ensureConfigured(); err != nil {
		return payments.TransferResult{}, err
	}
	if request.AmountKobo <= 0 || request.RecipientCode == "" || request.Reference == "" {
		return payments.TransferResult{}, errors.New("positive amount, recipient code, and reference are required")
	}
	currency := request.Currency
	if currency == "" {
		currency = "NGN"
	}
	payload := transferRequest{
		Source: "balance",
		Amount: request.AmountKobo,
		Recipient: request.RecipientCode,
		Reference: request.Reference,
		Reason: request.Reason,
		Currency: currency,
	}
	var data transferResponse
	if err := c.request(ctx, http.MethodPost, "/transfer", nil, payload, &data); err != nil {
		return payments.TransferResult{}, err
	}
	return payments.TransferResult{
		Reference: data.Reference,
		TransferCode: data.TransferCode,
		Status: data.Status,
	}, nil
}

func (c *Client) VerifyTransfer(ctx context.Context, reference string) (payments.TransferResult, error) {
	if err := c.ensureConfigured(); err != nil {
		return payments.TransferResult{}, err
	}
	var data transferResponse
	path := "/transfer/verify/" + url.PathEscape(reference)
	if err := c.request(ctx, http.MethodGet, path, nil, nil, &data); err != nil {
		return payments.TransferResult{}, err
	}
	return payments.TransferResult{
		Reference: data.Reference,
		TransferCode: data.TransferCode,
		Status: data.Status,
	}, nil
}

func (c *Client) VerifyTransaction(ctx context.Context, reference string) (string, error) {
	if err := c.ensureConfigured(); err != nil {
		return "", err
	}
	var data transactionResponse
	path := "/transaction/verify/" + url.PathEscape(reference)
	if err := c.request(ctx, http.MethodGet, path, nil, nil, &data); err != nil {
		return "", err
	}
	return data.Status, nil
}

func (c *Client) VerifyWebhookSignature(rawBody []byte, signature string) bool {
	if !c.Configured() || signature == "" {
		return false
	}
	provided, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	mac := hmac.New(sha512.New, []byte(c.secretKey))
	_, _ = mac.Write(rawBody)
	expected := mac.Sum(nil)
	return subtle.ConstantTimeCompare(provided, expected) == 1
}

func (c *Client) ensureConfigured() error {
	if !c.Configured() {
		return ErrNotConfigured
	}
	return nil
}

func (c *Client) request(ctx context.Context, method, path string, query url.Values, payload any, output any) error {
	endpoint, err := url.JoinPath(c.baseURL, path)
	if err != nil {
		return fmt.Errorf("build Paystack URL: %w", err)
	}
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("encode Paystack request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return fmt.Errorf("create Paystack request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+c.secretKey)
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	response, err := c.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("call Paystack: %w", err)
	}
	defer response.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read Paystack response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var failed envelope
		_ = json.Unmarshal(responseBody, &failed)
		return &APIError{StatusCode: response.StatusCode, Message: failed.Message}
	}
	var result envelope
	if err := json.Unmarshal(responseBody, &result); err != nil {
		return fmt.Errorf("decode Paystack response: %w", err)
	}
	if !result.Status {
		return &APIError{StatusCode: response.StatusCode, Message: result.Message}
	}
	if output != nil && len(result.Data) > 0 {
		if err := json.Unmarshal(result.Data, output); err != nil {
			return fmt.Errorf("decode Paystack data: %w", err)
		}
	}
	return nil
}
