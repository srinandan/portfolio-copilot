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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/alpaca"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/store"
)

var (
	errBrokerNotConnected       = errors.New("alpaca paper API key not connected: connect your paper trading key in Profile (/profile?tab=brokerage) to execute trades")
	errBrokerEncryptionDisabled = errors.New("per-user brokerage credential encryption is not configured on this server")
)

type setAlpacaBrokerRequest struct {
	APIKeyID  string `json:"api_key_id"`
	APISecret string `json:"api_secret"`
}

func (s *Server) brokerEncryptionReady() bool {
	return s.BrokerCipher != nil
}

func shortCallerHash(userID string) string {
	sum := sha256.Sum256([]byte(userID))
	return hex.EncodeToString(sum[:8])
}

func (s *Server) resolveUserAlpacaCredentials(ctx context.Context, userID string) (alpaca.Credentials, error) {
	if !s.brokerEncryptionReady() {
		return alpaca.Credentials{}, errBrokerEncryptionDisabled
	}
	if s.Store == nil {
		return alpaca.Credentials{}, fmt.Errorf("credential store is unavailable")
	}
	callerHash := shortCallerHash(userID)
	rec, err := s.Store.GetBrokerCredentials(ctx, userID)
	if err != nil {
		if store.IsNotFound(err) {
			return alpaca.Credentials{}, errBrokerNotConnected
		}
		slog.WarnContext(ctx, "failed to load caller Alpaca credentials", "caller_hash", callerHash, "error", err)
		return alpaca.Credentials{}, fmt.Errorf("failed to load stored Alpaca paper credentials")
	}
	if rec == nil || strings.TrimSpace(rec.EncryptedPayload) == "" {
		return alpaca.Credentials{}, errBrokerNotConnected
	}
	creds, err := s.BrokerCipher.Decrypt(ctx, userID, rec.EncryptedPayload)
	if err != nil {
		slog.WarnContext(ctx, "failed to decrypt caller Alpaca credentials", "caller_hash", callerHash, "error", err)
		return alpaca.Credentials{}, fmt.Errorf("stored Alpaca paper credentials could not be decrypted; please reconnect your key in Profile (/profile?tab=brokerage)")
	}
	return creds, nil
}

// HandleGetAlpacaBrokerStatus returns non-sensitive connection metadata for the caller's
// optional Alpaca paper account. Raw API keys and secrets are never returned.
func (s *Server) HandleGetAlpacaBrokerStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	caller, statusCode, err := s.resolveRequestUser(c, c.Query("user_id"))
	if err != nil {
		c.JSON(statusCode, gin.H{"error": err.Error()})
		return
	}
	userID := caller.UserID
	status := contracts.BrokerConnectionStatus{
		Connected:            false,
		Provider:             contracts.BrokerProviderAlpacaPaper,
		EncryptionConfigured: s.brokerEncryptionReady(),
	}
	if s.Store == nil {
		c.JSON(http.StatusOK, status)
		return
	}

	rec, err := s.Store.GetBrokerCredentials(c.Request.Context(), userID)
	if err != nil {
		if store.IsNotFound(err) {
			c.JSON(http.StatusOK, status)
			return
		}
		slog.ErrorContext(c.Request.Context(), "failed to read broker connection status", "user_id", userID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load brokerage connection status"})
		return
	}
	if rec == nil || strings.TrimSpace(rec.EncryptedPayload) == "" {
		c.JSON(http.StatusOK, status)
		return
	}

	status.Connected = true
	status.KeyHint = rec.KeyHint
	status.AccountNumber = rec.AccountNumber
	status.AccountStatus = rec.AccountStatus
	if !rec.UpdatedAt.IsZero() {
		status.UpdatedAt = rec.UpdatedAt.UTC().Format(time.RFC3339)
	}
	c.JSON(http.StatusOK, status)
}

