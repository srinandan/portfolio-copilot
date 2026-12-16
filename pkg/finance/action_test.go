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

package finance

import (
	"math"
	"strings"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
)

func TestCalculateDraftAction(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	baseHoldings := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "AAPL", Quantity: 400, AssetClass: "US Equity", MarketValueUSD: 60000},
			{Ticker: "MSFT", Quantity: 200, AssetClass: "US Equity", MarketValueUSD: 20000},
			{Ticker: "BND", Quantity: 150, AssetClass: "Fixed Income", MarketValueUSD: 15000},
		},
		CashUSD:       fptr(5000),
		TotalValueUSD: fptr(100000),
	}

	t.Run("no rebalance and no requested trade returns nil", func(t *testing.T) {
		drift := &contracts.DriftReport{RebalanceRecommended: false}
		got, err := CalculateDraftAction(drift, nil, baseHoldings, sampleIPS(), nil, nil)
		if err != nil || got != nil {
			t.Fatalf("expected (nil, nil), got (%+v, %v)", got, err)
		}
	})

	t.Run("drift trim drafts sell on largest over-allocated position", func(t *testing.T) {
		drift := &contracts.DriftReport{RebalanceRecommended: true}
		got, err := CalculateDraftAction(drift, nil, baseHoldings, sampleIPS(), nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || got.Ticker != "AAPL" || got.Side != contracts.ActionSideSell {
			t.Fatalf("unexpected draft: %+v", got)
		}
		// US Equity is 80k (80%), target 60% = 60k => trim 20k @ $150 = 133.333 shares
		if math.Abs(got.EstimatedValueUSD-20000.0) > 1e-6 {
			t.Errorf("EstimatedValueUSD=%v, want 20000", got.EstimatedValueUSD)
		}
	})

	t.Run("insufficient single position shares returns error", func(t *testing.T) {
		smallHoldings := &contracts.HoldingsSnapshot{
			UserID: "demo_user",
			AsOf:   now,
			Positions: []contracts.Position{
				{Ticker: "AAPL", Quantity: 50, AssetClass: "US Equity", MarketValueUSD: 40000},
				{Ticker: "MSFT", Quantity: 400, AssetClass: "US Equity", MarketValueUSD: 40000},
				{Ticker: "BND", Quantity: 200, AssetClass: "Fixed Income", MarketValueUSD: 20000},
			},
			TotalValueUSD: fptr(100000),
		}
		drift := &contracts.DriftReport{RebalanceRecommended: true}
		_, err := CalculateDraftAction(drift, nil, smallHoldings, sampleIPS(), nil, nil)
		if err == nil || !strings.Contains(err.Error(), "no single position") {
			t.Fatalf("expected insufficient position error, got %v", err)
		}
	})

	t.Run("direct buy within limits succeeds", func(t *testing.T) {
		req := &RequestedTrade{Ticker: "NVDA", Side: contracts.ActionSideBuy, Quantity: 50}
		got, err := CalculateDraftAction(nil, req, baseHoldings, sampleIPS(), nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Ticker != "NVDA" || got.EstimatedValueUSD != 5000.0 {
			t.Fatalf("unexpected draft: %+v", got)
		}
	})

	t.Run("excluded ticker rejected", func(t *testing.T) {
		req := &RequestedTrade{Ticker: "GME", Side: contracts.ActionSideBuy, Quantity: 1}
		_, err := CalculateDraftAction(nil, req, baseHoldings, sampleIPS(), nil, nil)
		if err == nil || !strings.Contains(err.Error(), "excluded_tickers") {
			t.Fatalf("expected excluded_tickers error, got %v", err)
		}
	})

	t.Run("excluded sector rejected", func(t *testing.T) {
		req := &RequestedTrade{Ticker: "XOM", Side: contracts.ActionSideBuy, Quantity: 1}
		_, err := CalculateDraftAction(nil, req, baseHoldings, sampleIPS(), nil, nil)
		if err == nil || !strings.Contains(err.Error(), "excluded_sectors") {
			t.Fatalf("expected excluded_sectors error, got %v", err)
		}
	})

	t.Run("unknown sector fails closed when excluded_sectors active", func(t *testing.T) {
		req := &RequestedTrade{Ticker: "ZZZZ", Side: contracts.ActionSideBuy, Quantity: 1}
		_, err := CalculateDraftAction(nil, req, baseHoldings, sampleIPS(), nil, nil)
		if err == nil || !strings.Contains(err.Error(), "cannot classify sector") {
			t.Fatalf("expected fail-closed unknown sector error, got %v", err)
		}
	})

	t.Run("buy exceeding concentration limit rejected", func(t *testing.T) {
		req := &RequestedTrade{Ticker: "NVDA", Side: contracts.ActionSideBuy, Quantity: 300} // $30k = 30% > 25%
		_, err := CalculateDraftAction(nil, req, baseHoldings, sampleIPS(), nil, nil)
		if err == nil || !strings.Contains(err.Error(), "concentration limit") {
			t.Fatalf("expected concentration limit error, got %v", err)
		}
	})

	t.Run("direct sell still over concentration limit rejected", func(t *testing.T) {
		req := &RequestedTrade{Ticker: "AAPL", Side: contracts.ActionSideSell, Quantity: 10} // 60k - 1.5k = 58.5% > 25%
		_, err := CalculateDraftAction(nil, req, baseHoldings, sampleIPS(), nil, nil)
		if err == nil || !strings.Contains(err.Error(), "concentration limit") {
			t.Fatalf("expected direct sell concentration error, got %v", err)
		}
	})
}

func TestCalculateDraftAction_DriftTrimBandResolution(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name           string
		holdings       *contracts.HoldingsSnapshot
		bands          []contracts.AllocationBand
		wantTicker     string
		wantTrimUSD    float64
		wantBandInText string
	}{
		{
			name: "case-insensitive Equity holding matches lowercase equity IPS band",
			holdings: &contracts.HoldingsSnapshot{
				UserID: "demo_user",
				AsOf:   now,
				Positions: []contracts.Position{
					{Ticker: "AAPL", Quantity: 400, AssetClass: "Equity", MarketValueUSD: 60000},
					{Ticker: "MSFT", Quantity: 200, AssetClass: "Equity", MarketValueUSD: 20000},
					{Ticker: "BND", Quantity: 150, AssetClass: "Bonds", MarketValueUSD: 15000},
				},
				CashUSD:       fptr(5000),
				TotalValueUSD: fptr(100000),
			},
			bands: []contracts.AllocationBand{
				{AssetClass: "equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
				{AssetClass: "bonds", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
				{AssetClass: "cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
			},
			wantTicker:     "AAPL",
			wantTrimUSD:    20000,
			wantBandInText: "equity",
		},
		{
			name: "synonym Equity holding matches Equities (US & Global) IPS band",
			holdings: &contracts.HoldingsSnapshot{
				UserID: "demo_user",
				AsOf:   now,
				Positions: []contracts.Position{
					{Ticker: "VTI", Quantity: 600, AssetClass: "Equity", MarketValueUSD: 60000},
					{Ticker: "AAPL", Quantity: 150, AssetClass: "Equity", MarketValueUSD: 20000},
					{Ticker: "BND", Quantity: 150, AssetClass: "Bonds", MarketValueUSD: 15000},
				},
				CashUSD:       fptr(5000),
				TotalValueUSD: fptr(100000),
			},
			bands: []contracts.AllocationBand{
				{AssetClass: "Equities (US & Global)", TargetPercent: 60, MinPercent: 50, MaxPercent: 65},
				{AssetClass: "Fixed Income (Bonds)", TargetPercent: 30, MinPercent: 25, MaxPercent: 35},
				{AssetClass: "Cash & Equivalents", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
			},
			wantTicker:     "VTI",
			wantTrimUSD:    20000,
			wantBandInText: "Equities (US & Global)",
		},
		{
			name: "US Equity holding matches split Equities (US) IPS band",
			holdings: &contracts.HoldingsSnapshot{
				UserID: "demo_user",
				AsOf:   now,
				Positions: []contracts.Position{
					{Ticker: "VTI", Quantity: 600, AssetClass: "US Equity", MarketValueUSD: 60000},
					{Ticker: "VXUS", Quantity: 150, AssetClass: "International Equity", MarketValueUSD: 15000},
					{Ticker: "BND", Quantity: 250, AssetClass: "Fixed Income", MarketValueUSD: 25000},
				},
				TotalValueUSD: fptr(100000),
			},
			bands: []contracts.AllocationBand{
				{AssetClass: "Equities (US)", TargetPercent: 45, MinPercent: 35, MaxPercent: 55},
				{AssetClass: "Equities (Intl)", TargetPercent: 25, MinPercent: 15, MaxPercent: 35},
				{AssetClass: "Bonds", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
			},
			wantTicker:     "VTI",
			wantTrimUSD:    15000,
			wantBandInText: "Equities (US)",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ips := sampleIPS()
			ips.TargetAllocation = tc.bands
			drift := CalculateDrift(tc.holdings, ips)
			if !drift.RebalanceRecommended {
				t.Fatalf("expected drift.RebalanceRecommended=true, got %+v", drift)
			}
			got, err := CalculateDraftAction(&drift, nil, tc.holdings, ips, nil, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got == nil {
				t.Fatalf("expected non-nil draft action")
			}
			if got.Ticker != tc.wantTicker || got.Side != contracts.ActionSideSell {
				t.Errorf("got (%s, %s), want (%s, sell)", got.Ticker, got.Side, tc.wantTicker)
			}
			if math.Abs(got.EstimatedValueUSD-tc.wantTrimUSD) > 1e-6 {
				t.Errorf("EstimatedValueUSD=%v, want %v", got.EstimatedValueUSD, tc.wantTrimUSD)
			}
			if !strings.Contains(got.Rationale, tc.wantBandInText) {
				t.Errorf("Rationale=%q, want band name %q", got.Rationale, tc.wantBandInText)
			}
		})
	}
}

func TestCalculateDraftAction_ReconciledTotalAndDuplicateTickers(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	t.Run("ignores inflated reported TotalValueUSD", func(t *testing.T) {
		holdings := &contracts.HoldingsSnapshot{
			UserID: "demo_user",
			AsOf:   now,
			Positions: []contracts.Position{
				{Ticker: "AAPL", Quantity: 100, AssetClass: "US Equity", MarketValueUSD: 20000},
				{Ticker: "BND", Quantity: 800, AssetClass: "Fixed Income", MarketValueUSD: 80000},
			},
			TotalValueUSD: fptr(1000000),
		}
		req := &RequestedTrade{Ticker: "AAPL", Side: contracts.ActionSideBuy, Quantity: 100} // 100 * 150 = 15k -> 35% > 25%
		if _, err := CalculateDraftAction(nil, req, holdings, sampleIPS(), nil, nil); err == nil || !strings.Contains(err.Error(), "concentration limit") {
			t.Fatalf("expected concentration limit error with reconciled total, got %v", err)
		}
	})

	t.Run("sums duplicate ticker positions", func(t *testing.T) {
		holdings := &contracts.HoldingsSnapshot{
			UserID: "demo_user",
			AsOf:   now,
			Positions: []contracts.Position{
				{Ticker: "AAPL", Quantity: 75, AssetClass: "US Equity", MarketValueUSD: 15000},
				{Ticker: "aapl", Quantity: 50, AssetClass: "US Equity", MarketValueUSD: 10000},
				{Ticker: "BND", Quantity: 750, AssetClass: "Fixed Income", MarketValueUSD: 75000},
			},
			TotalValueUSD: fptr(100000),
		}
		req := &RequestedTrade{Ticker: "AAPL", Side: contracts.ActionSideBuy, Quantity: 10} // 1.5k -> 26.5% > 25%
		if _, err := CalculateDraftAction(nil, req, holdings, sampleIPS(), nil, nil); err == nil || !strings.Contains(err.Error(), "concentration limit") {
			t.Fatalf("expected concentration limit error summing duplicate lots, got %v", err)
		}
	})
}
