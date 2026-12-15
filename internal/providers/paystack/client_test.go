package paystack

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/emmydu-the-first/paysplit-backend/internal/providers/payments"
)

const testSecret = "sk_test_example_secret_key"

func TestInitializePayInUsesKoboAndTestKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/transaction/initialize" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+testSecret {
			t.Error("missing Paystack bearer key")
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if payload["amount"] != "125000" {
			t.Errorf("amount = %#v, want string kobo amount", payload["amount"])
		}
		if payload["currency"] != "NGN" {
			t.Errorf("currency = %#v, want NGN", payload["currency"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"data":{"authorization_url":"https://checkout.example","access_code":"access-1","reference":"pay-ref-1"}}`))
	}))
	defer server.Close()

	client := NewClient(testSecret, server.URL, time.Second)
	result, err := client.InitializePayIn(context.Background(), payments.PayInRequest{
		Email: "customer@example.com", AmountKobo: 125000, Reference: "pay-ref-1",
	})
	if err != nil {
		t.Fatalf("InitializePayIn() error = %v", err)
	}
	if result.AuthorizationURL != "https://checkout.example" || result.Reference != "pay-ref-1" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestResolveBankAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bank/resolve" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.URL.Query().Get("account_number") != "1000000001" || r.URL.Query().Get("bank_code") != "057" {
			t.Errorf("query = %v", r.URL.Query())
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"data":{"account_number":"1000000001","account_name":"TEST USER","bank_id":1}}`))
	}))
	defer server.Close()

	client := NewClient(testSecret, server.URL, time.Second)
	account, err := client.ResolveBankAccount(context.Background(), "1000000001", "057")
	if err != nil {
		t.Fatalf("ResolveBankAccount() error = %v", err)
	}
	if account.AccountName != "TEST USER" || account.BankCode != "057" {
		t.Fatalf("unexpected account: %#v", account)
	}
}

func TestCreateRecipientAndInitiateTransfer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/transferrecipient":
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode recipient request: %v", err)
			}
			if payload["type"] != "nuban" || payload["bank_code"] != "057" {
				t.Errorf("recipient payload = %#v", payload)
			}
			_, _ = w.Write([]byte(`{"status":true,"data":{"recipient_code":"RCP_test"}}`))
		case "/transfer":
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode transfer request: %v", err)
			}
			if payload["amount"] != float64(50000) || payload["recipient"] != "RCP_test" {
				t.Errorf("transfer payload = %#v", payload)
			}
			_, _ = w.Write([]byte(`{"status":true,"data":{"reference":"transfer-ref-123","transfer_code":"TRF_test","status":"success"}}`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := NewClient(testSecret, server.URL, time.Second)
	recipient, err := client.CreateTransferRecipient(context.Background(), payments.BankAccount{
		AccountNumber: "1000000001", BankCode: "057", AccountName: "TEST USER",
	})
	if err != nil {
		t.Fatalf("CreateTransferRecipient() error = %v", err)
	}
	if recipient.RecipientCode != "RCP_test" {
		t.Fatalf("recipient code = %q", recipient.RecipientCode)
	}

	transfer, err := client.InitiateTransfer(context.Background(), payments.TransferRequest{
		AmountKobo: 50000, RecipientCode: recipient.RecipientCode, Reference: "transfer-ref-123",
	})
	if err != nil {
		t.Fatalf("InitiateTransfer() error = %v", err)
	}
	if transfer.Status != "success" || transfer.TransferCode != "TRF_test" {
		t.Fatalf("unexpected transfer: %#v", transfer)
	}
}

func TestWebhookSignatureVerification(t *testing.T) {
	client := NewClient(testSecret, "", time.Second)
	body := []byte(`{"event":"charge.success"}`)
	mac := hmac.New(sha512.New, []byte(testSecret))
	_, _ = mac.Write(body)
	signature := hex.EncodeToString(mac.Sum(nil))

	if !client.VerifyWebhookSignature(body, signature) {
		t.Fatal("expected valid webhook signature")
	}
	if client.VerifyWebhookSignature(body, "bad-signature") {
		t.Fatal("invalid webhook signature must be rejected")
	}
}

func TestClientRefusesLiveKeys(t *testing.T) {
	client := NewClient("sk_live_do_not_use", "https://example.invalid", time.Second)
	if client.Configured() {
		t.Fatal("live key must not configure the assessment payment adapter")
	}
	_, err := client.InitializePayIn(context.Background(), payments.PayInRequest{
		Email: "customer@example.com", AmountKobo: 10000,
	})
	if err != ErrNotConfigured {
		t.Fatalf("error = %v, want ErrNotConfigured", err)
	}
}
