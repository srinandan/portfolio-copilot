package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"portfolio-copilot/pkg/alpaca"
)

const brokerCredKeyVersion = 1

// parseBrokerEncryptionKey decodes USER_CREDENTIALS_ENCRYPTION_KEY into a 32-byte AES-256 key.
// Accepts 64-character hex (matching setup_secrets.sh) or standard/raw base64 encoding of 32 bytes.
func parseBrokerEncryptionKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if len(trimmed) == 64 {
		if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if decoded, err := enc.DecodeString(trimmed); err == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}
	return nil, fmt.Errorf("USER_CREDENTIALS_ENCRYPTION_KEY must be a 32-byte key encoded as 64 hex chars or base64")
}

func brokerCredAAD(userID string) []byte {
	return []byte("portfolio-copilot:broker-creds:v1:" + userID)
}

// encryptBrokerCredentials encrypts per-user Alpaca paper credentials with AES-256-GCM
// using userID as Additional Authenticated Data so ciphertext is bound to a single tenant.
func encryptBrokerCredentials(key []byte, userID string, creds alpaca.Credentials) (string, error) {
	if len(key) != 32 {
		return "", fmt.Errorf("invalid encryption key length: want 32 bytes, got %d", len(key))
	}
	if strings.TrimSpace(userID) == "" {
		return "", fmt.Errorf("user_id is required to bind encrypted credentials")
	}
	clean := alpaca.Credentials{
		APIKeyID:  strings.TrimSpace(creds.APIKeyID),
		APISecret: strings.TrimSpace(creds.APISecret),
	}
	if clean.APIKeyID == "" || clean.APISecret == "" {
		return "", fmt.Errorf("api_key_id and api_secret are required")
	}

	plaintext, err := json.Marshal(clean)
	if err != nil {
		return "", fmt.Errorf("marshal broker credentials: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("init AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("init AES-GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}

	sealed := gcm.Seal(nonce, nonce, plaintext, brokerCredAAD(userID))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// decryptBrokerCredentials decrypts and authenticates per-user Alpaca paper credentials.
// Decryption fails if the ciphertext was tampered with or belongs to a different userID.
func decryptBrokerCredentials(key []byte, userID, encoded string) (alpaca.Credentials, error) {
	if len(key) != 32 {
		return alpaca.Credentials{}, fmt.Errorf("invalid encryption key length: want 32 bytes, got %d", len(key))
	}
	if strings.TrimSpace(userID) == "" {
		return alpaca.Credentials{}, fmt.Errorf("user_id is required to decrypt credentials")
	}

	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return alpaca.Credentials{}, fmt.Errorf("decode encrypted broker credentials: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return alpaca.Credentials{}, fmt.Errorf("init AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return alpaca.Credentials{}, fmt.Errorf("init AES-GCM: %w", err)
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return alpaca.Credentials{}, fmt.Errorf("encrypted broker credentials payload is truncated")
	}

	nonce := raw[:gcm.NonceSize()]
	ciphertext := raw[gcm.NonceSize():]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, brokerCredAAD(userID))
	if err != nil {
		return alpaca.Credentials{}, fmt.Errorf("decrypt broker credentials: %w", err)
	}

	var creds alpaca.Credentials
	if err := json.Unmarshal(plaintext, &creds); err != nil {
		return alpaca.Credentials{}, fmt.Errorf("unmarshal decrypted broker credentials: %w", err)
	}
	if strings.TrimSpace(creds.APIKeyID) == "" || strings.TrimSpace(creds.APISecret) == "" {
		return alpaca.Credentials{}, fmt.Errorf("decrypted broker credentials are incomplete")
	}
	return creds, nil
}
