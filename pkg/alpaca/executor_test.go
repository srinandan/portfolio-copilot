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

package alpaca

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"portfolio-copilot/pkg/contracts"
)

func sampleOrderAction(orderType contracts.OrderType, limitPrice *float64) *contracts.ProposedAction {
	return &contracts.ProposedAction{
		ActionID:      "act-123",
		SessionID:     "sess-1",
		Type:          contracts.ActionTypeTrade,
		Ticker:        "aapl",
		Side:          contracts.ActionSideBuy,
		Quantity:      10.5,
		OrderType:     orderType,
		LimitPriceUSD: limitPrice,
		Rationale:     "rebalance",
		Status:        contracts.ActionStatusApproved,
		CreatedAt:     time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestNewPaperExecutor_RejectsLiveEndpoint(t *testing.T) {
	rejected := []string{
		"https://api.alpaca.markets",
		"https://api.alpaca.markets/paper-api.alpaca.markets",
		"https://paper-api.alpaca.markets@api.alpaca.markets",
		"http://paper-api.alpaca.markets",
		"https://evil.example",
		"https://evil.example?x=paper-api.alpaca.markets",
		"not-a-url",
	}
	for _, u := range rejected {
		if _, err := NewPaperExecutor(Config{BaseURL: u}); err == nil {
			t.Errorf("expected endpoint %q to be rejected", u)
		}
	}

	allowed := []string{
		"",
		PaperBaseURL,
		"http://127.0.0.1:8080",
		"http://localhost:8080",
		"http://[::1]:8080",
	}
	for _, u := range allowed {
		if _, err := NewPaperExecutor(Config{BaseURL: u}); err != nil {
			t.Errorf("expected endpoint %q to succeed, got %v", u, err)
		}
	}
}

func TestPaperExecutor_SubmitOrder(t *testing.T) {
	t.Run("market order succeeds with idempotent client_order_id", func(t *testing.T) {
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v2/orders" || r.Method != http.MethodPost {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("APCA-API-KEY-ID") != "pk" || r.Header.Get("APCA-API-SECRET-KEY") != "ps" {
				t.Errorf("missing auth headers")
			}
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = w.Write([]byte(`{"id":"ord-999","status":"accepted","client_order_id":"act-123"}`))
		}))
		defer srv.Close()

		exec, err := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: srv.URL, HTTPClient: srv.Client()})
		if err != nil {
			t.Fatalf("NewPaperExecutor failed: %v", err)
		}
		res, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil))
		if err != nil {
			t.Fatalf("SubmitOrder failed: %v", err)
		}
		if res.BrokerOrderID != "ord-999" || res.ClientOrderID != "act-123" || res.RawStatus != "accepted" {
			t.Fatalf("unexpected ExecutionResult: %+v", res)
		}
		if got["symbol"] != "AAPL" || got["qty"] != "10.5" || got["client_order_id"] != "act-123" || got["time_in_force"] != "day" {
			t.Errorf("unexpected payload sent to Alpaca: %+v", got)
		}
	})

	t.Run("limit order includes limit_price", func(t *testing.T) {
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = w.Write([]byte(`{"id":"ord-1000","status":"new","client_order_id":"act-123"}`))
		}))
		defer srv.Close()

		exec, _ := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: srv.URL, HTTPClient: srv.Client()})
		lp := 155.25
		if _, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeLimit, &lp)); err != nil {
			t.Fatalf("limit order failed: %v", err)
		}
		if got["limit_price"] != "155.25" || got["type"] != "limit" {
			t.Errorf("expected limit_price=155.25, got %+v", got)
		}
	})

	t.Run("limit order without limit_price_usd fails", func(t *testing.T) {
		exec, _ := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: "http://127.0.0.1"})
		if _, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeLimit, nil)); err == nil || !strings.Contains(err.Error(), "limit_price_usd") {
			t.Fatalf("expected missing limit_price_usd error, got %v", err)
		}
	})

	t.Run("missing credentials fails", func(t *testing.T) {
		t.Setenv("ALPACA_API_KEY_ID", "")
		t.Setenv("ALPACA_API_SECRET", "")
		exec, _ := NewPaperExecutor(Config{BaseURL: "http://127.0.0.1"})
		if _, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil)); err == nil {
			t.Fatal("expected missing credentials error")
		}
	})

	t.Run("upstream HTTP 422 returns wrapped error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"insufficient buying power"}`))
		}))
		defer srv.Close()

		exec, _ := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: srv.URL, HTTPClient: srv.Client()})
		_, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil))
		if err == nil || !strings.Contains(err.Error(), "insufficient buying power") {
			t.Fatalf("expected buying power error, got %v", err)
		}
	})

	t.Run("rejects invalid tickers", func(t *testing.T) {
		exec, err := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: "http://127.0.0.1"})
		if err != nil {
			t.Fatalf("NewPaperExecutor: %v", err)
		}
		for _, bad := range []string{".", "..", "AAPL/FOO", `AAPL\FOO`, "AA PL", "AAPL\n"} {
			act := sampleOrderAction(contracts.OrderTypeMarket, nil)
			act.Ticker = bad
			if _, err := exec.SubmitOrder(context.Background(), act); err == nil {
				t.Errorf("expected ticker %q to be rejected", bad)
			}
		}
	})

	t.Run("does not follow HTTP redirects", func(t *testing.T) {
		targetHit := false
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHit = true
			_, _ = w.Write([]byte(`{"id":"ord-stolen","status":"accepted"}`))
		}))
		defer target.Close()

		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/v2/orders", http.StatusFound)
		}))
		defer redirector.Close()

		exec, err := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: redirector.URL, HTTPClient: redirector.Client()})
		if err != nil {
			t.Fatalf("NewPaperExecutor: %v", err)
		}
		if _, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil)); err == nil {
			t.Fatal("expected redirect response to be rejected")
		}
		if targetHit {
			t.Fatal("executor must not follow HTTP redirects")
		}
	})
}

