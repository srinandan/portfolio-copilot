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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"portfolio-copilot/pkg/store"
)

const (
	//nolint:gosec // G101: public Google OAuth2 tokeninfo endpoint URL, not a credential.
	defaultGoogleTokenInfoURL = "https://oauth2.googleapis.com/tokeninfo"
	defaultTokenInfoTimeout   = 5 * time.Second
	defaultTokenCacheTTL      = 5 * time.Minute
	maxTokenCacheEntries      = 1000
	maxTokenInfoBodyBytes     = 16 * 1024
	maxTokenInfoErrorBytes    = 512

	// BigQueryReadOnlyScope is required on verified 3LO bearer tokens in ModeSpending.
	BigQueryReadOnlyScope = "https://www.googleapis.com/auth/bigquery.readonly"
)

// CallerPrincipal represents the verified end-user identity extracted from a
// 3LO OAuth bearer token passed to portfolio-copilot-advisory-mcp.
type CallerPrincipal struct {
	Sub   string
	Email string
}

// TokenVerifier validates an incoming OAuth 2.0 bearer token and returns the
// verified caller principal.
type TokenVerifier interface {
	VerifyAccessToken(ctx context.Context, accessToken string) (CallerPrincipal, error)
}

type callerPrincipalContextKey struct{}
type callerAccessTokenContextKey struct{}

func withCallerPrincipal(ctx context.Context, p CallerPrincipal) context.Context {
	return context.WithValue(ctx, callerPrincipalContextKey{}, p)
}

func callerPrincipalFromContext(ctx context.Context) (CallerPrincipal, bool) {
	p, ok := ctx.Value(callerPrincipalContextKey{}).(CallerPrincipal)
	return p, ok && p.Sub != ""
}

func withCallerAccessToken(ctx context.Context, accessToken string) context.Context {
	return context.WithValue(ctx, callerAccessTokenContextKey{}, strings.TrimSpace(accessToken))
}

func callerAccessTokenFromContext(ctx context.Context) (string, bool) {
	tok, ok := ctx.Value(callerAccessTokenContextKey{}).(string)
	return tok, ok && tok != ""
}

type cachedPrincipal struct {
	principal CallerPrincipal
	expiresAt time.Time
}

// DefaultRequiredOBOScopes returns the default OAuth scopes required on Google
// 3LO access tokens accepted by GoogleTokenInfoVerifier.
func DefaultRequiredOBOScopes() []string {
	return []string{"openid", "https://www.googleapis.com/auth/userinfo.email"}
}

// DefaultRequiredSpendingOBOScopes returns the default OAuth scopes required on
// Google 3LO access tokens accepted by the spending MCP server.
func DefaultRequiredSpendingOBOScopes() []string {
	return append(DefaultRequiredOBOScopes(), BigQueryReadOnlyScope)
}

// TokenInfoVerifierConfig configures GoogleTokenInfoVerifier.
type TokenInfoVerifierConfig struct {
	HTTPClient       *http.Client
	AllowedClientIDs []string
	RequiredScopes   []string
	CacheTTL         time.Duration
}

// GoogleTokenInfoVerifier validates Google 3LO OAuth access tokens against
// Google's OAuth 2.0 tokeninfo endpoint (via POST form body so tokens never
// appear in URL query strings) with a bounded short-TTL in-memory cache keyed
// by the SHA-256 digest of the token (raw tokens are never retained).
type GoogleTokenInfoVerifier struct {
	tokenInfoURL     string
	httpClient       *http.Client
	ttl              time.Duration
	nowFn            func() time.Time
	allowedClientIDs map[string]struct{}
	requiredScopes   []string

	mu    sync.RWMutex
	cache map[string]cachedPrincipal
}

// GoogleUserInfoVerifier is retained as an alias for GoogleTokenInfoVerifier
// so existing callers automatically inherit tokeninfo verification.
type GoogleUserInfoVerifier = GoogleTokenInfoVerifier

