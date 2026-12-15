package encryption

import (
	"encoding/base64"
	"testing"
)

func testCipher(t *testing.T) *Cipher {
	t.Helper()
	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	cipher, err := NewFromBase64(key)
	if err != nil {
		t.Fatalf("NewFromBase64() error = %v", err)
	}
	return cipher
}

func TestEncryptDecrypt(t *testing.T) {
	cipher := testCipher(t)
	encrypted, err := cipher.Encrypt("1000000001")
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}
	if encrypted == "1000000001" {
		t.Fatal("encrypted value must not expose plaintext")
	}
	decrypted, err := cipher.Decrypt(encrypted)
	if err != nil {
		t.Fatalf("Decrypt() error = %v", err)
	}
	if decrypted != "1000000001" {
		t.Fatalf("decrypted = %q, want original account number", decrypted)
	}
}

func TestFingerprintIsStableAndKeyed(t *testing.T) {
	first := testCipher(t)
	second := testCipher(t)
	if first.Fingerprint("057:1000000001") != second.Fingerprint("057:1000000001") {
		t.Fatal("same key and input should produce the same fingerprint")
	}
	other, err := NewFromBase64(base64.StdEncoding.EncodeToString([]byte("abcdef0123456789abcdef0123456789")))
	if err != nil {
		t.Fatalf("NewFromBase64() error = %v", err)
	}
	if first.Fingerprint("057:1000000001") == other.Fingerprint("057:1000000001") {
		t.Fatal("different keys must produce different fingerprints")
	}
}

func TestRejectsInvalidKeyLength(t *testing.T) {
	_, err := NewFromBase64(base64.StdEncoding.EncodeToString([]byte("short")))
	if err == nil {
		t.Fatal("expected invalid key length to fail")
	}
}
