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
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"google.golang.org/api/idtoken"
	"portfolio-copilot/pkg/store"
)

const (
	// ReviewerScopeTokenHeader carries an optional BFF-signed scope token for headless reviewer MCP calls.
	//nolint:gosec // G101: HTTP header name constant, not a hardcoded credential.
	ReviewerScopeTokenHeader = "X-Reviewer-Scope-Token"
	defaultScopeTokenTTL     = 5 * time.Minute
)

type scopeTokenClaims struct {
	Sub string `json:"sub"`
	Exp int64  `json:"exp"`
}

// MintScopeToken signs a short-lived HMAC-SHA256 token scoping headless Reviewer
// MCP calls strictly to a single validated userID.
func MintScopeToken(secret []byte, userID string, ttl time.Duration, now time.Time) (string, error) {
	if len(secret) == 0 {
		return "", fmt.Errorf("scope token secret is empty")
	}
	uid := strings.TrimSpace(userID)
	if err := store.ValidateUserID(uid); err != nil {
		return "", fmt.Errorf("invalid scope user_id: %w", err)
	}
	if ttl <= 0 {
		ttl = defaultScopeTokenTTL
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	payloadBytes, err := json.Marshal(scopeTokenClaims{
		Sub: uid,
		Exp: now.Add(ttl).Unix(),
	})
	if err != nil {
		return "", fmt.Errorf("marshal scope token claims: %w", err)
	}
	encodedPayload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(encodedPayload))
	encodedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encodedPayload + "." + encodedSig, nil
}

// VerifyScopeToken validates a BFF-signed HMAC-SHA256 reviewer scope token and
// returns the bound CallerPrincipal.
func VerifyScopeToken(secret []byte, token string, now time.Time) (CallerPrincipal, error) {
	if len(secret) == 0 {
		return CallerPrincipal{}, fmt.Errorf("scope token secret is not configured")
	}
	trimmed := strings.TrimSpace(token)
	parts := strings.Split(trimmed, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return CallerPrincipal{}, fmt.Errorf("malformed scope token")
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return CallerPrincipal{}, fmt.Errorf("decode scope token signature: %w", err)
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(parts[0]))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(sigBytes, expectedSig) {
		return CallerPrincipal{}, fmt.Errorf("invalid scope token signature")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return CallerPrincipal{}, fmt.Errorf("decode scope token payload: %w", err)
	}
	var claims scopeTokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return CallerPrincipal{}, fmt.Errorf("unmarshal scope token claims: %w", err)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if claims.Exp <= now.Unix() {
		return CallerPrincipal{}, fmt.Errorf("scope token expired")
	}
	sub := strings.TrimSpace(claims.Sub)
	if err := store.ValidateUserID(sub); err != nil {
		return CallerPrincipal{}, fmt.Errorf("invalid subject in scope token: %w", err)
	}
	return CallerPrincipal{Sub: sub}, nil
}

// HeadlessCallerVerifier validates an X-Serverless-Authorization OIDC ID token
// and returns the caller's verified identity (email or subject).
type HeadlessCallerVerifier interface {
	VerifyCallerIDToken(ctx context.Context, idToken string) (string, error)
}

// GoogleOIDCVerifier verifies Google-signed Cloud Run OIDC ID tokens via idtoken.Validate.
type GoogleOIDCVerifier struct {
	audience string
}

// NewGoogleOIDCVerifier builds a verifier for X-Serverless-Authorization OIDC tokens.
func NewGoogleOIDCVerifier(audience string) *GoogleOIDCVerifier {
	return &GoogleOIDCVerifier{audience: strings.TrimSpace(audience)}
}

// VerifyCallerIDToken validates the OIDC signature and audience and returns
// the caller's email (falling back to subject). Fails closed if audience is unset.
func (v *GoogleOIDCVerifier) VerifyCallerIDToken(ctx context.Context, rawToken string) (string, error) {
	if v.audience == "" {
		return "", fmt.Errorf("headless OIDC audience (MCP_OIDC_AUDIENCE) is not configured")
	}
	payload, err := idtoken.Validate(ctx, strings.TrimSpace(rawToken), v.audience)
	if err != nil {
		return "", fmt.Errorf("validate headless OIDC token: %w", err)
	}
	if email, ok := payload.Claims["email"].(string); ok && strings.TrimSpace(email) != "" {
		return strings.ToLower(strings.TrimSpace(email)), nil
	}
	sub := strings.TrimSpace(payload.Subject)
	if sub == "" {
		return "", fmt.Errorf("headless OIDC token missing subject and email")
	}
	return sub, nil
}

func extractServerlessBearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("X-Serverless-Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(auth[7:])
}

func extractScopeTokenFromArgs(rawArgs json.RawMessage) string {
	if len(rawArgs) == 0 {
		return ""
	}
	var holder struct {
		ScopeToken string `json:"scope_token"`
	}
	if err := json.Unmarshal(rawArgs, &holder); err != nil {
		return ""
	}
	return strings.TrimSpace(holder.ScopeToken)
}
