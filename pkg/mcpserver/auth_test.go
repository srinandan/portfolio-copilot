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
		if r.Header.Get("Authorization") != "Bearer good-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sub":"107691503500061507151","email":"User@Example.com"}`))
	}))
	defer fakeGoogle.Close()

	v := NewGoogleUserInfoVerifier(fakeGoogle.Client())
	v.userInfoURL = fakeGoogle.URL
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
		t.Fatalf("expected 1 upstream userinfo call (cached), got %d", calls.Load())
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

	t.Run("allows headless IAM reviewer caller when AllowHeadlessIAMCallers is true", func(t *testing.T) {
		w := callSnapshot(h, "", "107691503500061507151")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "VTI") {
			t.Fatalf("expected headless reviewer read to succeed, status=%d body=%s", w.Code, w.Body.String())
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
