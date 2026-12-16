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
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"google.golang.org/api/idtoken"
	"portfolio-copilot/pkg/contracts"
)

func TestIAPIdentityMiddlewareAndTenantIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("RequireIAP fails closed with 401 when IAP headers are absent", func(t *testing.T) {
		srv := &Server{Store: newMockStore(), RequireIAP: true}
		r := gin.New()
		api := r.Group("/api", IAPIdentityMiddleware(true, ""))
		api.GET("/holdings", srv.HandleGetHoldings)

		req := httptest.NewRequest(http.MethodGet, "/api/holdings?user_id=demo_user", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("IAP caller identity overrides client-supplied user_id and isolates tenants", func(t *testing.T) {
		ms := newMockStore()
		ms.holdings["seed_sa_001"] = &contracts.HoldingsSnapshot{
			UserID:        "seed_sa_001",
			TotalValueUSD: ptrFloat64(999999),
			CashUSD:       ptrFloat64(50000),
			Positions:     []contracts.Position{{Ticker: "SECRET", Quantity: 100}},
		}
		ms.holdings["107691503500061507151"] = &contracts.HoldingsSnapshot{
			UserID:        "107691503500061507151",
			TotalValueUSD: ptrFloat64(42000),
			CashUSD:       ptrFloat64(2000),
			Positions:     []contracts.Position{{Ticker: "VTI", Quantity: 100}},
		}

		stubTestIAPJWT(t, testIAPAudience, map[string]testIAPUser{
			"jwt-user-a": {sub: "accounts.google.com:107691503500061507151", email: "user-a@example.com"},
			"jwt-user-b": {sub: "accounts.google.com:200000000000000000002", email: "user-b@example.com"},
		})

		srv := &Server{Store: ms, RequireIAP: true, IAPJWTAudience: testIAPAudience}
		r := gin.New()
		api := r.Group("/api", IAPIdentityMiddleware(true, testIAPAudience))
		api.GET("/holdings", srv.HandleGetHoldings)

		// Even when caller explicitly asks for ?user_id=seed_sa_001, IAP sub takes precedence.
		req := httptest.NewRequest(http.MethodGet, "/api/holdings?user_id=seed_sa_001", nil)
		req.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-a")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var got contracts.HoldingsSnapshot
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got.UserID != "107691503500061507151" || len(got.Positions) != 1 || got.Positions[0].Ticker != "VTI" {
			t.Fatalf("got holdings = %+v, want caller's VTI holdings only", got)
		}

		// A second IAP user with no stored data receives an honest empty state (zero leakage).
		req2 := httptest.NewRequest(http.MethodGet, "/api/holdings?user_id=107691503500061507151", nil)
		req2.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-b")
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)

		if w2.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w2.Code, w2.Body.String())
		}
		var got2 contracts.HoldingsSnapshot
		if err := json.Unmarshal(w2.Body.Bytes(), &got2); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got2.UserID != "200000000000000000002" || len(got2.Positions) != 0 || (got2.TotalValueUSD != nil && *got2.TotalValueUSD != 0) {
			t.Fatalf("expected honest empty holdings for new IAP user, got %+v", got2)
		}
	})

	t.Run("cryptographic IAP JWT validation rejects invalid assertions when IAP_JWT_AUDIENCE is set", func(t *testing.T) {
		orig := validateIAPJWT
		defer func() { validateIAPJWT = orig }()
		validateIAPJWT = func(ctx context.Context, jwtToken, audience string) (*idtoken.Payload, error) {
			if audience != "/projects/123/global/backendServices/456" {
				return nil, errors.New("invalid audience")
			}
			switch jwtToken {
			case "good.jwt.token":
				return &idtoken.Payload{
					Issuer:  expectedIAPIssuer,
					Subject: "999888777",
					Claims:  map[string]any{"email": "verified@example.com"},
				}, nil
			case "accounts.issuer.jwt":
				return &idtoken.Payload{
					Issuer:  "https://accounts.google.com",
					Subject: "999888777",
					Claims:  map[string]any{"email": "verified@example.com"},
				}, nil
			case "empty.issuer.jwt":
				return &idtoken.Payload{
					Subject: "999888777",
					Claims:  map[string]any{"email": "verified@example.com"},
				}, nil
			default:
				return nil, errors.New("invalid signature")
			}
		}

		srv := &Server{Store: newMockStore(), RequireIAP: true, IAPJWTAudience: "/projects/123/global/backendServices/456"}
		r := gin.New()
		api := r.Group("/api", IAPIdentityMiddleware(true, srv.IAPJWTAudience))
		api.GET("/me", srv.HandleGetMe)

		// Invalid JWT -> 401
		badReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		badReq.Header.Set("X-Goog-IAP-JWT-Assertion", "bad.jwt.token")
		wBad := httptest.NewRecorder()
		r.ServeHTTP(wBad, badReq)
		if wBad.Code != http.StatusUnauthorized {
			t.Fatalf("invalid JWT status = %d, want 401", wBad.Code)
		}

		// Non-IAP issuer (e.g. Google OIDC token with https://accounts.google.com) -> 401
		wrongIssReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		wrongIssReq.Header.Set("X-Goog-IAP-JWT-Assertion", "accounts.issuer.jwt")
		wWrongIss := httptest.NewRecorder()
		r.ServeHTTP(wWrongIss, wrongIssReq)
		if wWrongIss.Code != http.StatusUnauthorized {
			t.Fatalf("non-IAP issuer JWT status = %d, want 401", wWrongIss.Code)
		}

		// Missing issuer -> 401
		emptyIssReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		emptyIssReq.Header.Set("X-Goog-IAP-JWT-Assertion", "empty.issuer.jwt")
		wEmptyIss := httptest.NewRecorder()
		r.ServeHTTP(wEmptyIss, emptyIssReq)
		if wEmptyIss.Code != http.StatusUnauthorized {
			t.Fatalf("empty issuer JWT status = %d, want 401", wEmptyIss.Code)
		}

		// Raw X-Goog-Authenticated-User-ID without JWT fails closed when IAP_JWT_AUDIENCE is configured
		rawOnlyReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		rawOnlyReq.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:spoofed-user")
		rawOnlyReq.Header.Set("X-Goog-Authenticated-User-Email", "accounts.google.com:spoofed@example.com")
		wRaw := httptest.NewRecorder()
		r.ServeHTTP(wRaw, rawOnlyReq)
		if wRaw.Code != http.StatusUnauthorized {
			t.Fatalf("raw header without JWT status = %d, want 401", wRaw.Code)
		}

		// Valid JWT -> 200 with verified sub & email
		goodReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		goodReq.Header.Set("X-Goog-IAP-JWT-Assertion", "good.jwt.token")
		wGood := httptest.NewRecorder()
		r.ServeHTTP(wGood, goodReq)
		if wGood.Code != http.StatusOK {
			t.Fatalf("valid JWT status = %d, want 200; body=%s", wGood.Code, wGood.Body.String())
		}
		var me UserIdentity
		if err := json.Unmarshal(wGood.Body.Bytes(), &me); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if me.UserID != "999888777" || me.Email != "verified@example.com" || me.FirstName != "Verified" {
			t.Fatalf("got /api/me = %+v", me)
		}
	})

	t.Run("HITL resume blocks cross-tenant action approval", func(t *testing.T) {
		ms := newMockStore()
		ms.proposedActions["act-user-a"] = &contracts.ProposedAction{
			ActionID:  "act-user-a",
			UserID:    "1111111111",
			SessionID: "sess-a",
			Type:      contracts.ActionTypeTrade,
			Ticker:    "VTI",
			Side:      contracts.ActionSideBuy,
			Quantity:  5,
			OrderType: contracts.OrderTypeMarket,
			Status:    contracts.ActionStatusPendingApproval,
		}
		stubTestIAPJWT(t, testIAPAudience, map[string]testIAPUser{
			"jwt-attacker": {sub: "accounts.google.com:2222222222", email: "attacker@example.com"},
		})
		srv := &Server{Store: ms, RequireIAP: true, IAPJWTAudience: testIAPAudience}
		r := gin.New()
		api := r.Group("/api", IAPIdentityMiddleware(true, testIAPAudience))
		api.POST("/plan/resume", func(c *gin.Context) {
			var req PlanRequest
			if err := c.ShouldBindJSON(&req); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			srv.HandlePlanResumeA2A(c, req)
		})

		body := `{"user_id":"1111111111","interrupt_id":"act-user-a","payload":{"decision":"approve"}}`
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-attacker")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if !strings.Contains(w.Body.String(), errProposedActionNotFound) || strings.Contains(w.Body.String(), "does not belong") {
			t.Fatalf("expected uniform not-found SSE error, got: %s", w.Body.String())
		}
		if ms.proposedActions["act-user-a"].Status != contracts.ActionStatusPendingApproval {
			t.Fatalf("action status mutated by non-owner: %s", ms.proposedActions["act-user-a"].Status)
		}
	})
}

