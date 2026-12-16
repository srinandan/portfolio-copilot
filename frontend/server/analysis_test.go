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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/market"
)

type fakeFundamentalsProvider struct {
	snap *contracts.FundamentalsSnapshot
	err  error
}

func (f *fakeFundamentalsProvider) GetFundamentals(_ context.Context, _ string) (*contracts.FundamentalsSnapshot, error) {
	return f.snap, f.err
}

type fakeQuoteProvider struct {
	price float64
	err   error
}

func (f *fakeQuoteProvider) GetQuote(_ context.Context, _ string) (float64, error) {
	return f.price, f.err
}

func analysisRouter(srv *Server) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/analysis/equity", srv.HandleAnalyzeEquity)
	return r
}

func seedIPSAndHoldings(ms *mockStore, userID string) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	total := 100000.0
	ms.ips[userID] = &contracts.InvestmentPolicyStatement{
		IPSID:            "ips-1",
		UserID:           userID,
		Version:          1,
		Status:           contracts.IPSStatusActive,
		EffectiveDate:    "2026-01-01",
		RiskTolerance:    contracts.RiskToleranceModerate,
		TimeHorizonYears: 10,
		TargetAllocation: []contracts.AllocationBand{
			{AssetClass: "US Equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
			{AssetClass: "Fixed Income", TargetPercent: 40, MinPercent: 30, MaxPercent: 50},
		},
		Constraints: contracts.Constraints{ConcentrationLimitPercent: 25.0},
		CreatedAt:   now,
	}
	ms.holdings[userID] = &contracts.HoldingsSnapshot{
		UserID: userID,
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "VOO", Quantity: 100, AssetClass: "US Equity", MarketValueUSD: 50000},
			{Ticker: "BND", Quantity: 500, AssetClass: "Fixed Income", MarketValueUSD: 50000},
		},
		TotalValueUSD: &total,
	}
}

func TestHandleAnalyzeEquity(t *testing.T) {
	t.Run("missing ticker returns 400", func(t *testing.T) {
		srv := &Server{Store: newMockStore(), Fundamentals: market.NewMockFundamentalsProvider(nil)}
		r := analysisRouter(srv)

		req := httptest.NewRequest(http.MethodPost, "/api/analysis/equity", strings.NewReader(`{"ticker":"  "}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("no store configured returns 503", func(t *testing.T) {
		srv := &Server{}
		r := analysisRouter(srv)

		req := httptest.NewRequest(http.MethodPost, "/api/analysis/equity", strings.NewReader(`{"ticker":"AAPL"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("missing active IPS returns 422", func(t *testing.T) {
		srv := &Server{Store: newMockStore(), Fundamentals: market.NewMockFundamentalsProvider(nil)}
		r := analysisRouter(srv)

		req := httptest.NewRequest(http.MethodPost, "/api/analysis/equity", strings.NewReader(`{"ticker":"AAPL","user_id":"u1"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "No active IPS") {
			t.Fatalf("expected 422 missing IPS, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("fundamentals provider error returns 422", func(t *testing.T) {
		ms := newMockStore()
		seedIPSAndHoldings(ms, "u1")
		srv := &Server{Store: ms, Fundamentals: &fakeFundamentalsProvider{err: errors.New("unknown ticker")}}
		r := analysisRouter(srv)

		req := httptest.NewRequest(http.MethodPost, "/api/analysis/equity", strings.NewReader(`{"ticker":"ZZZZ","user_id":"u1"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422, got %d: %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "unknown ticker") {
			t.Fatalf("expected sanitized fundamentals error, got %s", w.Body.String())
		}
	})

	t.Run("nil fundamentals provider fails closed when RequireIAP is true", func(t *testing.T) {
		ms := newMockStore()
		seedIPSAndHoldings(ms, "u1")
		stubTestIAPJWT(t, testIAPAudience, map[string]testIAPUser{
			"jwt-u1": {sub: "accounts.google.com:u1", email: "u1@example.com"},
		})
		srv := &Server{Store: ms, RequireIAP: true, IAPJWTAudience: testIAPAudience}
		r := analysisRouter(srv)

		req := httptest.NewRequest(http.MethodPost, "/api/analysis/equity", strings.NewReader(`{"ticker":"AAPL"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-u1")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 when Fundamentals is nil with RequireIAP=true, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("golden path returns assessment and recommendation", func(t *testing.T) {
		ms := newMockStore()
		seedIPSAndHoldings(ms, "u1")
		snap, _ := market.NewMockFundamentalsProvider(nil).GetFundamentals(context.Background(), "AAPL")
		snap.LatestPriceUSD = nil // exercise quote enrichment path
		srv := &Server{
			Store:        ms,
			Fundamentals: &fakeFundamentalsProvider{snap: snap},
			Quotes:       &fakeQuoteProvider{price: 50.0}, // undervalued -> buy
		}
		r := analysisRouter(srv)

		req := httptest.NewRequest(http.MethodPost, "/api/analysis/equity", strings.NewReader(`{"ticker":"aapl","user_id":"u1"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var body struct {
			Ticker         string                         `json:"ticker"`
			Assessment     contracts.EquityAssessment     `json:"assessment"`
			Recommendation contracts.EquityRecommendation `json:"recommendation"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if body.Ticker != "AAPL" || body.Recommendation.Direction != contracts.RecommendationBuy {
			t.Fatalf("expected AAPL buy recommendation, got ticker=%s dir=%s", body.Ticker, body.Recommendation.Direction)
		}
	})
}
