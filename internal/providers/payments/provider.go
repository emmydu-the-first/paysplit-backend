package payments

import "context"

type PayInRequest struct {
	Email       string
	AmountKobo  int64
	Currency    string
	Reference   string
	CallbackURL string
}

type PayInResult struct {
	AuthorizationURL string
	AccessCode       string
	Reference        string
}

type BankAccount struct {
	AccountNumber string
	BankCode      string
	AccountName   string
}

type RecipientResult struct {
	RecipientCode string
}

type TransferRequest struct {
	AmountKobo    int64
	RecipientCode string
	Reference     string
	Reason        string
	Currency      string
}

type TransferResult struct {
	Reference    string
	TransferCode string
	Status       string
}

type Provider interface {
	Configured() bool
	InitializePayIn(ctx context.Context, request PayInRequest) (PayInResult, error)
	ResolveBankAccount(ctx context.Context, accountNumber, bankCode string) (BankAccount, error)
	CreateTransferRecipient(ctx context.Context, account BankAccount) (RecipientResult, error)
	InitiateTransfer(ctx context.Context, request TransferRequest) (TransferResult, error)
	VerifyTransfer(ctx context.Context, reference string) (TransferResult, error)
	VerifyTransaction(ctx context.Context, reference string) (string, error)
	VerifyWebhookSignature(rawBody []byte, signature string) bool
}

type DefinitiveError interface {
	error
	Definitive() bool
}
