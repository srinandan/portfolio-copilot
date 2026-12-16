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
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/alpaca"
	"portfolio-copilot/pkg/contracts"
)

func newTestBrokerRouter(srv *Server, userID string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(callerIdentityContextKey, CallerIdentity{
			UserID:        userID,
			Email:         userID + "@example.com",
			Authenticated: true,
		})
		c.Next()
	})
	r.GET("/api/broker/alpaca", srv.HandleGetAlpacaBrokerStatus)
	r.PUT("/api/broker/alpaca", RequireJSONContentTypeMiddleware(), srv.HandleSetAlpacaBrokerCredentials)
	r.DELETE("/api/broker/alpaca", srv.HandleDeleteAlpacaBrokerCredentials)
	return r
}

func TestAlpacaBrokerEndpoints_Lifecycle(t *testing.T) {
	ms := newMockStore()
	fakeExec := &fakeAlpacaExecutor{}
	srv := &Server{
		Store:        ms,
		Alpaca:       fakeExec,
		BrokerCipher: newTestBrokerCipher(),
	}
	r := newTestBrokerRouter(srv, "user_alice")

	// 1. Initial GET shows not connected and never returns secrets.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/broker/alpaca", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", w.Code)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	var st contracts.BrokerConnectionStatus
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	if st.Connected || !st.EncryptionConfigured {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	// 2. PUT verifies against Alpaca paper API, encrypts, stores, and returns masked status only.
	putBody := `{"api_key_id":"PKALICE12345678","api_secret":"top-secret-alice-key"}`
	req := httptest.NewRequest(http.MethodPut, "/api/broker/alpaca", bytes.NewBufferString(putBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "top-secret-alice-key") || strings.Contains(w.Body.String(), "PKALICE12345678") {
		t.Fatalf("PUT response leaked raw credentials: %s", w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode PUT: %v", err)
	}
	if !st.Connected || st.KeyHint != "PK••••5678" || st.AccountNumber != "PA3X9999" {
		t.Fatalf("unexpected PUT status: %+v", st)
	}

	// Stored Firestore record must be encrypted and decryptable only for user_alice.
	rec := ms.brokerCreds["user_alice"]
	if rec == nil || strings.Contains(rec.EncryptedPayload, "top-secret-alice-key") {
		t.Fatalf("stored record missing or unencrypted: %+v", rec)
	}
	creds, err := srv.resolveUserAlpacaCredentials(req.Context(), "user_alice")
	if err != nil || creds.APIKeyID != "PKALICE12345678" || creds.APISecret != "top-secret-alice-key" {
		t.Fatalf("resolveUserAlpacaCredentials failed: creds=%+v err=%v", creds, err)
	}

	// 3. Another user cannot see Alice's connection.
	rBob := newTestBrokerRouter(srv, "user_bob")
	w = httptest.NewRecorder()
	rBob.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/broker/alpaca", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode Bob GET: %v", err)
	}
	if st.Connected {
		t.Fatalf("expected user_bob not connected, got %+v", st)
	}

	// 4. DELETE disconnects Alice's credentials.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/broker/alpaca", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d, want 200", w.Code)
	}
	if _, exists := ms.brokerCreds["user_alice"]; exists {
		t.Fatal("expected user_alice credentials deleted from store")
	}
}

func TestAlpacaBrokerEndpoints_ErrorPaths(t *testing.T) {
	t.Run("rejects invalid or live key before storing", func(t *testing.T) {
		ms := newMockStore()
		fakeExec := &fakeAlpacaExecutor{verifyErr: errors.New("Alpaca paper API rejected these credentials (status 401)")}
		srv := &Server{Store: ms, Alpaca: fakeExec, BrokerCipher: newTestBrokerCipher()}
		r := newTestBrokerRouter(srv, "user_alice")

		req := httptest.NewRequest(http.MethodPut, "/api/broker/alpaca", bytes.NewBufferString(`{"api_key_id":"AKLIVE000000","api_secret":"live-secret"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "status 401") {
			t.Fatalf("expected sanitized broker verification error, got %s", w.Body.String())
		}
		if len(ms.brokerCreds) != 0 {
			t.Fatal("invalid credentials must not be persisted")
		}
	})

	t.Run("fails closed with 503 when server encryption key is not configured", func(t *testing.T) {
		ms := newMockStore()
		srv := &Server{Store: ms, Alpaca: &fakeAlpacaExecutor{}}
		r := newTestBrokerRouter(srv, "user_alice")

		req := httptest.NewRequest(http.MethodPut, "/api/broker/alpaca", bytes.NewBufferString(`{"api_key_id":"PK123456","api_secret":"sec"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("empty api_key_id or api_secret returns 400", func(t *testing.T) {
		ms := newMockStore()
		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec, BrokerCipher: newTestBrokerCipher()}
		r := newTestBrokerRouter(srv, "user_alice")

		req := httptest.NewRequest(http.MethodPut, "/api/broker/alpaca", bytes.NewBufferString(`{"api_key_id":"PK123","api_secret":""}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
		if len(fakeExec.verifyCalls) != 0 {
			t.Fatal("expected VerifyCredentials not called for blank secret")
		}
	})

	t.Run("cross-user ciphertext replay fails decryption cleanly", func(t *testing.T) {
		ms := newMockStore()
		seedUserBrokerCreds(ms, "user_alice", "PKALICE1234", "alice-secret")
		// Simulate an attacker copying Alice's ciphertext into Bob's document.
		ms.brokerCreds["user_bob"] = &contracts.BrokerCredentialRecord{
			UserID:           "user_bob",
			Provider:         contracts.BrokerProviderAlpacaPaper,
			EncryptedPayload: ms.brokerCreds["user_alice"].EncryptedPayload,
		}
		srv := &Server{Store: ms, Alpaca: &fakeAlpacaExecutor{}, BrokerCipher: newTestBrokerCipher()}
		if _, err := srv.resolveUserAlpacaCredentials(t.Context(), "user_bob"); err == nil {
			t.Fatal("expected cross-user ciphertext replay to fail AAD check")
		}
	})

	_ = alpaca.Credentials{}
}
