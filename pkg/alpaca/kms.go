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

package alpaca

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"google.golang.org/api/option"
	htransport "google.golang.org/api/transport/http"
)

const (
	defaultCloudKMSBaseURL = "https://cloudkms.googleapis.com"
	cloudKMSScope          = "https://www.googleapis.com/auth/cloudkms"
)

var validKMSKeyNameRegex = regexp.MustCompile(`^projects/[a-zA-Z0-9_-]+/locations/[a-zA-Z0-9_-]+/keyRings/[a-zA-Z0-9_-]+/cryptoKeys/[a-zA-Z0-9_-]+$`)

// BrokerCipher encrypts and decrypts per-user Alpaca paper credentials bound to userID.
type BrokerCipher interface {
	Encrypt(ctx context.Context, userID string, creds Credentials) (string, error)
	Decrypt(ctx context.Context, userID, ciphertextB64 string) (Credentials, error)
}

// CloudKMSCipher uses Google Cloud KMS symmetric encryption (:encrypt / :decrypt)
// with userID bound as Additional Authenticated Data (AAD). Key material never leaves KMS.
type CloudKMSCipher struct {
	keyName    string
	baseURL    string
	httpClient *http.Client
}

// ValidateKMSKeyName verifies that keyName matches a regional Cloud KMS cryptoKey resource name.
func ValidateKMSKeyName(keyName string) error {
	if !validKMSKeyNameRegex.MatchString(strings.TrimSpace(keyName)) {
		return fmt.Errorf("invalid BROKER_KMS_KEY_NAME %q: expected projects/<project>/locations/<region>/keyRings/<ring>/cryptoKeys/<key>", keyName)
	}
	return nil
}

// NewCloudKMSCipher creates a CloudKMSCipher authenticated via Application Default Credentials.
func NewCloudKMSCipher(ctx context.Context, keyName string) (*CloudKMSCipher, error) {
	trimmed := strings.TrimSpace(keyName)
	if err := ValidateKMSKeyName(trimmed); err != nil {
		return nil, err
	}
	client, _, err := htransport.NewClient(ctx, option.WithScopes(cloudKMSScope))
	if err != nil {
		return nil, fmt.Errorf("create Cloud KMS HTTP client: %w", err)
	}
	client.Timeout = 15 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &CloudKMSCipher{
		keyName:    trimmed,
		baseURL:    defaultCloudKMSBaseURL,
		httpClient: client,
	}, nil
}

// NewCloudKMSCipherWithClient creates a CloudKMSCipher using an explicit base URL and HTTP client.
func NewCloudKMSCipherWithClient(keyName, baseURL string, client *http.Client) (*CloudKMSCipher, error) {
	trimmed := strings.TrimSpace(keyName)
	if !validKMSKeyNameRegex.MatchString(trimmed) {
		return nil, fmt.Errorf("invalid BROKER_KMS_KEY_NAME %q", keyName)
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultCloudKMSBaseURL
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	cp := *client
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &CloudKMSCipher{
		keyName:    trimmed,
		baseURL:    base,
		httpClient: &cp,
	}, nil
}

// BrokerCredAAD returns the base64-encoded Cloud KMS AAD binding a credential record to userID.
func BrokerCredAAD(userID string) string {
	return base64.StdEncoding.EncodeToString([]byte("portfolio-copilot:broker-creds:v1:" + userID))
}

// Encrypt marshals per-user Alpaca paper credentials, encrypts them with Cloud KMS using
// userID as AAD, and returns the base64-encoded ciphertext ready for Firestore storage.
func (c *CloudKMSCipher) Encrypt(ctx context.Context, userID string, creds Credentials) (string, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return "", fmt.Errorf("user_id is required to bind encrypted credentials")
	}
	clean := Credentials{
		APIKeyID:  strings.TrimSpace(creds.APIKeyID),
		APISecret: strings.TrimSpace(creds.APISecret),
	}
	if clean.APIKeyID == "" || clean.APISecret == "" {
		return "", fmt.Errorf("api_key_id and api_secret are required")
	}

	//nolint:gosec // G117: marshaling transient plaintext strictly for immediate Cloud KMS AEAD encryption.
	plaintext, err := json.Marshal(clean)
	if err != nil {
		return "", fmt.Errorf("marshal broker credentials: %w", err)
	}

	reqBody, err := json.Marshal(struct {
		Plaintext                   string `json:"plaintext"`
		AdditionalAuthenticatedData string `json:"additionalAuthenticatedData"`
	}{
		Plaintext:                   base64.StdEncoding.EncodeToString(plaintext),
		AdditionalAuthenticatedData: BrokerCredAAD(uid),
	})
	if err != nil {
		return "", fmt.Errorf("marshal Cloud KMS encrypt request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/v1/%s:encrypt", c.baseURL, c.keyName)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return "", fmt.Errorf("build Cloud KMS encrypt request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("cloud KMS encrypt request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("read Cloud KMS encrypt response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("cloud KMS encrypt failed (status %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var decoded struct {
		Ciphertext string `json:"ciphertext"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", fmt.Errorf("decode Cloud KMS encrypt response: %w", err)
	}
	if strings.TrimSpace(decoded.Ciphertext) == "" {
		return "", fmt.Errorf("cloud KMS encrypt response missing ciphertext")
	}
	return strings.TrimSpace(decoded.Ciphertext), nil
}

// Decrypt decrypts a base64-encoded Cloud KMS ciphertext stored in Firestore, enforcing
// that the ciphertext was bound to userID as AAD.
func (c *CloudKMSCipher) Decrypt(ctx context.Context, userID, ciphertextB64 string) (Credentials, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return Credentials{}, fmt.Errorf("user_id is required to decrypt credentials")
	}
	ct := strings.TrimSpace(ciphertextB64)
	if ct == "" {
		return Credentials{}, fmt.Errorf("encrypted credentials payload is empty")
	}

	reqBody, err := json.Marshal(struct {
		Ciphertext                  string `json:"ciphertext"`
		AdditionalAuthenticatedData string `json:"additionalAuthenticatedData"`
	}{
		Ciphertext:                  ct,
		AdditionalAuthenticatedData: BrokerCredAAD(uid),
	})
	if err != nil {
		return Credentials{}, fmt.Errorf("marshal Cloud KMS decrypt request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/v1/%s:decrypt", c.baseURL, c.keyName)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return Credentials{}, fmt.Errorf("build Cloud KMS decrypt request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Credentials{}, fmt.Errorf("cloud KMS decrypt request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return Credentials{}, fmt.Errorf("read Cloud KMS decrypt response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Credentials{}, fmt.Errorf("cloud KMS decrypt failed (status %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var decoded struct {
		Plaintext string `json:"plaintext"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return Credentials{}, fmt.Errorf("decode Cloud KMS decrypt response: %w", err)
	}
	plaintext, err := base64.StdEncoding.DecodeString(strings.TrimSpace(decoded.Plaintext))
	if err != nil {
		return Credentials{}, fmt.Errorf("decode Cloud KMS plaintext base64: %w", err)
	}

	var creds Credentials
	if err := json.Unmarshal(plaintext, &creds); err != nil {
		return Credentials{}, fmt.Errorf("unmarshal decrypted broker credentials: %w", err)
	}
	if strings.TrimSpace(creds.APIKeyID) == "" || strings.TrimSpace(creds.APISecret) == "" {
		return Credentials{}, fmt.Errorf("decrypted broker credentials are incomplete")
	}
	return creds, nil
}
