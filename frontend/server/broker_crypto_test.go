package main

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"portfolio-copilot/pkg/alpaca"
)

func testBrokerEncryptionKey() []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return key
}

func TestParseBrokerEncryptionKey(t *testing.T) {
	rawKey := testBrokerEncryptionKey()
	hexKey := hex.EncodeToString(rawKey)
	b64Key := base64.StdEncoding.EncodeToString(rawKey)

	cases := []struct {
		name    string
		input   string
		wantLen int
		wantErr bool
	}{
		{"empty returns nil", "", 0, false},
		{"64-char hex", hexKey, 32, false},
		{"base64 32 bytes", b64Key, 32, false},
		{"too short fails", "abcd", 0, true},
		{"non-key text fails", strings.Repeat("x", 32), 0, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseBrokerEncryptionKey(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != tc.wantLen {
				t.Fatalf("got len %d, want %d", len(got), tc.wantLen)
			}
		})
	}
}

func TestEncryptDecryptBrokerCredentials(t *testing.T) {
	key := testBrokerEncryptionKey()
	in := alpaca.Credentials{
		APIKeyID:  "PK1234567890ABCD",
		APISecret: "super-secret-paper-token",
	}

	enc1, err := encryptBrokerCredentials(key, "user-alice", in)
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}
	enc2, err := encryptBrokerCredentials(key, "user-alice", in)
	if err != nil {
		t.Fatalf("second encrypt failed: %v", err)
	}
	if enc1 == enc2 {
		t.Fatal("expected unique random nonces across encryptions")
	}
	if strings.Contains(enc1, in.APIKeyID) || strings.Contains(enc1, in.APISecret) {
		t.Fatal("ciphertext must not contain plaintext credentials")
	}

	out, err := decryptBrokerCredentials(key, "user-alice", enc1)
	if err != nil {
		t.Fatalf("decrypt failed: %v", err)
	}
	if out != in {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", out, in)
	}

	// Cross-user AAD binding prevents ciphertext replay under another user_id.
	if _, err := decryptBrokerCredentials(key, "user-bob", enc1); err == nil {
		t.Fatal("expected decryption under different user_id to fail AAD verification")
	}

	// Wrong encryption key must fail.
	wrongKey := make([]byte, 32)
	if _, err := decryptBrokerCredentials(wrongKey, "user-alice", enc1); err == nil {
		t.Fatal("expected decryption with wrong key to fail")
	}
}