// HandleSetAlpacaBrokerCredentials verifies user-supplied Alpaca paper API keys against
// paper-api.alpaca.markets/v2/account, encrypts them with Cloud KMS bound to userID,
// and stores the base64-encoded ciphertext in Firestore.
func (s *Server) HandleSetAlpacaBrokerCredentials(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	caller, statusCode, err := s.resolveRequestUser(c, c.Query("user_id"))
	if err != nil {
		c.JSON(statusCode, gin.H{"error": err.Error()})
		return
	}
	userID := caller.UserID
	if !s.brokerEncryptionReady() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": errBrokerEncryptionDisabled.Error()})
		return
	}
	if s.Store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "credential store is unavailable"})
		return
	}
	if s.Alpaca == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Alpaca paper trading client is unavailable"})
		return
	}

	var req setAlpacaBrokerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	creds := alpaca.Credentials{
		APIKeyID:  strings.TrimSpace(req.APIKeyID),
		APISecret: strings.TrimSpace(req.APISecret),
	}
	if creds.APIKeyID == "" || creds.APISecret == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "api_key_id and api_secret are required"})
		return
	}

	acct, err := s.Alpaca.VerifyCredentials(c.Request.Context(), creds)
	if err != nil {
		slog.WarnContext(c.Request.Context(), "Alpaca paper key verification failed", "user_id", userID, "error", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": "failed to verify Alpaca paper credentials; ensure you are using an active Paper Trading key"})
		return
	}

	encrypted, err := s.BrokerCipher.Encrypt(c.Request.Context(), userID, creds)
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "failed to encrypt Alpaca paper credentials", "user_id", userID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to encrypt brokerage credentials"})
		return
	}

	now := time.Now().UTC()
	rec := &contracts.BrokerCredentialRecord{
		UserID:           userID,
		Provider:         contracts.BrokerProviderAlpacaPaper,
		EncryptedPayload: encrypted,
		KeyHint:          alpaca.MaskAPIKeyID(creds.APIKeyID),
		AccountNumber:    acct.AccountNumber,
		AccountStatus:    acct.Status,
		UpdatedAt:        now,
	}
	if err := s.Store.SetBrokerCredentials(c.Request.Context(), userID, rec); err != nil {
		slog.ErrorContext(c.Request.Context(), "failed to store Alpaca paper credentials", "user_id", userID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save brokerage credentials"})
		return
	}

	slog.InfoContext(c.Request.Context(), "saved verified per-user Alpaca paper credentials",
		"user_id", userID, "key_hint", rec.KeyHint, "account_status", rec.AccountStatus)

	c.JSON(http.StatusOK, contracts.BrokerConnectionStatus{
		Connected:            true,
		Provider:             rec.Provider,
		KeyHint:              rec.KeyHint,
		AccountNumber:        rec.AccountNumber,
		AccountStatus:        rec.AccountStatus,
		UpdatedAt:            now.Format(time.RFC3339),
		EncryptionConfigured: true,
	})
}

// HandleDeleteAlpacaBrokerCredentials removes the caller's stored Alpaca paper credentials.
func (s *Server) HandleDeleteAlpacaBrokerCredentials(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	caller, statusCode, err := s.resolveRequestUser(c, c.Query("user_id"))
	if err != nil {
		c.JSON(statusCode, gin.H{"error": err.Error()})
		return
	}
	userID := caller.UserID
	if s.Store != nil {
		if err := s.Store.DeleteBrokerCredentials(c.Request.Context(), userID); err != nil {
			slog.ErrorContext(c.Request.Context(), "failed to delete Alpaca paper credentials", "user_id", userID, "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to disconnect brokerage account"})
			return
		}
	}
	slog.InfoContext(c.Request.Context(), "disconnected per-user Alpaca paper credentials", "user_id", userID)
	c.JSON(http.StatusOK, contracts.BrokerConnectionStatus{
		Connected:            false,
		Provider:             contracts.BrokerProviderAlpacaPaper,
		EncryptionConfigured: s.brokerEncryptionReady(),
	})
}
