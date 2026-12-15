package httpapi

import "testing"

func TestNormalizeTransferStatus(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{input: "success", want: "successful"},
		{input: "successful", want: "successful"},
		{input: "failed", want: "failed"},
		{input: "reversed", want: "reversed"},
		{input: "otp", want: "pending"},
		{input: "pending", want: "pending"},
		{input: "unknown", want: "pending"},
	}
	for _, test := range tests {
		if got := normalizeTransferStatus(test.input); got != test.want {
			t.Errorf("normalizeTransferStatus(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestTransferRequestHashIsDeterministicAndAmountSensitive(t *testing.T) {
	first := transferRequestHash("beneficiary-1", 10000)
	if first != transferRequestHash("beneficiary-1", 10000) {
		t.Fatal("same transfer request should produce the same hash")
	}
	if first == transferRequestHash("beneficiary-1", 20000) {
		t.Fatal("different amount must produce a different request hash")
	}
}
