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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestTokenInfoVerifier(t *testing.T, handler http.HandlerFunc, cfg TokenInfoVerifierConfig, nowFn func() time.Time) *GoogleTokenInfoVerifier {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cfg.HTTPClient = srv.Client()
	v := NewGoogleTokenInfoVerifier(cfg)
	v.tokenInfoURL = srv.URL
	if nowFn != nil {
		v.nowFn = nowFn
	}
	return v
}

func TestGoogleTokenInfoVerifier_UsesPostFormBodyNotQueryString(t *testing.T) {
	now := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
	const secretToken = "test-opaque-token+with=chars&more"

	v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.RawQuery != "" || strings.Contains(r.RequestURI, secretToken) {
			t.Errorf("token leaked into URL query: %q", r.RequestURI)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			t.Errorf("Content-Type = %q, want application/x-www-form-urlencoded", ct)
		}
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		vals, err := url.ParseQuery(string(rawBody))
		if err != nil {
			t.Fatalf("parse form body: %v", err)
		}
		if got := vals.Get("access_token"); got != secretToken {
			t.Errorf("access_token = %q, want %q", got, secretToken)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sub":            "107691503500061507151",
			"email":          "User@Example.com",
			"email_verified": "true",
			"scope":          "openid https://www.googleapis.com/auth/userinfo.email",
			"exp":            strconv.FormatInt(now.Add(time.Hour).Unix(), 10),
		})
	}, TokenInfoVerifierConfig{}, func() time.Time { return now })

	p, err := v.VerifyAccessToken(context.Background(), secretToken)
	if err != nil {
		t.Fatalf("VerifyAccessToken: %v", err)
	}
	if p.Sub != "107691503500061507151" || p.Email != "user@example.com" {
		t.Fatalf("unexpected principal: %+v", p)
	}
}

