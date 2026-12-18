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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/market"
)

func TestRecomputeActionValuation_MarketAndLimitOrders(t *testing.T) {
	var gotKey string
	quoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("APCA-API-KEY-ID")
		_, _ = w.Write([]byte(`{"symbol":"SPY","trade":{"p":600.0}}`))
	}))
	defer quoteSrv.Close()

	strictQuotes := market.NewAlpacaQuoteClient(market.AlpacaQuoteConfig{
		BaseURL:           quoteSrv.URL,
		AllowMockFallback: false,
		HTTPClient:        quoteSrv.Client(),
	})

	ms := newMockStore()
	seedComplianceStore(ms)
	srv := &Server{
		Store:        ms,
		Alpaca:       &fakeAlpacaExecutor{},
		Quotes:       strictQuotes,
		BrokerCipher: newTestBrokerCipher(),
	}

	// 1. Without user BYO creds, market-order valuation must fail closed (never $100 mock).
	action := &contracts.ProposedAction{
		ActionID:  "act_mkt_1",
		UserID:    "demo_user",
		Ticker:    "SPY",
		Side:      contracts.ActionSideBuy,
		Quantity:  50,
		OrderType: contracts.OrderTypeMarket,
	}
	if err := srv.recomputeActionValuation(context.Background(), action); err == nil {
		t.Fatal("expected market-order valuation to fail closed without BYO creds in strict mode")
	}

	// 2. Limit orders still succeed without live quote credentials.
	lp := 595.0
	limitAction := &contracts.ProposedAction{
		ActionID:      "act_lmt_1",
		UserID:        "demo_user",
		Ticker:        "SPY",
		Side:          contracts.ActionSideBuy,
		Quantity:      10,
		OrderType:     contracts.OrderTypeLimit,
		LimitPriceUSD: &lp,
	}
	if err := srv.recomputeActionValuation(context.Background(), limitAction); err != nil {
		t.Fatalf("expected limit order valuation to succeed without quotes, got %v", err)
	}
	if limitAction.EstimatedValueUSD == nil || *limitAction.EstimatedValueUSD != 5950.0 {
		t.Fatalf("limit order valuation = %v, want 5950", limitAction.EstimatedValueUSD)
	}

	// 3. Once user connects BYO Alpaca key, market-order valuation uses their live quote ($600, not $100 mock).
	seedUserBrokerCreds(ms, "demo_user", "PKBYOQUOTE1234", "byo-quote-secret")
	if err := srv.recomputeActionValuation(context.Background(), action); err != nil {
		t.Fatalf("expected BYO live quote valuation to succeed, got %v", err)
	}
	if gotKey != "PKBYOQUOTE1234" {
		t.Errorf("expected BYO key header PKBYOQUOTE1234, got %q", gotKey)
	}
	if action.EstimatedPriceUSD == nil || *action.EstimatedPriceUSD != 600.0 {
		t.Errorf("estimated_price_usd = %v, want 600.0", action.EstimatedPriceUSD)
	}
	if action.EstimatedValueUSD == nil || *action.EstimatedValueUSD != 30000.0 {
		t.Errorf("estimated_value_usd = %v, want 30000.0", action.EstimatedValueUSD)
	}
}

