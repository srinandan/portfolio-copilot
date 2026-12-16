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

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
)

type stubVerifier struct {
	tokens map[string]CallerPrincipal
}

func (s stubVerifier) VerifyAccessToken(_ context.Context, token string) (CallerPrincipal, error) {
	p, ok := s.tokens[token]
	if !ok {
		return CallerPrincipal{}, errors.New("invalid token")
	}
	return p, nil
}

func TestGoogleUserInfoVerifier_CachesAndValidates(t *testing.T) {
	var calls atomic.Int32
	fakeGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if err := r.ParseForm(); err != nil || r.PostForm.Get("access_token") != "good-token" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sub":"107691503500061507151","email":"User@Example.com","email_verified":"true","scope":"openid https://www.googleapis.com/auth/userinfo.email","expires_in":"3600"}`))
	}))
	defer fakeGoogle.Close()

	v := NewGoogleUserInfoVerifier(fakeGoogle.Client())
	v.tokenInfoURL = fakeGoogle.URL
	v.ttl = time.Minute

	p1, err := v.VerifyAccessToken(context.Background(), "good-token")
	if err != nil {
		t.Fatalf("first verify failed: %v", err)
	}
	if p1.Sub != "107691503500061507151" || p1.Email != "user@example.com" {
		t.Fatalf("unexpected principal: %+v", p1)
	}
	// Second call should hit cache.
	p2, err := v.VerifyAccessToken(context.Background(), "good-token")
	if err != nil || p2 != p1 {
		t.Fatalf("cached verify failed: %+v, err=%v", p2, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 upstream tokeninfo call (cached), got %d", calls.Load())
	}

	if _, err := v.VerifyAccessToken(context.Background(), "bad-token"); err == nil {
		t.Fatal("expected error for invalid bearer token")
	}
}