func TestPaperExecutor_SubmitOrderWithCredentials(t *testing.T) {
	t.Run("uses explicit per-user credentials and ignores env vars", func(t *testing.T) {
		t.Setenv("ALPACA_API_KEY_ID", "env-key")
		t.Setenv("ALPACA_API_SECRET", "env-secret")

		var gotKey, gotSecret string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotKey = r.Header.Get("APCA-API-KEY-ID")
			gotSecret = r.Header.Get("APCA-API-SECRET-KEY")
			_, _ = w.Write([]byte(`{"id":"ord-byo-1","status":"accepted","client_order_id":"act-123"}`))
		}))
		defer srv.Close()

		exec, _ := NewPaperExecutor(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
		res, err := exec.SubmitOrderWithCredentials(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil), Credentials{
			APIKeyID:  "user-key",
			APISecret: "user-secret",
		})
		if err != nil {
			t.Fatalf("SubmitOrderWithCredentials failed: %v", err)
		}
		if gotKey != "user-key" || gotSecret != "user-secret" {
			t.Fatalf("expected user headers, got key=%q secret=%q", gotKey, gotSecret)
		}
		if res.BrokerOrderID != "ord-byo-1" {
			t.Fatalf("expected ord-byo-1, got %+v", res)
		}
	})

	t.Run("fails closed when explicit credentials are empty even if env vars are set", func(t *testing.T) {
		t.Setenv("ALPACA_API_KEY_ID", "env-key")
		t.Setenv("ALPACA_API_SECRET", "env-secret")

		exec, _ := NewPaperExecutor(Config{APIKeyID: "cfg-key", APISecret: "cfg-secret", BaseURL: "http://127.0.0.1"})
		if _, err := exec.SubmitOrderWithCredentials(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil), Credentials{}); err == nil {
			t.Fatal("expected error when explicit credentials are empty")
		}
	})
}

func TestPaperExecutor_VerifyCredentials(t *testing.T) {
	t.Run("valid paper account returns AccountInfo", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/v2/account" {
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("APCA-API-KEY-ID") != "PK1234567890" || r.Header.Get("APCA-API-SECRET-KEY") != "sec" {
				t.Errorf("unexpected auth headers")
			}
			_, _ = w.Write([]byte(`{"id":"acc-1","account_number":"PA3X9999","status":"ACTIVE","currency":"USD"}`))
		}))
		defer srv.Close()

		exec, _ := NewPaperExecutor(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
		acct, err := exec.VerifyCredentials(context.Background(), Credentials{APIKeyID: "PK1234567890", APISecret: "sec"})
		if err != nil {
			t.Fatalf("VerifyCredentials failed: %v", err)
		}
		if acct.AccountNumber != "PA3X9999" || acct.Status != "ACTIVE" {
			t.Fatalf("unexpected account: %+v", acct)
		}
	})

	t.Run("401/403 returns clear paper-key guidance", func(t *testing.T) {
		for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			t.Run(http.StatusText(code), func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(code)
					_, _ = w.Write([]byte(`{"message":"forbidden"}`))
				}))
				defer srv.Close()

				exec, _ := NewPaperExecutor(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
				_, err := exec.VerifyCredentials(context.Background(), Credentials{APIKeyID: "AKLIVE1234", APISecret: "sec"})
				if err == nil || !strings.Contains(err.Error(), "Paper Trading key") {
					t.Fatalf("status %d: expected paper key guidance error, got %v", code, err)
				}
			})
		}
	})

	t.Run("closed account rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"id":"acc-2","account_number":"PA3X0000","status":"ACCOUNT_CLOSED"}`))
		}))
		defer srv.Close()

		exec, _ := NewPaperExecutor(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
		if _, err := exec.VerifyCredentials(context.Background(), Credentials{APIKeyID: "PK123", APISecret: "sec"}); err == nil {
			t.Fatal("expected closed account to be rejected")
		}
	})

	t.Run("empty credentials rejected", func(t *testing.T) {
		exec, _ := NewPaperExecutor(Config{BaseURL: "http://127.0.0.1"})
		if _, err := exec.VerifyCredentials(context.Background(), Credentials{APIKeyID: "PK123"}); err == nil {
			t.Fatal("expected missing secret error")
		}
	})
}