func TestGoogleTokenInfoVerifier_EmailVerified(t *testing.T) {
	now := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
	exp := strconv.FormatInt(now.Add(10*time.Minute).Unix(), 10)

	cases := []struct {
		name    string
		field   string
		wantErr bool
	}{
		{name: "string true", field: `"email_verified":"true"`, wantErr: false},
		{name: "bool true", field: `"email_verified":true`, wantErr: false},
		{name: "string false", field: `"email_verified":"false"`, wantErr: true},
		{name: "bool false", field: `"email_verified":false`, wantErr: true},
		{name: "omitted", field: ``, wantErr: true},
		{name: "null", field: `"email_verified":null`, wantErr: true},
		{name: "string uppercase", field: `"email_verified":"TRUE"`, wantErr: true},
		{name: "number one", field: `"email_verified":1`, wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			extra := ""
			if tc.field != "" {
				extra = "," + tc.field
			}
			body := fmt.Sprintf(`{"sub":"12345","email":"u@example.com","scope":"openid https://www.googleapis.com/auth/userinfo.email","exp":%q%s}`, exp, extra)
			v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			}, TokenInfoVerifierConfig{}, func() time.Time { return now })

			_, err := v.VerifyAccessToken(context.Background(), "tok-"+tc.name)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestGoogleTokenInfoVerifier_AllowedClientIDs(t *testing.T) {
	now := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
	exp := strconv.FormatInt(now.Add(10*time.Minute).Unix(), 10)

	cases := []struct {
		name    string
		allowed []string
		aud     string
		azp     string
		wantErr bool
	}{
		{name: "empty allowlist permits arbitrary client", allowed: nil, aud: "any-client", azp: "any-azp", wantErr: false},
		{name: "empty allowlist permits omitted claims", allowed: nil, aud: "", azp: "", wantErr: false},
		{name: "aud matches without azp", allowed: []string{"client-a"}, aud: "client-a", azp: "", wantErr: false},
		{name: "aud and azp both match same", allowed: []string{"client-a"}, aud: "client-a", azp: "client-a", wantErr: false},
		{name: "aud and azp match different allowed", allowed: []string{"client-a", "client-b"}, aud: "client-a", azp: "client-b", wantErr: false},
		{name: "azp matches when aud empty", allowed: []string{"client-a"}, aud: "", azp: "client-a", wantErr: false},
		{name: "aud mismatch rejected", allowed: []string{"client-a"}, aud: "client-evil", azp: "client-a", wantErr: true},
		{name: "azp mismatch rejected even when aud matches", allowed: []string{"client-a"}, aud: "client-a", azp: "client-evil", wantErr: true},
		{name: "both empty rejected when allowlist set", allowed: []string{"client-a"}, aud: "", azp: "", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"sub":            "12345",
					"email":          "u@example.com",
					"email_verified": "true",
					"scope":          "openid https://www.googleapis.com/auth/userinfo.email",
					"aud":            tc.aud,
					"azp":            tc.azp,
					"exp":            exp,
				})
			}, TokenInfoVerifierConfig{AllowedClientIDs: tc.allowed}, func() time.Time { return now })

			_, err := v.VerifyAccessToken(context.Background(), "tok-"+tc.name)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestGoogleTokenInfoVerifier_RequiredScopes(t *testing.T) {
	now := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
	exp := strconv.FormatInt(now.Add(10*time.Minute).Unix(), 10)

	cases := []struct {
		name     string
		required []string
		granted  string
		wantErr  bool
	}{
		{name: "default scopes present with extra", required: nil, granted: "openid https://www.googleapis.com/auth/userinfo.email profile", wantErr: false},
		{name: "default missing openid", required: nil, granted: "https://www.googleapis.com/auth/userinfo.email", wantErr: true},
		{name: "default missing userinfo.email", required: nil, granted: "openid email", wantErr: true},
		{name: "custom scopes present", required: []string{"openid", "custom.read"}, granted: "custom.read openid", wantErr: false},
		{name: "custom scope missing", required: []string{"openid", "custom.read"}, granted: "openid", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"sub":            "12345",
					"email":          "u@example.com",
					"email_verified": "true",
					"scope":          tc.granted,
					"exp":            exp,
				})
			}, TokenInfoVerifierConfig{RequiredScopes: tc.required}, func() time.Time { return now })

			_, err := v.VerifyAccessToken(context.Background(), "tok-"+tc.name)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestGoogleTokenInfoVerifier_ExpiryAndCacheClamping(t *testing.T) {
	t.Run("clamps cache TTL to token exp when shorter than 5m", func(t *testing.T) {
		cur := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
		tokenExp := cur.Add(90 * time.Second)
		var calls atomic.Int32

		v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":            "12345",
				"email":          "u@example.com",
				"email_verified": true,
				"scope":          "openid https://www.googleapis.com/auth/userinfo.email",
				"exp":            tokenExp.Unix(), // JSON number
			})
		}, TokenInfoVerifierConfig{CacheTTL: 5 * time.Minute}, func() time.Time { return cur })

		if _, err := v.VerifyAccessToken(context.Background(), "short-tok"); err != nil {
			t.Fatalf("initial verify: %v", err)
		}
		cur = cur.Add(60 * time.Second)
		if _, err := v.VerifyAccessToken(context.Background(), "short-tok"); err != nil {
			t.Fatalf("cached verify: %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("calls = %d, want 1 before tokenExp", calls.Load())
		}
		cur = tokenExp
		if _, err := v.VerifyAccessToken(context.Background(), "short-tok"); err == nil {
			t.Fatal("expected expired error at tokenExp")
		}
		if calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2 after tokenExp", calls.Load())
		}
	})

	t.Run("clamps cache TTL to 5m when token exp is farther out", func(t *testing.T) {
		cur := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
		tokenExp := cur.Add(time.Hour)
		var calls atomic.Int32

		v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":            "12345",
				"email":          "u@example.com",
				"email_verified": "true",
				"scope":          "openid https://www.googleapis.com/auth/userinfo.email",
				"exp":            strconv.FormatInt(tokenExp.Unix(), 10),
			})
		}, TokenInfoVerifierConfig{CacheTTL: 5 * time.Minute}, func() time.Time { return cur })

		if _, err := v.VerifyAccessToken(context.Background(), "long-tok"); err != nil {
			t.Fatalf("initial verify: %v", err)
		}
		cur = cur.Add(4*time.Minute + 59*time.Second)
		if _, err := v.VerifyAccessToken(context.Background(), "long-tok"); err != nil {
			t.Fatalf("cached verify: %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("calls = %d, want 1 before 5m TTL", calls.Load())
		}
		cur = cur.Add(time.Second)
		if _, err := v.VerifyAccessToken(context.Background(), "long-tok"); err != nil {
			t.Fatalf("refetch verify: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2 at 5m TTL", calls.Load())
		}
	})

	t.Run("expires_in fallback when exp is omitted", func(t *testing.T) {
		cur := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
		var calls atomic.Int32

		v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":            "12345",
				"email":          "u@example.com",
				"email_verified": "true",
				"scope":          "openid https://www.googleapis.com/auth/userinfo.email",
				"expires_in":     "45",
			})
		}, TokenInfoVerifierConfig{CacheTTL: 5 * time.Minute}, func() time.Time { return cur })

		if _, err := v.VerifyAccessToken(context.Background(), "fb-tok"); err != nil {
			t.Fatalf("initial verify: %v", err)
		}
		cur = cur.Add(44 * time.Second)
		if _, err := v.VerifyAccessToken(context.Background(), "fb-tok"); err != nil {
			t.Fatalf("cached verify: %v", err)
		}
		if calls.Load() != 1 {
			t.Fatalf("calls = %d, want 1", calls.Load())
		}
		cur = cur.Add(time.Second)
		if _, err := v.VerifyAccessToken(context.Background(), "fb-tok"); err != nil {
			t.Fatalf("refetch verify: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("calls = %d, want 2 after expires_in elapsed", calls.Load())
		}
	})

	t.Run("rejects missing, invalid, or expired exp and expires_in", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
		cases := []struct {
			name   string
			fields map[string]any
		}{
			{name: "past exp", fields: map[string]any{"exp": strconv.FormatInt(now.Add(-time.Second).Unix(), 10)}},
			{name: "exp equal to now", fields: map[string]any{"exp": strconv.FormatInt(now.Unix(), 10)}},
			{name: "invalid exp", fields: map[string]any{"exp": "not-a-timestamp"}},
			{name: "missing both", fields: map[string]any{}},
			{name: "zero expires_in", fields: map[string]any{"expires_in": "0"}},
			{name: "negative expires_in", fields: map[string]any{"expires_in": -10}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				payload := map[string]any{
					"sub":            "12345",
					"email":          "u@example.com",
					"email_verified": "true",
					"scope":          "openid https://www.googleapis.com/auth/userinfo.email",
				}
				for k, val := range tc.fields {
					payload[k] = val
				}
				v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, _ *http.Request) {
					_ = json.NewEncoder(w).Encode(payload)
				}, TokenInfoVerifierConfig{}, func() time.Time { return now })

				if _, err := v.VerifyAccessToken(context.Background(), "tok-"+tc.name); err == nil {
					t.Fatal("expected error, got nil")
				}
			})
		}
	})
}