// NewGoogleTokenInfoVerifier creates a verifier backed by Google's OAuth 2.0
// tokeninfo endpoint. When RequiredScopes is empty, DefaultRequiredOBOScopes
// is enforced. When AllowedClientIDs is empty, aud/azp client pinning is
// skipped to allow safe incremental rollout.
func NewGoogleTokenInfoVerifier(cfg TokenInfoVerifierConfig) *GoogleTokenInfoVerifier {
	var client http.Client
	if cfg.HTTPClient != nil {
		client = *cfg.HTTPClient
	}
	if client.Timeout <= 0 {
		client.Timeout = defaultTokenInfoTimeout
	}
	if client.CheckRedirect == nil {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}

	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = defaultTokenCacheTTL
	}

	allowed := make(map[string]struct{}, len(cfg.AllowedClientIDs))
	for _, id := range cfg.AllowedClientIDs {
		if s := strings.TrimSpace(id); s != "" {
			allowed[s] = struct{}{}
		}
	}

	var required []string
	for _, scope := range cfg.RequiredScopes {
		if s := strings.TrimSpace(scope); s != "" {
			required = append(required, s)
		}
	}
	if len(required) == 0 {
		required = DefaultRequiredOBOScopes()
	}

	return &GoogleTokenInfoVerifier{
		tokenInfoURL:     defaultGoogleTokenInfoURL,
		httpClient:       &client,
		ttl:              ttl,
		nowFn:            time.Now,
		allowedClientIDs: allowed,
		requiredScopes:   required,
		cache:            make(map[string]cachedPrincipal),
	}
}

// NewGoogleUserInfoVerifier creates a default tokeninfo-backed verifier for
// callers that do not pass explicit client-ID or scope configuration.
func NewGoogleUserInfoVerifier(httpClient *http.Client) *GoogleUserInfoVerifier {
	return NewGoogleTokenInfoVerifier(TokenInfoVerifierConfig{HTTPClient: httpClient})
}

