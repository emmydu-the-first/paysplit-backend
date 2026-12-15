package prembly

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/emmydu-the-first/paysplit-backend/internal/providers/verification"
)

func TestVerifyBVNSendsCorrectPayloadAndNormalizesResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/verification/api/bvn/" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("X-API-Key") != "test_sk_example" {
			t.Errorf("missing Prembly API key header")
		}
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if payload["number"] != "12345678901" {
			t.Errorf("BVN payload = %#v", payload)
		}
		if _, exists := payload["number_nin"]; exists {
			t.Error("BVN request must not send the NIN field")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"response_code":"00","reference_id":"ref-bvn-1"}`))
	}))
	defer server.Close()

	client := NewClient("test_sk_example", server.URL, time.Second)
	result, err := client.VerifyIdentity(context.Background(), verification.IdentityBVN, "12345678901")
	if err != nil {
		t.Fatalf("VerifyIdentity() error = %v", err)
	}
	if !result.Verified || result.Reference != "ref-bvn-1" || result.ResponseCode != "00" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestVerifyNINSendsCorrectField(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/verification/api/nin/" {
			t.Errorf("path = %q", r.URL.Path)
		}
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if payload["number_nin"] != "12345678901" {
			t.Errorf("NIN payload = %#v", payload)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"response_code":"00"}`))
	}))
	defer server.Close()

	client := NewClient("test_sk_example", server.URL, time.Second)
	result, err := client.VerifyIdentity(context.Background(), verification.IdentityNIN, "12345678901")
	if err != nil {
		t.Fatalf("VerifyIdentity() error = %v", err)
	}
	if !result.Verified {
		t.Fatalf("expected verified result, got %#v", result)
	}
}

func TestLivenessRequiresNinetyPercentConfidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/verification/api/liveliness_check/" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"response_code":"00","data":{"confidence_in_percentage":89.5}}`))
	}))
	defer server.Close()

	client := NewClient("test_sk_example", server.URL, time.Second)
	result, err := client.CheckLiveness(context.Background(), "base64-selfie")
	if err != nil {
		t.Fatalf("CheckLiveness() error = %v", err)
	}
	if result.Verified {
		t.Fatal("liveness below 90% must not be accepted")
	}
	if result.Confidence != 89.5 {
		t.Fatalf("confidence = %v, want 89.5", result.Confidence)
	}
}

func TestProviderRejectsInvalidIdentifierBeforeRequest(t *testing.T) {
	client := NewClient("test_sk_example", "https://example.invalid", time.Second)
	_, err := client.VerifyIdentity(context.Background(), verification.IdentityBVN, "123")
	if err != ErrInvalidInput {
		t.Fatalf("error = %v, want ErrInvalidInput", err)
	}
}

func TestProviderRequiresAPIKey(t *testing.T) {
	client := NewClient("", "https://example.invalid", time.Second)
	_, err := client.VerifyIdentity(context.Background(), verification.IdentityBVN, "12345678901")
	if err != ErrNotConfigured {
		t.Fatalf("error = %v, want ErrNotConfigured", err)
	}
}

func TestConfiguredRequiresSandboxKey(t *testing.T) {
	if NewClient("", "https://example.invalid", time.Second).Configured() {
		t.Fatal("provider without an API key must not be configured")
	}
	if !NewClient("test_sk_example", "https://example.invalid", time.Second).Configured() {
		t.Fatal("provider with a sandbox API key should be configured")
	}
}

func TestProviderRejectsLiveKey(t *testing.T) {
	client := NewClient("live_secret_key", "https://example.invalid", time.Second)
	if client.Configured() {
		t.Fatal("live Prembly key must not configure sandbox adapter")
	}
	_, err := client.VerifyIdentity(context.Background(), verification.IdentityBVN, "12345678901")
	if err != ErrNotConfigured {
		t.Fatalf("error = %v, want ErrNotConfigured", err)
	}
}

func TestLivenessNormalizesFractionConfidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"response_code":"00","data":{"confidence":0.92}}`))
	}))
	defer server.Close()

	client := NewClient("test_sk_example", server.URL, time.Second)
	result, err := client.CheckLiveness(context.Background(), "base64-selfie")
	if err != nil {
		t.Fatalf("CheckLiveness() error = %v", err)
	}
	if !result.Verified || result.Confidence != 92 {
		t.Fatalf("unexpected confidence result: %#v", result)
	}
}
