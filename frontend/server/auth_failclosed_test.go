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
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"google.golang.org/api/idtoken"
)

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