// VerifyAccessToken checks the short-TTL cache or posts the token to Google's
// tokeninfo endpoint, enforcing email_verified, required scopes, optional
// aud/azp client-ID pinning, and token expiration clamping.
func (v *GoogleTokenInfoVerifier) VerifyAccessToken(ctx context.Context, accessToken string) (CallerPrincipal, error) {
	token := strings.TrimSpace(accessToken)
	if token == "" {
		return CallerPrincipal{}, fmt.Errorf("empty bearer token")
	}

	sum := sha256.Sum256([]byte(token))
	key := hex.EncodeToString(sum[:])
	now := v.nowFn()

	v.mu.RLock()
	if entry, ok := v.cache[key]; ok && now.Before(entry.expiresAt) {
		v.mu.RUnlock()
		return entry.principal, nil
	}
	v.mu.RUnlock()

	form := url.Values{}
	form.Set("access_token", token)
	//nolint:gosec // G704: tokenInfoURL is a server-configured endpoint constant, not user-controlled input.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.tokenInfoURL, strings.NewReader(form.Encode()))
	if err != nil {
		return CallerPrincipal{}, fmt.Errorf("build tokeninfo request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	//nolint:gosec // G704: request targets the server-configured Google tokeninfo endpoint.
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return CallerPrincipal{}, fmt.Errorf("tokeninfo request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return CallerPrincipal{}, formatTokenInfoHTTPError(resp.StatusCode, resp.Body, token)
	}

	var claims struct {
		Sub           string          `json:"sub"`
		Email         string          `json:"email"`
		EmailVerified json.RawMessage `json:"email_verified"`
		Aud           string          `json:"aud"`
		Azp           string          `json:"azp"`
		Scope         string          `json:"scope"`
		Exp           json.RawMessage `json:"exp"`
		ExpiresIn     json.RawMessage `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxTokenInfoBodyBytes)).Decode(&claims); err != nil {
		return CallerPrincipal{}, fmt.Errorf("decode tokeninfo response: %w", err)
	}

	sub := strings.TrimSpace(claims.Sub)
	if err := store.ValidateUserID(sub); err != nil {
		return CallerPrincipal{}, fmt.Errorf("invalid subject in tokeninfo response: %w", err)
	}
	if !isJSONTrue(claims.EmailVerified) {
		return CallerPrincipal{}, fmt.Errorf("tokeninfo email_verified is not true")
	}
	if err := v.checkScopes(claims.Scope); err != nil {
		return CallerPrincipal{}, err
	}
	if err := v.checkClientIDs(claims.Aud, claims.Azp); err != nil {
		return CallerPrincipal{}, err
	}
	tokenExp, err := resolveTokenExpiry(claims.Exp, claims.ExpiresIn, now)
	if err != nil {
		return CallerPrincipal{}, err
	}

	principal := CallerPrincipal{
		Sub:   sub,
		Email: strings.ToLower(strings.TrimSpace(claims.Email)),
	}

	expiresAt := now.Add(v.ttl)
	if tokenExp.Before(expiresAt) {
		expiresAt = tokenExp
	}

	v.mu.Lock()
	if len(v.cache) >= maxTokenCacheEntries {
		for k, entry := range v.cache {
			if !now.Before(entry.expiresAt) {
				delete(v.cache, k)
			}
		}
		if len(v.cache) >= maxTokenCacheEntries {
			v.cache = make(map[string]cachedPrincipal)
		}
	}
	v.cache[key] = cachedPrincipal{
		principal: principal,
		expiresAt: expiresAt,
	}
	v.mu.Unlock()

	return principal, nil
}

func (v *GoogleTokenInfoVerifier) checkScopes(rawScope string) error {
	granted := make(map[string]struct{})
	for _, s := range strings.Fields(rawScope) {
		granted[s] = struct{}{}
	}
	for _, reqScope := range v.requiredScopes {
		if _, ok := granted[reqScope]; !ok {
			return fmt.Errorf("tokeninfo missing required scope %q", reqScope)
		}
	}
	return nil
}

func (v *GoogleTokenInfoVerifier) checkClientIDs(rawAud, rawAzp string) error {
	if len(v.allowedClientIDs) == 0 {
		return nil
	}
	aud := strings.TrimSpace(rawAud)
	azp := strings.TrimSpace(rawAzp)
	if aud == "" && azp == "" {
		return fmt.Errorf("tokeninfo missing aud and azp claims")
	}
	if aud != "" {
		if _, ok := v.allowedClientIDs[aud]; !ok {
			return fmt.Errorf("tokeninfo aud %q is not in allowed client IDs", aud)
		}
	}
	if azp != "" {
		if _, ok := v.allowedClientIDs[azp]; !ok {
			return fmt.Errorf("tokeninfo azp %q is not in allowed client IDs", azp)
		}
	}
	return nil
}

func formatTokenInfoHTTPError(statusCode int, body io.Reader, rawToken string) error {
	data, _ := io.ReadAll(io.LimitReader(body, maxTokenInfoErrorBytes))
	var errResp struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &errResp) == nil {
		code := strings.TrimSpace(errResp.Error)
		if code != "" && !strings.Contains(code, rawToken) {
			return fmt.Errorf("tokeninfo returned HTTP %d: %s", statusCode, code)
		}
	}
	return fmt.Errorf("tokeninfo returned HTTP %d", statusCode)
}

func isJSONTrue(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s == "true"
	}
	return false
}

func parseJSONInt64(raw json.RawMessage) (int64, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		parsed, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func resolveTokenExpiry(rawExp, rawExpiresIn json.RawMessage, now time.Time) (time.Time, error) {
	if trimmed := strings.TrimSpace(string(rawExp)); trimmed != "" && trimmed != "null" {
		expSec, ok := parseJSONInt64(rawExp)
		if !ok {
			return time.Time{}, fmt.Errorf("invalid exp claim in tokeninfo response")
		}
		tokenExp := time.Unix(expSec, 0).UTC()
		if !tokenExp.After(now) {
			return time.Time{}, fmt.Errorf("tokeninfo token is expired")
		}
		return tokenExp, nil
	}
	if trimmed := strings.TrimSpace(string(rawExpiresIn)); trimmed != "" && trimmed != "null" {
		expiresInSec, ok := parseJSONInt64(rawExpiresIn)
		if !ok || expiresInSec <= 0 {
			return time.Time{}, fmt.Errorf("tokeninfo token is expired or missing valid expires_in")
		}
		const maxDurationSec = math.MaxInt64 / int64(time.Second)
		if expiresInSec > maxDurationSec {
			expiresInSec = maxDurationSec
		}
		return now.Add(time.Duration(expiresInSec) * time.Second), nil
	}
	return time.Time{}, fmt.Errorf("tokeninfo response missing exp claim")
}

func extractBearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(auth[7:])
}
