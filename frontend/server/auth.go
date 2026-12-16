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
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"google.golang.org/api/idtoken"
)

const (
	callerIdentityContextKey = "pc_caller_identity"
	expectedIAPIssuer        = "https://cloud.google.com/iap"
)

// CallerIdentity holds the authoritative tenant identity resolved for a request.
// When Authenticated is true (derived from Cloud Run IAP), UserID is immutable
// and client-supplied user_id parameters are ignored. IAPAssertion is populated
// only after cryptographic verification against a non-empty IAP_JWT_AUDIENCE
// and must never be logged or serialized.
type CallerIdentity struct {
	UserID        string
	Email         string
	Authenticated bool
	IAPAssertion  string `json:"-"`
}

type userAssertionContextKey struct{}

// WithUserAssertion returns a derived context carrying a verified end-user IAP
// JWT assertion for outbound forwarding to trusted backend agents. When
// assertion is blank, ctx is returned unchanged.
func WithUserAssertion(ctx context.Context, assertion string) context.Context {
	trimmed := strings.TrimSpace(assertion)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, userAssertionContextKey{}, trimmed)
}

func userAssertionFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	val, _ := ctx.Value(userAssertionContextKey{}).(string)
	return strings.TrimSpace(val)
}

// IAPIdentityMiddleware extracts (and optionally cryptographically verifies)
// Cloud Run Native IAP identity on incoming API requests. When requireIAP is
// true, requests without a verified IAP identity fail closed with 401.
func IAPIdentityMiddleware(requireIAP bool, jwtAudience string) gin.HandlerFunc {
	return func(c *gin.Context) {
		caller, err := extractCallerFromIAP(c, jwtAudience)
		if err != nil {
			slog.WarnContext(c.Request.Context(), "IAP JWT verification failed", "error", err)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid IAP assertion"})
			return
		}
		if requireIAP && !caller.Authenticated {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "IAP authentication required"})
			return
		}
		if caller.Authenticated {
			c.Set(callerIdentityContextKey, caller)
		}
		c.Next()
	}
}

// resolveRequestUser returns the authoritative CallerIdentity for a handler.
// Precedence:
//  1. Verified IAP caller stored by middleware or present in IAP request headers
//     (always overrides any client-supplied user_id).
//  2. If Server.RequireIAP is true and no IAP identity exists -> 401 Unauthorized.
//  3. Local dev / unit-test fallback: validates clientFallback (default "demo_user").
func (s *Server) resolveRequestUser(c *gin.Context, clientFallback string) (CallerIdentity, int, error) {
	if raw, exists := c.Get(callerIdentityContextKey); exists {
		if caller, ok := raw.(CallerIdentity); ok && caller.Authenticated && caller.UserID != "" {
			return caller, http.StatusOK, nil
		}
	}

	caller, err := extractCallerFromIAP(c, s.IAPJWTAudience)
	if err != nil {
		return CallerIdentity{}, http.StatusUnauthorized, fmt.Errorf("invalid IAP assertion")
	}
	if caller.Authenticated {
		c.Set(callerIdentityContextKey, caller)
		return caller, http.StatusOK, nil
	}

	if s.RequireIAP {
		return CallerIdentity{}, http.StatusUnauthorized, fmt.Errorf("IAP authentication required")
	}

	candidate := strings.TrimSpace(clientFallback)
	if candidate == "" {
		candidate = "demo_user"
	}
	validUID, err := validateUserID(candidate)
	if err != nil {
		return CallerIdentity{}, http.StatusBadRequest, fmt.Errorf("invalid user_id parameter")
	}
	return CallerIdentity{
		UserID:        validUID,
		Authenticated: false,
	}, http.StatusOK, nil
}

func extractCallerFromIAP(c *gin.Context, jwtAudience string) (CallerIdentity, error) {
	audience := strings.TrimSpace(jwtAudience)
	jwtAssertion := strings.TrimSpace(c.GetHeader("X-Goog-IAP-JWT-Assertion"))

	// When IAP_JWT_AUDIENCE is configured, require a cryptographically verified
	// IAP JWT assertion and never trust raw X-Goog-Authenticated-User-* headers alone.
	if audience != "" {
		if jwtAssertion == "" {
			return CallerIdentity{}, nil
		}
		payload, err := validateIAPJWT(c.Request.Context(), jwtAssertion, audience)
		if err != nil {
			return CallerIdentity{}, err
		}
		if payload == nil || payload.Issuer != expectedIAPIssuer {
			gotIssuer := ""
			if payload != nil {
				gotIssuer = payload.Issuer
			}
			return CallerIdentity{}, fmt.Errorf("unexpected IAP JWT issuer %q", gotIssuer)
		}
		jwtSub := stripIdentityPrefix(payload.Subject)
		var jwtEmail string
		if e, ok := payload.Claims["email"].(string); ok {
			jwtEmail = strings.ToLower(strings.TrimSpace(e))
		}
		userID := canonicalUserID(jwtSub, jwtEmail)
		if userID == "" {
			return CallerIdentity{}, fmt.Errorf("verified IAP JWT missing subject and email")
		}
		return CallerIdentity{
			UserID:        userID,
			Email:         jwtEmail,
			Authenticated: true,
			IAPAssertion:  jwtAssertion,
		}, nil
	}

	sub := stripIdentityPrefix(c.GetHeader("X-Goog-Authenticated-User-ID"))
	email := strings.ToLower(stripIdentityPrefix(c.GetHeader("X-Goog-Authenticated-User-Email")))
	if jwtAssertion != "" {
		jwtSub, jwtEmail := decodeUnverifiedIAPJWT(jwtAssertion)
		if jwtSub != "" {
			sub = jwtSub
		}
		if jwtEmail != "" {
			email = jwtEmail
		}
	}

	userID := canonicalUserID(sub, email)
	if userID == "" {
		return CallerIdentity{}, nil
	}
	return CallerIdentity{
		UserID:        userID,
		Email:         email,
		Authenticated: true,
	}, nil
}

// validateIAPJWT is a package-level var so unit tests can stub signature verification.
var validateIAPJWT = func(ctx context.Context, jwtToken, audience string) (*idtoken.Payload, error) {
	return idtoken.Validate(ctx, jwtToken, audience)
}

func stripIdentityPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if idx := strings.Index(trimmed, ":"); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	return strings.TrimSpace(trimmed)
}

func decodeUnverifiedIAPJWT(jwtAssertion string) (sub, email string) {
	parts := strings.Split(jwtAssertion, ".")
	if len(parts) != 3 {
		return "", ""
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", ""
	}
	var claims struct {
		Sub   string `json:"sub"`
		Email string `json:"email"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return "", ""
	}
	return stripIdentityPrefix(claims.Sub), strings.ToLower(strings.TrimSpace(claims.Email))
}

// canonicalUserID produces a deterministic ADR-0031-compliant tenant ID
// matching ^[a-zA-Z0-9_-]{1,64}$. Prefers Google's immutable numeric sub claim
// (shared identically by Cloud Run IAP and Google OAuth 2.0 3LO userinfo),
// falling back to a sanitized email slug when only an email header is present.
func canonicalUserID(sub, email string) string {
	sub = strings.TrimSpace(sub)
	if sub != "" {
		if valid, err := validateUserID(sub); err == nil {
			return valid
		}
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(email))
	for _, r := range email {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	slug := strings.Trim(b.String(), "_")
	if len(slug) > 64 {
		slug = slug[:64]
	}
	if valid, err := validateUserID(slug); err == nil {
		return valid
	}
	return ""
}
