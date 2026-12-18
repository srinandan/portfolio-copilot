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
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func signRawScopeClaimsForTest(t *testing.T, secret []byte, claims any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal raw claims: %v", err)
	}
	encPayload := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(encPayload))
	encSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encPayload + "." + encSig
}

func TestScopeToken_MintAndVerifyValidation(t *testing.T) {
	now := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
	validSecret := bytes.Repeat([]byte("k"), MinScopeTokenSecretLen)

	t.Run("rejects short secrets on mint and verify", func(t *testing.T) {
		for _, n := range []int{0, 1, 16, MinScopeTokenSecretLen - 1} {
			short := bytes.Repeat([]byte("s"), n)
			if _, err := MintScopeToken(short, "demo_user", "act_1", ReviewerAllowedTools, 0, now); err == nil {
				t.Fatalf("MintScopeToken with %d-byte secret succeeded, want error", n)
			}
			forged := signRawScopeClaimsForTest(t, short, ScopeClaims{
				Sub:      "demo_user",
				Exp:      now.Add(time.Minute).Unix(),
				Aud:      ScopeTokenAudience,
				Typ:      ScopeTokenType,
				ActionID: "act_1",
				Tools:    ReviewerAllowedTools,
			})
			if _, _, err := VerifyScopeToken(short, forged, now); err == nil {
				t.Fatalf("VerifyScopeToken with %d-byte secret succeeded, want error", n)
			}
		}
		if _, _, err := VerifyScopeToken(nil, "a.b", now); err == nil {
			t.Fatal("VerifyScopeToken with nil secret succeeded, want error")
		}
	})

	t.Run("accepts 32-byte secret and defaults TTL to 2 minutes", func(t *testing.T) {
		for _, ttl := range []time.Duration{0, -time.Second} {
			tok, err := MintScopeToken(validSecret, "demo_user", "act_123", ReviewerAllowedTools, ttl, now)
			if err != nil {
				t.Fatalf("MintScopeToken(ttl=%v): %v", ttl, err)
			}
			principal, claims, err := VerifyScopeToken(validSecret, tok, now.Add(2*time.Minute-time.Second))
			if err != nil {
				t.Fatalf("VerifyScopeToken before expiry failed: %v", err)
			}
			if principal.Sub != "demo_user" || claims.Sub != "demo_user" {
				t.Fatalf("unexpected subject: principal=%+v claims=%+v", principal, claims)
			}
			if claims.Aud != ScopeTokenAudience || claims.Typ != ScopeTokenType {
				t.Fatalf("unexpected aud/typ: %+v", claims)
			}
			if claims.ActionID != "act_123" {
				t.Fatalf("action_id = %q, want act_123", claims.ActionID)
			}
			if claims.Exp != now.Add(2*time.Minute).Unix() {
				t.Fatalf("exp = %d, want %d (2m default TTL)", claims.Exp, now.Add(2*time.Minute).Unix())
			}
			if !slices.Equal(claims.Tools, ReviewerAllowedTools) {
				t.Fatalf("tools = %v, want %v", claims.Tools, ReviewerAllowedTools)
			}
			if _, _, err := VerifyScopeToken(validSecret, tok, now.Add(2*time.Minute)); err == nil {
				t.Fatalf("expected token to be expired at exact 2m boundary")
			}
		}
	})

	t.Run("rejects invalid userID", func(t *testing.T) {
		for _, uid := range []string{"", "   ", "user/with/slash", "user with space"} {
			if _, err := MintScopeToken(validSecret, uid, "act_1", ReviewerAllowedTools, 0, now); err == nil {
				t.Fatalf("MintScopeToken(userID=%q) succeeded, want error", uid)
			}
		}
	})

	t.Run("rejects blank, control-char, invalid-utf8, and overly long actionID", func(t *testing.T) {
		badActionIDs := []string{
			"",
			"   ",
			"act\n1",
			"act\r1",
			"act\t1",
			"act\x001",
			"act\x7f1",
			"act_1\n",
			"act_\xff",
			strings.Repeat("a", 129),
		}
		for _, aid := range badActionIDs {
			if _, err := MintScopeToken(validSecret, "demo_user", aid, ReviewerAllowedTools, 0, now); err == nil {
				t.Fatalf("MintScopeToken(actionID=%q) succeeded, want error", aid)
			}
		}
		exact128 := strings.Repeat("a", 128)
		tok, err := MintScopeToken(validSecret, "demo_user", exact128, ReviewerAllowedTools, 0, now)
		if err != nil {
			t.Fatalf("MintScopeToken(128-byte actionID): %v", err)
		}
		_, claims, err := VerifyScopeToken(validSecret, tok, now)
		if err != nil || claims.ActionID != exact128 {
			t.Fatalf("VerifyScopeToken(128-byte actionID): claims=%+v err=%v", claims, err)
		}
	})

	t.Run("rejects empty or blank tools and trims, deduplicates, and copies defensively", func(t *testing.T) {
		for _, bad := range [][]string{nil, {}, {""}, {"   "}, {"get_portfolio_snapshot", " "}, {"analyze_equity"}, {"draft_rebalance_action"}} {
			if _, err := MintScopeToken(validSecret, "demo_user", "act_1", bad, 0, now); err == nil {
				t.Fatalf("MintScopeToken(tools=%v) succeeded, want error", bad)
			}
		}
		input := []string{" get_portfolio_snapshot ", "evaluate_ips_rules", "get_portfolio_snapshot"}
		tok, err := MintScopeToken(validSecret, "demo_user", "act_1", input, 0, now)
		if err != nil {
			t.Fatalf("MintScopeToken: %v", err)
		}
		input[0] = "draft_rebalance_action"
		_, claims, err := VerifyScopeToken(validSecret, tok, now)
		if err != nil {
			t.Fatalf("VerifyScopeToken: %v", err)
		}
		want := []string{"get_portfolio_snapshot", "evaluate_ips_rules"}
		if !slices.Equal(claims.Tools, want) {
			t.Fatalf("tools = %v, want %v", claims.Tools, want)
		}
	})

	t.Run("rejects signed tokens with wrong aud, typ, action_id, tools, or expiry", func(t *testing.T) {
		base := func() ScopeClaims {
			return ScopeClaims{
				Sub:      "demo_user",
				Exp:      now.Add(time.Minute).Unix(),
				Aud:      ScopeTokenAudience,
				Typ:      ScopeTokenType,
				ActionID: "act_1",
				Tools:    slices.Clone(ReviewerAllowedTools),
			}
		}
		cases := []struct {
			name   string
			mutate func(*ScopeClaims)
		}{
			{"wrong aud", func(c *ScopeClaims) { c.Aud = "other-mcp" }},
			{"empty aud", func(c *ScopeClaims) { c.Aud = "" }},
			{"wrong typ", func(c *ScopeClaims) { c.Typ = "obo-access" }},
			{"empty typ", func(c *ScopeClaims) { c.Typ = "" }},
			{"blank action_id", func(c *ScopeClaims) { c.ActionID = "  " }},
			{"control char action_id", func(c *ScopeClaims) { c.ActionID = "act\n1" }},
			{"long action_id", func(c *ScopeClaims) { c.ActionID = strings.Repeat("x", 129) }},
			{"empty tools", func(c *ScopeClaims) { c.Tools = nil }},
			{"blank tool entry", func(c *ScopeClaims) { c.Tools = []string{"get_portfolio_snapshot", ""} }},
			{"disallowed tool entry", func(c *ScopeClaims) { c.Tools = []string{"get_portfolio_snapshot", "analyze_equity"} }},
			{"expired", func(c *ScopeClaims) { c.Exp = now.Unix() }},
			{"invalid sub", func(c *ScopeClaims) { c.Sub = "bad/user" }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c := base()
				tc.mutate(&c)
				tok := signRawScopeClaimsForTest(t, validSecret, c)
				if _, _, err := VerifyScopeToken(validSecret, tok, now); err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
			})
		}
	})

	t.Run("rejects legacy token missing aud, typ, action_id, and tools", func(t *testing.T) {
		legacy := signRawScopeClaimsForTest(t, validSecret, map[string]any{
			"sub": "demo_user",
			"exp": now.Add(time.Minute).Unix(),
		})
		if _, _, err := VerifyScopeToken(validSecret, legacy, now); err == nil {
			t.Fatal("expected legacy scope_token without aud/typ/action_id/tools to be rejected")
		}
	})
}

