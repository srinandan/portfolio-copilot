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
	"net/http"
	"strings"
	"sync"
	"time"

	"portfolio-copilot/pkg/store"
)

const (
	defaultGoogleUserInfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
	defaultTokenCacheTTL     = 5 * time.Minute
	maxTokenCacheEntries     = 1000
)

// CallerPrincipal represents the verified end-user identity extracted from a
// 3LO OAuth bearer token passed to portfolio-copilot-mcp.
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

func withCallerPrincipal(ctx context.Context, p CallerPrincipal) context.Context {
	return context.WithValue(ctx, callerPrincipalContextKey{}, p)
}

func callerPrincipalFromContext(ctx context.Context) (CallerPrincipal, bool) {
	p, ok := ctx.Value(callerPrincipalContextKey{}).(CallerPrincipal)
	return p, ok && p.Sub != ""
}

type cachedPrincipal struct {
	principal CallerPrincipal
	expiresAt time.Time
}

// GoogleUserInfoVerifier validates Google 3LO OAuth access tokens against
// Google's OIDC userinfo endpoint with a bounded short-TTL in-memory cache
// keyed by the SHA-256 digest of the token (raw tokens are never retained).
type GoogleUserInfoVerifier struct {
	userInfoURL string
	httpClient  *http.Client
	ttl         time.Duration
	nowFn       func() time.Time

	mu    sync.RWMutex
	cache map[string]cachedPrincipal
}

// NewGoogleUserInfoVerifier creates a verifier backed by Google's OIDC userinfo endpoint.
func NewGoogleUserInfoVerifier(httpClient *http.Client) *GoogleUserInfoVerifier {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	return &GoogleUserInfoVerifier{
		userInfoURL: defaultGoogleUserInfoURL,
		httpClient:  httpClient,
		ttl:         defaultTokenCacheTTL,
		nowFn:       time.Now,
		cache:       make(map[string]cachedPrincipal),
	}
}

// VerifyAccessToken checks the short-TTL cache or calls Google's userinfo endpoint.
func (v *GoogleUserInfoVerifier) VerifyAccessToken(ctx context.Context, accessToken string) (CallerPrincipal, error) {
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

	//nolint:gosec // G704: userInfoURL is a server-configured endpoint constant, not user-controlled input.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.userInfoURL, nil)
	if err != nil {
		return CallerPrincipal{}, fmt.Errorf("build userinfo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	//nolint:gosec // G704: request targets the server-configured Google userinfo endpoint.
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return CallerPrincipal{}, fmt.Errorf("userinfo request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return CallerPrincipal{}, fmt.Errorf("userinfo returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var claims struct {
		Sub   string `json:"sub"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&claims); err != nil {
		return CallerPrincipal{}, fmt.Errorf("decode userinfo response: %w", err)
	}
	sub := strings.TrimSpace(claims.Sub)
	if err := store.ValidateUserID(sub); err != nil {
		return CallerPrincipal{}, fmt.Errorf("invalid subject in userinfo response: %w", err)
	}

	principal := CallerPrincipal{
		Sub:   sub,
		Email: strings.ToLower(strings.TrimSpace(claims.Email)),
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
		expiresAt: now.Add(v.ttl),
	}
	v.mu.Unlock()

	return principal, nil
}

func extractBearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(auth[7:])
}