func TestGoogleTokenInfoVerifier_DisablesRedirectsAndRedactsTokenInErrors(t *testing.T) {
	t.Run("does not follow redirects", func(t *testing.T) {
		var redirectTargetCalls atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			redirectTargetCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()

		v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}, TokenInfoVerifierConfig{}, nil)

		if _, err := v.VerifyAccessToken(context.Background(), "redir-token"); err == nil {
			t.Fatal("expected error on redirect response")
		}
		if redirectTargetCalls.Load() != 0 {
			t.Fatalf("redirect target was called %d times, want 0", redirectTargetCalls.Load())
		}
	})

	t.Run("never echoes raw token in HTTP error strings", func(t *testing.T) {
		const rawToken = "test-sensitive-opaque-token-value"
		bodies := []string{
			"rejected token: " + rawToken,
			fmt.Sprintf(`{"error":"invalid_token","error_description":"bad token %s"}`, rawToken),
			fmt.Sprintf(`{"error":"bad_%s"}`, rawToken),
		}
		for i, body := range bodies {
			v := newTestTokenInfoVerifier(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(body))
			}, TokenInfoVerifierConfig{}, nil)

			_, err := v.VerifyAccessToken(context.Background(), rawToken)
			if err == nil {
				t.Fatalf("case %d: expected error", i)
			}
			if strings.Contains(err.Error(), rawToken) {
				t.Fatalf("case %d: error leaked raw token: %v", i, err)
			}
		}
	})
}