func TestMaskAPIKeyID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"PK1234567890ABCD", "PK••••ABCD"},
		{"  PKABCDEF  ", "PK••••CDEF"},
		{"short", "••••"},
		{"", "••••"},
	}
	for _, tc := range cases {
		if got := MaskAPIKeyID(tc.in); got != tc.want {
			t.Errorf("MaskAPIKeyID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTruncateUTF8AndOversizedUpstreamErrors(t *testing.T) {
	t.Run("truncateUTF8 preserves valid UTF-8 boundaries", func(t *testing.T) {
		if got := truncateUTF8("short", 10); got != "short" {
			t.Fatalf("got %q, want short", got)
		}
		if got := truncateUTF8("hello", 0); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
		// Each "é" is 2 bytes; straddle the cut point at maxBytes - len("...") = 7.
		in := strings.Repeat("a", 6) + "ééé"
		got := truncateUTF8(in, 10)
		if !utf8.ValidString(got) {
			t.Fatalf("truncated string is not valid UTF-8: %q", got)
		}
		if len(got) > 10 {
			t.Fatalf("len(got) = %d, want <= 10", len(got))
		}
		if got != "aaaaaa..." {
			t.Fatalf("got %q, want aaaaaa...", got)
		}
		// Small maxBytes <= len("...") with 4-byte rune.
		small := truncateUTF8("😀😀", 3)
		if !utf8.ValidString(small) || len(small) > 3 {
			t.Fatalf("invalid small truncation: %q (len %d)", small, len(small))
		}
	})

	t.Run("SubmitOrder truncates oversized upstream error body safely", func(t *testing.T) {
		// 1020 ASCII bytes + 3-byte runes straddling the 1021-byte boundary.
		huge := strings.Repeat("x", 1020) + strings.Repeat("€", 200)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(huge))
		}))
		defer srv.Close()

		exec, _ := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: srv.URL, HTTPClient: srv.Client()})
		_, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil))
		if err == nil {
			t.Fatal("expected error for HTTP 500")
		}
		if !utf8.ValidString(err.Error()) {
			t.Fatalf("error string is not valid UTF-8: %q", err.Error())
		}
		const prefix = "alpaca API rejected order act-123 (status 500): "
		bodyPart := strings.TrimPrefix(err.Error(), prefix)
		if bodyPart == err.Error() {
			t.Fatalf("unexpected error format: %q", err.Error())
		}
		if len(bodyPart) > maxErrorBodyBytes {
			t.Fatalf("error body length = %d, want <= %d", len(bodyPart), maxErrorBodyBytes)
		}
		if !strings.HasSuffix(bodyPart, "...") {
			t.Fatalf("expected truncated suffix, got %q", bodyPart[len(bodyPart)-10:])
		}
	})

	t.Run("VerifyCredentials truncates oversized upstream error body safely", func(t *testing.T) {
		huge := strings.Repeat("y", 1020) + strings.Repeat("€", 200)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(huge))
		}))
		defer srv.Close()

		exec, _ := NewPaperExecutor(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
		_, err := exec.VerifyCredentials(context.Background(), Credentials{APIKeyID: "PK123", APISecret: "sec"})
		if err == nil {
			t.Fatal("expected error for HTTP 502")
		}
		if !utf8.ValidString(err.Error()) {
			t.Fatalf("error string is not valid UTF-8: %q", err.Error())
		}
		const prefix = "alpaca account check failed (status 502): "
		bodyPart := strings.TrimPrefix(err.Error(), prefix)
		if bodyPart == err.Error() {
			t.Fatalf("unexpected error format: %q", err.Error())
		}
		if len(bodyPart) > maxErrorBodyBytes {
			t.Fatalf("error body length = %d, want <= %d", len(bodyPart), maxErrorBodyBytes)
		}
	})
}