func TestServer_EnforceOBOAuth(t *testing.T) {
	fakeStore := newFakeReadStore()
	fakeStore.holdings["107691503500061507151"] = &contracts.HoldingsSnapshot{
		UserID:    "107691503500061507151",
		Positions: []contracts.Position{{Ticker: "VTI", Quantity: 10}},
	}
	fakeStore.holdings["seed_sa_001"] = &contracts.HoldingsSnapshot{
		UserID:    "seed_sa_001",
		Positions: []contracts.Position{{Ticker: "SECRET", Quantity: 99}},
	}

	verifier := stubVerifier{
		tokens: map[string]CallerPrincipal{
			"user-a-token": {Sub: "107691503500061507151", Email: "user-a@example.com"},
		},
	}

	callSnapshot := func(h http.Handler, authHeader, requestedUID string) *httptest.ResponseRecorder {
		args := map[string]any{}
		if requestedUID != "" {
			args["user_id"] = requestedUID
		}
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "get_portfolio_snapshot",
				"arguments": args,
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	srv := New(Dependencies{
		Store:                   fakeStore,
		EnforceOBOAuth:          true,
		AllowHeadlessIAMCallers: true,
		TokenVerifier:           verifier,
	})
	h := srv.Handler()

	t.Run("allows caller reading own data and defaults omitted user_id to caller sub", func(t *testing.T) {
		w := callSnapshot(h, "Bearer user-a-token", "")
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "VTI") || strings.Contains(w.Body.String(), "SECRET") {
			t.Fatalf("unexpected body: %s", w.Body.String())
		}
	})

	t.Run("denies cross-tenant user_id spoofing with valid 3LO token", func(t *testing.T) {
		w := callSnapshot(h, "Bearer user-a-token", "seed_sa_001")
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 JSON-RPC tool error", w.Code)
		}
		if !strings.Contains(w.Body.String(), "access denied") || strings.Contains(w.Body.String(), "SECRET") {
			t.Fatalf("expected access denied tool error, got: %s", w.Body.String())
		}
	})

	t.Run("rejects invalid 3LO bearer token with 401", func(t *testing.T) {
		w := callSnapshot(h, "Bearer bogus-token", "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("fails closed with 401 when AllowHeadlessIAMCallers is true but ReviewerScopeSecret is missing", func(t *testing.T) {
		w := callSnapshot(h, "", "107691503500061507151")
		if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "VTI") {
			t.Fatalf("expected headless call without ReviewerScopeSecret to fail closed with 401, status=%d body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("GoogleOIDCVerifier fails closed when audience is empty", func(t *testing.T) {
		v := NewGoogleOIDCVerifier("")
		if _, err := v.VerifyCallerIDToken(context.Background(), "fake.jwt.token"); err == nil || !strings.Contains(err.Error(), "MCP_OIDC_AUDIENCE") {
			t.Fatalf("expected empty-audience fail-closed error, got %v", err)
		}
	})

	t.Run("rejects missing bearer token with 401 when AllowHeadlessIAMCallers is false", func(t *testing.T) {
		strict := New(Dependencies{
			Store:                   fakeStore,
			EnforceOBOAuth:          true,
			AllowHeadlessIAMCallers: false,
			TokenVerifier:           verifier,
		})
		w := callSnapshot(strict.Handler(), "", "107691503500061507151")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

type stubHeadlessVerifier struct {
	subjects map[string]string
}

func (s stubHeadlessVerifier) VerifyCallerIDToken(_ context.Context, rawToken string) (string, error) {
	sub, ok := s.subjects[rawToken]
	if !ok {
		return "", errors.New("invalid OIDC token")
	}
	return sub, nil
}

func TestServer_HeadlessReviewerScopeAndCallerAllowlist(t *testing.T) {
	now := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	secret := []byte("super-secret-reviewer-hmac-key-for-tests")
	fakeStore := newFakeReadStore()
	fakeStore.holdings["user_a"] = &contracts.HoldingsSnapshot{
		UserID:    "user_a",
		Positions: []contracts.Position{{Ticker: "VTI", Quantity: 10}},
	}
	fakeStore.holdings["user_b"] = &contracts.HoldingsSnapshot{
		UserID:    "user_b",
		Positions: []contracts.Position{{Ticker: "SECRET_B", Quantity: 99}},
	}

	srv := New(Dependencies{
		Store:                   fakeStore,
		Now:                     func() time.Time { return now },
		EnforceOBOAuth:          true,
		AllowHeadlessIAMCallers: true,
		TokenVerifier:           stubVerifier{},
		ReviewerScopeSecret:     secret,
		AllowedHeadlessSubjects: []string{"reviewer-agent@system.id.goog"},
		HeadlessVerifier: stubHeadlessVerifier{
			subjects: map[string]string{
				"reviewer-oidc": "reviewer-agent@system.id.goog",
				"copilot-oidc":  "copilot-agent@system.id.goog",
			},
		},
	})
	h := srv.Handler()

	userAToken, err := MintScopeToken(secret, "user_a", "act-test-1", ReviewerAllowedTools, 0, now)
	if err != nil {
		t.Fatalf("MintScopeToken: %v", err)
	}
	expiredToken, err := MintScopeToken(secret, "user_a", "act-test-1", ReviewerAllowedTools, time.Minute, now.Add(-10*time.Minute))
	if err != nil {
		t.Fatalf("MintScopeToken expired: %v", err)
	}

	callTool := func(serverlessAuth, headerScope, argScope, requestedUID string) *httptest.ResponseRecorder {
		args := map[string]any{}
		if requestedUID != "" {
			args["user_id"] = requestedUID
		}
		if argScope != "" {
			args["scope_token"] = argScope
		}
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "get_portfolio_snapshot",
				"arguments": args,
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		if serverlessAuth != "" {
			req.Header.Set("X-Serverless-Authorization", serverlessAuth)
		}
		if headerScope != "" {
			req.Header.Set(ReviewerScopeTokenHeader, headerScope)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	t.Run("allows header scope_token for scoped user and rejects argument fallback with 401", func(t *testing.T) {
		wArg := callTool("Bearer reviewer-oidc", "", userAToken, "user_a")
		if wArg.Code != http.StatusUnauthorized || strings.Contains(wArg.Body.String(), "VTI") {
			t.Fatalf("expected argument scope_token fallback to be rejected with 401, status=%d body=%s", wArg.Code, wArg.Body.String())
		}
		wHdr := callTool("Bearer reviewer-oidc", userAToken, "", "user_a")
		if wHdr.Code != http.StatusOK || !strings.Contains(wHdr.Body.String(), "VTI") || strings.Contains(wHdr.Body.String(), "SECRET_B") {
			t.Fatalf("unexpected response: status=%d body=%s", wHdr.Code, wHdr.Body.String())
		}
	})

	t.Run("allows header scope_token and blocks cross-tenant read even if prompt-injected", func(t *testing.T) {
		w := callTool("Bearer reviewer-oidc", userAToken, "", "user_b")
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 JSON-RPC tool error; body=%s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "access denied") || strings.Contains(w.Body.String(), "SECRET_B") {
			t.Fatalf("expected access denied without leaking user_b data, got: %s", w.Body.String())
		}
	})

	t.Run("rejects missing or tampered or expired scope_token with 401", func(t *testing.T) {
		for _, tok := range []string{"", userAToken + "x", expiredToken, "not-a-token"} {
			w := callTool("Bearer reviewer-oidc", tok, "", "user_a")
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("token %q: status = %d, want 401; body=%s", tok, w.Code, w.Body.String())
			}
		}
	})

	t.Run("rejects missing X-Serverless-Authorization with 401 and non-allowlisted caller with 403", func(t *testing.T) {
		wMissing := callTool("", userAToken, "", "user_a")
		if wMissing.Code != http.StatusUnauthorized {
			t.Fatalf("missing serverless auth status = %d, want 401", wMissing.Code)
		}
		wCopilot := callTool("Bearer copilot-oidc", userAToken, "", "user_a")
		if wCopilot.Code != http.StatusForbidden {
			t.Fatalf("non-allowlisted caller status = %d, want 403; body=%s", wCopilot.Code, wCopilot.Body.String())
		}
	})

	t.Run("tool spec remains under Agent Registry 10KB cap", func(t *testing.T) {
		raw, err := json.Marshal(srv.ToolSpec())
		if err != nil {
			t.Fatalf("marshal ToolSpec: %v", err)
		}
		if len(raw) >= MaxAgentRegistrySpecBytes {
			t.Fatalf("ToolSpec size = %d bytes, exceeds cap %d", len(raw), MaxAgentRegistrySpecBytes)
		}
	})
}
