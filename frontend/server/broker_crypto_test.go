// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"portfolio-copilot/pkg/alpaca"
)

const testKMSKeyName = "projects/test-proj/locations/us-central1/keyRings/portfolio-copilot/cryptoKeys/user-broker-credentials"

// localTestBrokerCipher implements BrokerCipher using in-memory AES-256-GCM with userID AAD
// so handler and HITL unit tests stay hermetic without calling GCP Cloud KMS.
type localTestBrokerCipher struct {
	key []byte
}

func newTestBrokerCipher() BrokerCipher {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return &localTestBrokerCipher{key: key}
}

func (f *localTestBrokerCipher) Encrypt(_ context.Context, userID string, creds alpaca.Credentials) (string, error) {
	pt, err := json.Marshal(creds)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(f.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, pt, []byte(brokerCredAAD(userID)))
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (f *localTestBrokerCipher) Decrypt(_ context.Context, userID, ciphertextB64 string) (alpaca.Credentials, error) {
	raw, err := base64.StdEncoding.DecodeString(ciphertextB64)
	if err != nil {
		return alpaca.Credentials{}, err
	}
	block, err := aes.NewCipher(f.key)
	if err != nil {
		return alpaca.Credentials{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return alpaca.Credentials{}, err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return alpaca.Credentials{}, fmt.Errorf("truncated ciphertext")
	}
	pt, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(brokerCredAAD(userID)))
	if err != nil {
		return alpaca.Credentials{}, err
	}
	var creds alpaca.Credentials
	if err := json.Unmarshal(pt, &creds); err != nil {
		return alpaca.Credentials{}, err
	}
	return creds, nil
}

func TestCloudKMSCipher_KeyNameValidation(t *testing.T) {
	if _, err := newCloudKMSCipherWithClient("invalid/key", "http://127.0.0.1", nil); err == nil {
		t.Fatal("expected invalid key name to be rejected")
	}
	if _, err := newCloudKMSCipherWithClient(testKMSKeyName+"?foo=bar", "http://127.0.0.1", nil); err == nil {
		t.Fatal("expected key name with query params to be rejected")
	}
	if _, err := newCloudKMSCipherWithClient(testKMSKeyName, "http://127.0.0.1", nil); err != nil {
		t.Fatalf("expected valid key name to succeed, got %v", err)
	}
}

func TestCloudKMSCipher_EncryptDecryptRoundTripAndAAD(t *testing.T) {
	// Mock Cloud KMS REST server backed by real AES-256-GCM to verify wire format and AAD enforcement.
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(0xA0 + i)
	}
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)

	kmsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/" + testKMSKeyName + ":encrypt":
			var req struct {
				Plaintext                   string `json:"plaintext"`
				AdditionalAuthenticatedData string `json:"additionalAuthenticatedData"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			pt, _ := base64.StdEncoding.DecodeString(req.Plaintext)
			aad, _ := base64.StdEncoding.DecodeString(req.AdditionalAuthenticatedData)
			nonce := make([]byte, gcm.NonceSize())
			_, _ = io.ReadFull(rand.Reader, nonce)
			sealed := gcm.Seal(nonce, nonce, pt, aad)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"ciphertext": base64.StdEncoding.EncodeToString(sealed),
			})
		case "/v1/" + testKMSKeyName + ":decrypt":
			var req struct {
				Ciphertext                  string `json:"ciphertext"`
				AdditionalAuthenticatedData string `json:"additionalAuthenticatedData"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			raw, _ := base64.StdEncoding.DecodeString(req.Ciphertext)
			aad, _ := base64.StdEncoding.DecodeString(req.AdditionalAuthenticatedData)
			pt, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], aad)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"Decryption failed: invalid AAD"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"plaintext": base64.StdEncoding.EncodeToString(pt),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer kmsSrv.Close()

	c, err := newCloudKMSCipherWithClient(testKMSKeyName, kmsSrv.URL, kmsSrv.Client())
	if err != nil {
		t.Fatalf("newCloudKMSCipherWithClient: %v", err)
	}

	in := alpaca.Credentials{
		APIKeyID:  "PK1234567890ABCD",
		APISecret: "super-secret-paper-token",
	}

	ciphertext, err := c.Encrypt(context.Background(), "user-alice", in)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if strings.Contains(ciphertext, in.APIKeyID) || strings.Contains(ciphertext, in.APISecret) {
		t.Fatal("ciphertext must not contain plaintext credentials")
	}

	out, err := c.Decrypt(context.Background(), "user-alice", ciphertext)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if out != in {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", out, in)
	}

	// Cross-user AAD binding prevents ciphertext replay under another user_id.
	if _, err := c.Decrypt(context.Background(), "user-bob", ciphertext); err == nil {
		t.Fatal("expected decryption under different user_id to fail AAD verification")
	}
}

func TestCloudKMSCipher_UpstreamErrors(t *testing.T) {
	kmsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"message":"Permission cloudkms.cryptoKeyVersions.useToEncrypt denied"}}`))
	}))
	defer kmsSrv.Close()

	c, _ := newCloudKMSCipherWithClient(testKMSKeyName, kmsSrv.URL, kmsSrv.Client())
	if _, err := c.Encrypt(context.Background(), "user-alice", alpaca.Credentials{APIKeyID: "PK123", APISecret: "sec"}); err == nil || !strings.Contains(err.Error(), "status 403") {
		t.Fatalf("expected 403 error, got %v", err)
	}
	if _, err := c.Decrypt(context.Background(), "user-alice", "AAAA"); err == nil || !strings.Contains(err.Error(), "status 403") {
		t.Fatalf("expected 403 error, got %v", err)
	}
}