func TestRecomputeActionValuation_LimitSell(t *testing.T) {
	t.Run("uses max(limit_price, live_quote) for limit sell", func(t *testing.T) {
		srv := &Server{Quotes: defaultTestQuotes()} // AAPL = 200
		lowLimit := 1.0
		actLow := &contracts.ProposedAction{
			Ticker: "AAPL", Side: contracts.ActionSideSell, Quantity: 10,
			OrderType: contracts.OrderTypeLimit, LimitPriceUSD: &lowLimit,
		}
		if err := srv.recomputeActionValuation(context.Background(), actLow); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if *actLow.EstimatedPriceUSD != 200.0 || *actLow.EstimatedValueUSD != 2000.0 {
			t.Fatalf("got price=%v val=%v, want 200/2000", *actLow.EstimatedPriceUSD, *actLow.EstimatedValueUSD)
		}

		highLimit := 250.0
		actHigh := &contracts.ProposedAction{
			Ticker: "AAPL", Side: contracts.ActionSideSell, Quantity: 10,
			OrderType: contracts.OrderTypeLimit, LimitPriceUSD: &highLimit,
		}
		if err := srv.recomputeActionValuation(context.Background(), actHigh); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if *actHigh.EstimatedPriceUSD != 250.0 || *actHigh.EstimatedValueUSD != 2500.0 {
			t.Fatalf("got price=%v val=%v, want 250/2500", *actHigh.EstimatedPriceUSD, *actHigh.EstimatedValueUSD)
		}
	})

	t.Run("fails closed in RequireIAP mode when quote unavailable or nil", func(t *testing.T) {
		lp := 100.0
		for _, tc := range []struct {
			name   string
			quotes market.QuoteProvider
		}{
			{"nil quotes", nil},
			{"quote error", &staticQuoteProvider{err: errors.New("upstream down")}},
			{"non-positive quote", &staticQuoteProvider{prices: map[string]float64{"AAPL": 0}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := &Server{RequireIAP: true, Quotes: tc.quotes}
				act := &contracts.ProposedAction{
					Ticker: "AAPL", Side: contracts.ActionSideSell, Quantity: 5,
					OrderType: contracts.OrderTypeLimit, LimitPriceUSD: &lp,
				}
				if err := srv.recomputeActionValuation(context.Background(), act); err == nil {
					t.Fatal("expected error in RequireIAP mode")
				}
			})
		}
	})

	t.Run("fails closed on decrypt or store error without falling back to shared quote key", func(t *testing.T) {
		ms := newMockStore()
		seedUserBrokerCreds(ms, "demo_user", "PKBYO1234", "byo-secret")
		fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"trade":{"p":999.0}}`))
		}))
		defer fallbackSrv.Close()
		srv := &Server{
			Store: ms,
			Quotes: market.NewAlpacaQuoteClient(market.AlpacaQuoteConfig{
				APIKeyID:   "PKSHARED",
				APISecret:  "SECSHARED",
				BaseURL:    fallbackSrv.URL,
				HTTPClient: fallbackSrv.Client(),
			}),
			BrokerCipher: newTestBrokerCipher(),
		}
		ms.brokerCreds["demo_user"].EncryptedPayload = "corrupted-ciphertext"
		if _, err := srv.fetchAuthoritativeQuote(context.Background(), "demo_user", "SPY"); err == nil || !strings.Contains(err.Error(), "could not be decrypted") {
			t.Fatalf("expected decrypt failure, got %v", err)
		}
		ms.failAll = true
		if _, err := srv.fetchAuthoritativeQuote(context.Background(), "demo_user", "SPY"); err == nil || !strings.Contains(err.Error(), "failed to load stored Alpaca paper credentials") || strings.Contains(err.Error(), "mock upstream error") {
			t.Fatalf("expected sanitized store failure, got %v", err)
		}
	})

	t.Run("keeps limit_price in non-IAP mode when quote provider is nil", func(t *testing.T) {
		lp := 100.0
		srv := &Server{RequireIAP: false, Quotes: nil}
		act := &contracts.ProposedAction{
			Ticker: "AAPL", Side: contracts.ActionSideSell, Quantity: 5,
			OrderType: contracts.OrderTypeLimit, LimitPriceUSD: &lp,
		}
		if err := srv.recomputeActionValuation(context.Background(), act); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if *act.EstimatedPriceUSD != 100.0 || *act.EstimatedValueUSD != 500.0 {
			t.Fatalf("got price=%v val=%v, want 100/500", *act.EstimatedPriceUSD, *act.EstimatedValueUSD)
		}
	})
}