func TestCallerIdentity_IAPAssertionAndContext(t *testing.T) {
	gin.SetMode(gin.TestMode)

	orig := validateIAPJWT
	defer func() { validateIAPJWT = orig }()
	const testAud = "/projects/123456/locations/us-central1/services/portfolio-copilot-frontend"
	validateIAPJWT = func(_ context.Context, jwtToken, audience string) (*idtoken.Payload, error) {
		if audience != testAud {
			return nil, errors.New("unexpected audience")
		}
		if jwtToken == "verified.iap.jwt" {
			return &idtoken.Payload{
				Issuer:  expectedIAPIssuer,
				Subject: "accounts.google.com:101010101010101010101",
				Claims:  map[string]any{"email": "alice@example.com"},
			}, nil
		}
		if jwtToken == "wrong-issuer.iap.jwt" {
			return &idtoken.Payload{
				Issuer:  "https://accounts.google.com",
				Subject: "accounts.google.com:101010101010101010101",
				Claims:  map[string]any{"email": "alice@example.com"},
			}, nil
		}
		return nil, errors.New("bad signature")
	}

	t.Run("sets IAPAssertion only on verified JWT and omits it from JSON", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/api/me", nil)
		c.Request.Header.Set("X-Goog-IAP-JWT-Assertion", "  verified.iap.jwt  ")

		caller, err := extractCallerFromIAP(c, testAud)
		if err != nil {
			t.Fatalf("extractCallerFromIAP error = %v", err)
		}
		if !caller.Authenticated || caller.IAPAssertion != "verified.iap.jwt" {
			t.Fatalf("got caller = %+v, want Authenticated=true and IAPAssertion=verified.iap.jwt", caller)
		}

		encoded, err := json.Marshal(caller)
		if err != nil {
			t.Fatalf("json.Marshal(caller): %v", err)
		}
		if strings.Contains(string(encoded), "verified.iap.jwt") || strings.Contains(string(encoded), "IAPAssertion") {
			t.Fatalf("serialized CallerIdentity leaked IAPAssertion: %s", encoded)
		}
	})

	t.Run("ignores raw headers and unsigned JWT when audience is unset", func(t *testing.T) {
		payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"accounts.google.com:202020202","email":"bob@example.com"}`))
		unsignedJWT := "eyJhbGciOiJub25lIn0." + payload + ".sig"

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/api/me", nil)
		c.Request.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:202020202")
		c.Request.Header.Set("X-Goog-IAP-JWT-Assertion", unsignedJWT)

		caller, err := extractCallerFromIAP(c, "")
		if err != nil {
			t.Fatalf("extractCallerFromIAP error = %v", err)
		}
		if caller.Authenticated || caller.UserID != "" || caller.IAPAssertion != "" {
			t.Fatalf("expected unauthenticated empty caller when audience is unset, got %+v", caller)
		}
	})

	t.Run("leaves IAPAssertion empty on verification failure or wrong issuer", func(t *testing.T) {
		for _, tok := range []string{"invalid.jwt", "wrong-issuer.iap.jwt"} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/api/me", nil)
			c.Request.Header.Set("X-Goog-IAP-JWT-Assertion", tok)

			caller, err := extractCallerFromIAP(c, testAud)
			if err == nil {
				t.Fatalf("token %q: expected error, got nil", tok)
			}
			if caller.IAPAssertion != "" || caller.Authenticated {
				t.Fatalf("token %q: expected zero caller on error, got %+v", tok, caller)
			}
		}
	})

	t.Run("WithUserAssertion round-trips and ignores blank assertions", func(t *testing.T) {
		base := context.Background()
		if got := userAssertionFromContext(base); got != "" {
			t.Fatalf("expected empty assertion from base context, got %q", got)
		}
		if WithUserAssertion(base, "   ") != base {
			t.Fatal("expected blank assertion to return original context unchanged")
		}
		ctx := WithUserAssertion(base, "  header.payload.sig  ")
		if got := userAssertionFromContext(ctx); got != "header.payload.sig" {
			t.Fatalf("userAssertionFromContext = %q, want header.payload.sig", got)
		}
	})
}

const testIAPAudience = "/projects/123456/locations/us-central1/services/portfolio-copilot-frontend"

type testIAPUser struct {
	sub   string
	email string
}

func stubTestIAPJWT(t *testing.T, audience string, users map[string]testIAPUser) {
	t.Helper()
	orig := validateIAPJWT
	t.Cleanup(func() { validateIAPJWT = orig })
	validateIAPJWT = func(_ context.Context, jwtToken, gotAud string) (*idtoken.Payload, error) {
		if gotAud != audience {
			return nil, fmt.Errorf("unexpected audience %q", gotAud)
		}
		u, ok := users[jwtToken]
		if !ok {
			return nil, errors.New("invalid signature")
		}
		claims := map[string]any{}
		if u.email != "" {
			claims["email"] = u.email
		}
		return &idtoken.Payload{
			Issuer:  expectedIAPIssuer,
			Subject: u.sub,
			Claims:  claims,
		}, nil
	}
}

func TestValidateProductionAuthConfig(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantErr bool
	}{
		{
			name:    "local dev with empty env passes",
			env:     map[string]string{},
			wantErr: false,
		},
		{
			name:    "local dev with REQUIRE_IAP=false passes",
			env:     map[string]string{"REQUIRE_IAP": "false"},
			wantErr: false,
		},
		{
			name:    "local dev with REQUIRE_IAP=true and empty audience fails",
			env:     map[string]string{"REQUIRE_IAP": "true"},
			wantErr: true,
		},
		{
			name:    "local dev with REQUIRE_IAP=true and audience passes",
			env:     map[string]string{"REQUIRE_IAP": "true", "IAP_JWT_AUDIENCE": testIAPAudience},
			wantErr: false,
		},
		{
			name:    "Cloud Run with REQUIRE_IAP unset fails",
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-frontend"},
			wantErr: true,
		},
		{
			name:    "Cloud Run with REQUIRE_IAP=false fails",
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-frontend", "REQUIRE_IAP": "false", "IAP_JWT_AUDIENCE": testIAPAudience},
			wantErr: true,
		},
		{
			name:    "Cloud Run with REQUIRE_IAP=true and empty audience fails",
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-frontend", "REQUIRE_IAP": "true"},
			wantErr: true,
		},
		{
			name:    "Cloud Run with REQUIRE_IAP=true and audience passes",
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-frontend", "REQUIRE_IAP": "TRUE", "IAP_JWT_AUDIENCE": testIAPAudience},
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateProductionAuthConfig(func(k string) string { return tc.env[k] })
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateProductionAuthConfig() err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestExtractCallerFromIAP_EmptyAudienceNeverTrustsHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"accounts.google.com:999999","email":"spoof@example.com"}`))
	unsignedJWT := header + "." + payload + ".sig"

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:111111")
	req.Header.Set("X-Goog-Authenticated-User-Email", "accounts.google.com:raw@example.com")
	req.Header.Set("X-Goog-IAP-JWT-Assertion", unsignedJWT)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req

	caller, err := extractCallerFromIAP(c, "")
	if err != nil {
		t.Fatalf("extractCallerFromIAP() unexpected err = %v", err)
	}
	if caller.Authenticated || caller.UserID != "" || caller.Email != "" {
		t.Fatalf("expected empty unauthenticated caller when audience is empty, got %+v", caller)
	}

	// With RequireIAP=true and empty audience, middleware fails closed with 401.
	r := gin.New()
	r.GET("/api/me", IAPIdentityMiddleware(true, ""), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 when REQUIRE_IAP=true and audience is empty", w.Code)
	}
}
