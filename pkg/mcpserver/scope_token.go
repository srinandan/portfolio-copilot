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
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/api/idtoken"
	"portfolio-copilot/pkg/store"
)

const (
	// ReviewerScopeTokenHeader carries an optional BFF-signed scope token for headless reviewer MCP calls.
	//nolint:gosec // G101: HTTP header name constant, not a hardcoded credential.
	ReviewerScopeTokenHeader = "X-Reviewer-Scope-Token"
	// MinScopeTokenSecretLen is the minimum HMAC-SHA256 secret length in bytes (256 bits).
	MinScopeTokenSecretLen = 32
	// ScopeTokenAudience binds scope tokens exclusively to portfolio-copilot-advisory-mcp.
	//nolint:gosec // G101: JWT-style audience identifier, not a hardcoded credential.
	ScopeTokenAudience = "portfolio-copilot-advisory-mcp"
	// ScopeTokenType distinguishes reviewer scope tokens from other HMAC-signed tokens.
	//nolint:gosec // G101: token type discriminator, not a hardcoded credential.
	ScopeTokenType = "reviewer-scope"

	defaultScopeTokenTTL = 2 * time.Minute
	maxScopeActionIDLen  = 128
)

// ReviewerAllowedTools is the read-only MCP tool allowlist permitted for
// headless Reviewer turns. MintScopeToken copies and normalizes it defensively.
var ReviewerAllowedTools = []string{
	"evaluate_ips_rules",
	"get_portfolio_snapshot",
	"calculate_portfolio_drift",
}

// ScopeClaims holds the verified claims of a BFF-signed reviewer scope token.
type ScopeClaims struct {
	Sub      string   `json:"sub"`
	Exp      int64    `json:"exp"`
	Aud      string   `json:"aud"`
	Typ      string   `json:"typ"`
	ActionID string   `json:"action_id"`
	Tools    []string `json:"tools"`
}

// AllowsTool reports whether name is explicitly listed in the token's tool allowlist.
func (c ScopeClaims) AllowsTool(name string) bool {
	return slices.Contains(c.Tools, name)
}

type scopeClaimsContextKey struct{}

func withScopeClaims(ctx context.Context, claims ScopeClaims) context.Context {
	return context.WithValue(ctx, scopeClaimsContextKey{}, claims)
}

func scopeClaimsFromContext(ctx context.Context) (ScopeClaims, bool) {
	claims, ok := ctx.Value(scopeClaimsContextKey{}).(ScopeClaims)
	return claims, ok && claims.Sub != ""
}

func validateScopeActionID(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", fmt.Errorf("action_id must be valid UTF-8")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("action_id must not contain control characters")
		}
	}
	aid := strings.TrimSpace(raw)
	if aid == "" {
		return "", fmt.Errorf("action_id is required")
	}
	if len(aid) > maxScopeActionIDLen {
		return "", fmt.Errorf("action_id exceeds maximum length of %d bytes", maxScopeActionIDLen)
	}
	return aid, nil
}

func normalizeScopeTools(tools []string) ([]string, error) {
	if len(tools) == 0 {
		return nil, fmt.Errorf("at least one allowed tool is required")
	}
	seen := make(map[string]struct{}, len(tools))
	out := make([]string, 0, len(tools))
	for _, raw := range tools {
		t := strings.TrimSpace(raw)
		if t == "" {
			return nil, fmt.Errorf("allowed tool name must not be blank")
		}
		if !slices.Contains(ReviewerAllowedTools, t) {
			return nil, fmt.Errorf("tool %q is not permitted in reviewer scope tokens", t)
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out, nil
}

// MintScopeToken signs a short-lived HMAC-SHA256 token scoping headless Reviewer
// MCP calls strictly to a single validated userID, actionID, and tool allowlist.
func MintScopeToken(secret []byte, userID, actionID string, tools []string, ttl time.Duration, now time.Time) (string, error) {
	if len(secret) < MinScopeTokenSecretLen {
		return "", fmt.Errorf("scope token secret must be at least %d bytes", MinScopeTokenSecretLen)
	}
	uid := strings.TrimSpace(userID)
	if err := store.ValidateUserID(uid); err != nil {
		return "", fmt.Errorf("invalid scope user_id: %w", err)
	}
	aid, err := validateScopeActionID(actionID)
	if err != nil {
		return "", fmt.Errorf("invalid scope action_id: %w", err)
	}
	normTools, err := normalizeScopeTools(tools)
	if err != nil {
		return "", fmt.Errorf("invalid scope tools: %w", err)
	}
	if ttl <= 0 {
		ttl = defaultScopeTokenTTL
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	payloadBytes, err := json.Marshal(ScopeClaims{
		Sub:      uid,
		Exp:      now.Add(ttl).Unix(),
		Aud:      ScopeTokenAudience,
		Typ:      ScopeTokenType,
		ActionID: aid,
		Tools:    normTools,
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
// returns the bound CallerPrincipal and verified ScopeClaims.
func VerifyScopeToken(secret []byte, token string, now time.Time) (CallerPrincipal, ScopeClaims, error) {
	if len(secret) < MinScopeTokenSecretLen {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("scope token secret must be at least %d bytes", MinScopeTokenSecretLen)
	}
	trimmed := strings.TrimSpace(token)
	parts := strings.Split(trimmed, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("malformed scope token")
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("decode scope token signature: %w", err)
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(parts[0]))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(sigBytes, expectedSig) {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("invalid scope token signature")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("decode scope token payload: %w", err)
	}
	var claims ScopeClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("unmarshal scope token claims: %w", err)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if claims.Exp <= now.Unix() {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("scope token expired")
	}
	sub := strings.TrimSpace(claims.Sub)
	if err := store.ValidateUserID(sub); err != nil {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("invalid subject in scope token: %w", err)
	}
	if claims.Aud != ScopeTokenAudience {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("invalid scope token audience")
	}
	if claims.Typ != ScopeTokenType {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("invalid scope token type")
	}
	aid, err := validateScopeActionID(claims.ActionID)
	if err != nil {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("invalid scope token action_id: %w", err)
	}
	normTools, err := normalizeScopeTools(claims.Tools)
	if err != nil {
		return CallerPrincipal{}, ScopeClaims{}, fmt.Errorf("invalid scope token tools: %w", err)
	}
	verified := ScopeClaims{
		Sub:      sub,
		Exp:      claims.Exp,
		Aud:      claims.Aud,
		Typ:      claims.Typ,
		ActionID: aid,
		Tools:    normTools,
	}
	return CallerPrincipal{Sub: sub}, verified, nil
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
