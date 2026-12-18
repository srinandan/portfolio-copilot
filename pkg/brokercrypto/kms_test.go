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

package brokercrypto

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const sampleKMSKeyName = "projects/example-proj/locations/us-central1/keyRings/portfolio-copilot/cryptoKeys/user-broker-credentials"

func TestNewCloudKMSCipherWithClient_ValidationAndDefaults(t *testing.T) {
	t.Run("rejects malformed key names and non-allowlisted base URLs", func(t *testing.T) {
		badURLs := []string{
			"http://cloudkms.googleapis.com",
			"https://evil.example.com",
			"https://user:pass@cloudkms.googleapis.com",
			"https://cloudkms.googleapis.com/extra",
			"https://cloudkms.googleapis.com?foo=bar",
			"https://cloudkms.googleapis.com#frag",
			"ftp://127.0.0.1:8080",
			"https://169.254.169.254",
			"://not-a-url",
		}
		for _, raw := range badURLs {
			if _, err := NewCloudKMSCipherWithClient(sampleKMSKeyName, raw, nil); err == nil {
				t.Errorf("NewCloudKMSCipherWithClient(baseURL=%q) = nil error, want rejection", raw)
			}
		}
		if _, err := NewCloudKMSCipherWithClient("bad/key", "", nil); err == nil {
			t.Error("expected malformed key name to be rejected")
		}
	})

	t.Run("accepts Cloud KMS HTTPS and loopback URLs and clamps zero timeout", func(t *testing.T) {
		goodURLs := []string{
			"",
			"https://cloudkms.googleapis.com",
			"https://cloudkms.googleapis.com/",
			"http://127.0.0.1:18080",
			"http://localhost:18080",
			"https://[::1]:18080",
		}
		for _, raw := range goodURLs {
			c, err := NewCloudKMSCipherWithClient(sampleKMSKeyName, raw, &http.Client{Timeout: 0})
			if err != nil {
				t.Errorf("NewCloudKMSCipherWithClient(baseURL=%q) err = %v, want nil", raw, err)
				continue
			}
			if c.httpClient.Timeout != defaultCloudKMSTimeout {
				t.Errorf("baseURL=%q timeout = %v, want %v", raw, c.httpClient.Timeout, defaultCloudKMSTimeout)
			}
		}
	})
}

func TestCloudKMSCipher_RedirectsAndSanitizedErrors(t *testing.T) {
	t.Run("refuses HTTP redirects on encrypt and decrypt", func(t *testing.T) {
		targetHit := false
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHit = true
			_, _ = w.Write([]byte(`{"ciphertext":"x","plaintext":"e30="}`))
		}))
		defer target.Close()

		redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
		}))
		defer redir.Close()

		c, err := NewCloudKMSCipherWithClient(sampleKMSKeyName, redir.URL, redir.Client())
		if err != nil {
			t.Fatalf("NewCloudKMSCipherWithClient: %v", err)
		}
		if _, err := c.Encrypt(context.Background(), "user_alice", Credentials{APIKeyID: "PK1", APISecret: "SEC1"}); err == nil {
			t.Fatal("expected Encrypt redirect to fail")
		}
		if _, err := c.Decrypt(context.Background(), "user_alice", "AAAA"); err == nil {
			t.Fatal("expected Decrypt redirect to fail")
		}
		if targetHit {
			t.Fatal("CloudKMSCipher must not follow HTTP redirects")
		}
	})

	t.Run("extracts only RPC error status without leaking raw upstream body", func(t *testing.T) {
		const secretDetail = "projects/123456/secret-internal-principal@example.iam.gserviceaccount.com"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			if strings.HasSuffix(r.URL.Path, ":encrypt") {
				_, _ = w.Write([]byte(`{"error":{"code":403,"status":"PERMISSION_DENIED","message":"` + secretDetail + `"}}`))
				return
			}
			_, _ = w.Write([]byte("raw upstream proxy failure " + secretDetail + strings.Repeat("x", 1024)))
		}))
		defer srv.Close()

		c, err := NewCloudKMSCipherWithClient(sampleKMSKeyName, srv.URL, srv.Client())
		if err != nil {
			t.Fatalf("NewCloudKMSCipherWithClient: %v", err)
		}
		_, encErr := c.Encrypt(context.Background(), "user_alice", Credentials{APIKeyID: "PK1", APISecret: "SEC1"})
		if encErr == nil || !strings.Contains(encErr.Error(), "status 403, code PERMISSION_DENIED") {
			t.Fatalf("Encrypt err = %v, want status 403, code PERMISSION_DENIED", encErr)
		}
		if strings.Contains(encErr.Error(), secretDetail) {
			t.Fatalf("Encrypt err leaked raw upstream detail: %v", encErr)
		}

		_, decErr := c.Decrypt(context.Background(), "user_alice", "AAAA")
		if decErr == nil || decErr.Error() != "cloud KMS decrypt failed (status 403)" {
			t.Fatalf("Decrypt err = %v, want status-only error", decErr)
		}
	})
}