func TestServer_ScopeTokenHeaderOnlyAndToolAllowlist(t *testing.T) {
	now := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
	secret := bytes.Repeat([]byte("r"), MinScopeTokenSecretLen)

	srv := New(Dependencies{
		Store:                   newFakeReadStore(),
		Now:                     func() time.Time { return now },
		EnforceOBOAuth:          true,
		AllowHeadlessIAMCallers: true,
		TokenVerifier: stubVerifier{
			tokens: map[string]CallerPrincipal{
				"obo-demo-user": {Sub: "demo_user", Email: "demo@example.com"},
			},
		},
		ReviewerScopeSecret: secret,
	})
	h := srv.Handler()

	tok, err := MintScopeToken(secret, "demo_user", "act_h11_1", ReviewerAllowedTools, 0, now)
	if err != nil {
		t.Fatalf("MintScopeToken: %v", err)
	}

	postRPC := func(method string, params any, headers map[string]string) *httptest.ResponseRecorder {
		payload := map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  method,
		}
		if params != nil {
			payload["params"] = params
		}
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	t.Run("rejects params.Arguments.scope_token fallback with 401", func(t *testing.T) {
		w := postRPC("tools/call", map[string]any{
			"name":      "get_portfolio_snapshot",
			"arguments": map[string]any{"user_id": "demo_user", "scope_token": tok},
		}, nil)
		if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "AAPL") {
			t.Fatalf("status=%d body=%s, want 401 without portfolio data", w.Code, w.Body.String())
		}
	})

	t.Run("accepts header scope_token for the 3 allowed reviewer tools", func(t *testing.T) {
		allowedCalls := []struct {
			name string
			args map[string]any
		}{
			{"get_portfolio_snapshot", map[string]any{"user_id": "demo_user"}},
			{"calculate_portfolio_drift", map[string]any{"user_id": "demo_user"}},
			{"evaluate_ips_rules", map[string]any{"user_id": "demo_user", "ticker": "BND", "side": "buy", "quantity": 10, "estimated_value_usd": 720}},
		}
		for _, tc := range allowedCalls {
			w := postRPC("tools/call", map[string]any{"name": tc.name, "arguments": tc.args}, map[string]string{
				ReviewerScopeTokenHeader: tok,
			})
			if w.Code != http.StatusOK {
				t.Fatalf("tool %s: status=%d, want 200; body=%s", tc.name, w.Code, w.Body.String())
			}
			var resp rpcResponse
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("tool %s: decode response: %v", tc.name, err)
			}
			if resp.Error != nil {
				t.Fatalf("tool %s: unexpected RPC error: %+v", tc.name, resp.Error)
			}
		}
	})

	t.Run("rejects disallowed tools with JSON-RPC -32003 when authenticated via scope_token", func(t *testing.T) {
		disallowed := []struct {
			name string
			args map[string]any
		}{
			{"draft_rebalance_action", map[string]any{"user_id": "demo_user", "ticker": "BND", "side": "buy", "quantity": 5}},
			{"analyze_equity", map[string]any{"ticker": "AAPL"}},
			{"assess_suitability", map[string]any{"user_id": "demo_user", "ticker": "AAPL"}},
			{"calculate_spending_metrics", map[string]any{"total_income_usd": 10000, "total_outflow_usd": 6000}},
			{"nonexistent_tool", map[string]any{}},
		}
		for _, tc := range disallowed {
			w := postRPC("tools/call", map[string]any{"name": tc.name, "arguments": tc.args}, map[string]string{
				ReviewerScopeTokenHeader: tok,
			})
			if w.Code != http.StatusForbidden {
				t.Fatalf("tool %s: status=%d, want 403; body=%s", tc.name, w.Code, w.Body.String())
			}
			var resp rpcResponse
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("tool %s: decode response: %v", tc.name, err)
			}
			if resp.Error == nil || resp.Error.Code != -32003 || !strings.Contains(resp.Error.Message, "forbidden: scope_token does not permit tool") {
				t.Fatalf("tool %s: got error=%+v, want -32003 forbidden message", tc.name, resp.Error)
			}
		}
	})

	t.Run("does not restrict OBO bearer callers to reviewer allowlist", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{"analyze_equity", map[string]any{"ticker": "AAPL"}},
			{"assess_suitability", map[string]any{"user_id": "demo_user", "ticker": "AAPL"}},
		} {
			w := postRPC("tools/call", map[string]any{"name": tc.name, "arguments": tc.args}, map[string]string{
				"Authorization": "Bearer obo-demo-user",
			})
			if w.Code != http.StatusOK {
				t.Fatalf("OBO tool %s: status=%d, want 200; body=%s", tc.name, w.Code, w.Body.String())
			}
			var resp rpcResponse
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("OBO tool %s: decode response: %v", tc.name, err)
			}
			if resp.Error != nil {
				t.Fatalf("OBO tool %s: unexpected RPC error: %+v", tc.name, resp.Error)
			}
		}
	})

	t.Run("initialize, ping, and tools/list continue working without scope_token", func(t *testing.T) {
		for _, method := range []string{"initialize", "ping", "tools/list"} {
			w := postRPC(method, nil, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("method %s: status=%d, want 200; body=%s", method, w.Code, w.Body.String())
			}
		}
	})

	t.Run("tool schemas omit scope_token property", func(t *testing.T) {
		spec := srv.ToolSpec()
		for _, td := range spec.Tools {
			props, _ := td.InputSchema["properties"].(map[string]any)
			if _, exists := props["scope_token"]; exists {
				t.Fatalf("tool %s schema still exposes scope_token property", td.Name)
			}
		}
		raw, err := json.Marshal(spec)
		if err != nil {
			t.Fatalf("marshal ToolSpec: %v", err)
		}
		if strings.Contains(string(raw), "scope_token") {
			t.Fatalf("ToolSpec JSON still mentions scope_token: %s", raw)
		}
	})

	t.Run("server with short ReviewerScopeSecret rejects headless call with 401", func(t *testing.T) {
		shortSecret := bytes.Repeat([]byte("z"), MinScopeTokenSecretLen-1)
		weakSrv := New(Dependencies{
			Store:                   newFakeReadStore(),
			Now:                     func() time.Time { return now },
			EnforceOBOAuth:          true,
			AllowHeadlessIAMCallers: true,
			TokenVerifier:           stubVerifier{},
			ReviewerScopeSecret:     shortSecret,
		})
		forged := signRawScopeClaimsForTest(t, shortSecret, ScopeClaims{
			Sub:      "demo_user",
			Exp:      now.Add(time.Minute).Unix(),
			Aud:      ScopeTokenAudience,
			Typ:      ScopeTokenType,
			ActionID: "act_1",
			Tools:    ReviewerAllowedTools,
		})
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": "get_portfolio_snapshot", "arguments": map[string]any{}},
		})
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set(ReviewerScopeTokenHeader, forged)
		w := httptest.NewRecorder()
		weakSrv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status=%d, want 401 for short configured secret", w.Code)
		}
	})
}
