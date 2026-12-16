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
	"strings"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
)

func sampleAction(ticker string, side contracts.ActionSide, val float64) *contracts.ProposedAction {
	return &contracts.ProposedAction{
		ActionID:          "act-1",
		SessionID:         "sess-1",
		Type:              contracts.ActionTypeTrade,
		Ticker:            ticker,
		Side:              side,
		Quantity:          10,
		OrderType:         contracts.OrderTypeMarket,
		EstimatedValueUSD: fptr(val),
		Rationale:         "test",
		IPSVersionReferenced: contracts.IPSVersionRef{
			IPSID:   "ips-1",
			Version: 1,
		},
		ProposedBySkillVersion: contracts.SkillVersionRef{
			SkillName:    "action-drafting",
			SkillVersion: "1.0.0",
		},
		Status:    contracts.ActionStatusDrafted,
		CreatedAt: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestReviewerRules(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	balancedHoldings := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "AAPL", Quantity: 100, AssetClass: "US Equity", MarketValueUSD: 20000},
			{Ticker: "VOO", Quantity: 400, AssetClass: "US Equity", MarketValueUSD: 40000},
			{Ticker: "BND", Quantity: 300, AssetClass: "Fixed Income", MarketValueUSD: 30000},
		},
		CashUSD:       fptr(10000),
		TotalValueUSD: fptr(100000),
	}

	t.Run("all rules pass for compliant buy", func(t *testing.T) {
		inp := ReviewInput{
			Action:   sampleAction("MSFT", contracts.ActionSideBuy, 5000),
			IPS:      sampleIPS(),
			Holdings: balancedHoldings,
		}
		results := CheckAllRules(inp)
		if len(results) != 5 {
			t.Fatalf("expected 5 rule results, got %d", len(results))
		}
		for _, r := range results {
			if !r.Passed {
				t.Errorf("rule %s unexpectedly failed: %v", r.RuleID, r.Detail)
			}
		}
	})

	t.Run("excluded ticker fails", func(t *testing.T) {
		res := RuleExcludedTicker(ReviewInput{Action: sampleAction("gme", contracts.ActionSideBuy, 1000), IPS: sampleIPS(), Holdings: balancedHoldings})
		if res.Passed {
			t.Fatal("expected excluded_ticker to fail")
		}
	})

	t.Run("excluded sector fails for Energy and fails closed for Unknown", func(t *testing.T) {
		if RuleExcludedSector(ReviewInput{Action: sampleAction("XOM", contracts.ActionSideBuy, 1000), IPS: sampleIPS(), Holdings: balancedHoldings}).Passed {
			t.Fatal("expected XOM Energy to fail excluded_sector")
		}
		if RuleExcludedSector(ReviewInput{Action: sampleAction("UNKNOWN_TICKER", contracts.ActionSideBuy, 1000), IPS: sampleIPS(), Holdings: balancedHoldings}).Passed {
			t.Fatal("expected unknown ticker to fail closed when excluded_sectors active")
		}
		ipsNoEx := sampleIPS()
		ipsNoEx.Constraints.ExcludedSectors = nil
		if !RuleExcludedSector(ReviewInput{Action: sampleAction("UNKNOWN_TICKER", contracts.ActionSideBuy, 1000), IPS: ipsNoEx, Holdings: balancedHoldings}).Passed {
			t.Fatal("expected unknown ticker to pass when no excluded_sectors configured")
		}
	})

	t.Run("concentration limit blocks excessive buy but allows overweight sell", func(t *testing.T) {
		// Buy pushes AAPL to 30k / 100k = 30% > 25%
		if RuleConcentrationLimit(ReviewInput{Action: sampleAction("AAPL", contracts.ActionSideBuy, 10000), IPS: sampleIPS(), Holdings: balancedHoldings}).Passed {
			t.Fatal("expected overweight buy to fail concentration_limit")
		}
		// Sell reduces overweight position -> always passes concentration_limit (issue #272)
		overweightHoldings := &contracts.HoldingsSnapshot{
			UserID: "demo_user", AsOf: now,
			Positions:     []contracts.Position{{Ticker: "AAPL", Quantity: 400, AssetClass: "US Equity", MarketValueUSD: 60000}},
			TotalValueUSD: fptr(100000),
		}
		if !RuleConcentrationLimit(ReviewInput{Action: sampleAction("AAPL", contracts.ActionSideSell, 10000), IPS: sampleIPS(), Holdings: overweightHoldings}).Passed {
			t.Fatal("expected sell trim to pass concentration_limit")
		}
		// Zero portfolio total fails closed
		zeroHoldings := &contracts.HoldingsSnapshot{UserID: "demo_user", AsOf: now}
		if RuleConcentrationLimit(ReviewInput{Action: sampleAction("AAPL", contracts.ActionSideBuy, 100), IPS: sampleIPS(), Holdings: zeroHoldings}).Passed {
			t.Fatal("expected zero total portfolio to fail concentration_limit")
		}
		// Nil or non-positive estimated_value_usd fails closed (prevents concentration bypass)
		nilValAction := sampleAction("AAPL", contracts.ActionSideBuy, 100)
		nilValAction.EstimatedValueUSD = nil
		if RuleConcentrationLimit(ReviewInput{Action: nilValAction, IPS: sampleIPS(), Holdings: balancedHoldings}).Passed {
			t.Fatal("expected nil estimated_value_usd buy to fail closed")
		}
		zeroValAction := sampleAction("AAPL", contracts.ActionSideBuy, 0)
		if RuleConcentrationLimit(ReviewInput{Action: zeroValAction, IPS: sampleIPS(), Holdings: balancedHoldings}).Passed {
			t.Fatal("expected zero estimated_value_usd buy to fail closed")
		}
	})

	t.Run("allocation band direction blocks buy into over-allocated and sell from under-allocated", func(t *testing.T) {
		drifted := &contracts.HoldingsSnapshot{
			UserID: "demo_user", AsOf: now,
			Positions: []contracts.Position{
				{Ticker: "AAPL", Quantity: 500, AssetClass: "US Equity", MarketValueUSD: 85000},
				{Ticker: "BND", Quantity: 150, AssetClass: "Fixed Income", MarketValueUSD: 15000},
			},
			TotalValueUSD: fptr(100000),
		}
		if RuleAllocationBandDirection(ReviewInput{Action: sampleAction("AAPL", contracts.ActionSideBuy, 1000), IPS: sampleIPS(), Holdings: drifted}).Passed {
			t.Fatal("expected buy into over-allocated US Equity to fail")
		}
		if RuleAllocationBandDirection(ReviewInput{Action: sampleAction("BND", contracts.ActionSideSell, 1000), IPS: sampleIPS(), Holdings: drifted}).Passed {
			t.Fatal("expected sell from under-allocated Fixed Income to fail")
		}
		if !RuleAllocationBandDirection(ReviewInput{Action: sampleAction("AAPL", contracts.ActionSideSell, 1000), IPS: sampleIPS(), Holdings: drifted}).Passed {
			t.Fatal("expected sell from over-allocated US Equity to pass")
		}
		// Unheld US equity ticker (MSFT) must also be blocked when US Equity is over-allocated
		if RuleAllocationBandDirection(ReviewInput{Action: sampleAction("MSFT", contracts.ActionSideBuy, 1000), IPS: sampleIPS(), Holdings: drifted}).Passed {
			t.Fatal("expected buy of unheld US Equity ticker into over-allocated US Equity band to fail")
		}
		// Unheld Fixed Income ticker (AGG) is allowed when Fixed Income is under-allocated
		if !RuleAllocationBandDirection(ReviewInput{Action: sampleAction("AGG", contracts.ActionSideBuy, 1000), IPS: sampleIPS(), Holdings: drifted}).Passed {
			t.Fatal("expected buy of unheld Fixed Income ticker into under-allocated Fixed Income band to pass")
		}
	})

	t.Run("ips version mismatch fails", func(t *testing.T) {
		act := sampleAction("MSFT", contracts.ActionSideBuy, 1000)
		act.IPSVersionReferenced.Version = 2
		if RuleIPSVersionCurrent(ReviewInput{Action: act, IPS: sampleIPS(), Holdings: balancedHoldings}).Passed {
			t.Fatal("expected stale IPS version to fail")
		}
	})

	t.Run("ComputeRequiresHumanApproval thresholds", func(t *testing.T) {
		ips := sampleIPS()
		ips.ApprovalRequiredAboveUSD = fptr(1000)
		ips.ApprovalRequiredAbovePercent = fptr(5)

		small := ReviewInput{Action: sampleAction("MSFT", contracts.ActionSideBuy, 500), IPS: ips, Holdings: balancedHoldings}
		if ComputeRequiresHumanApproval(small, true) {
			t.Fatal("small passing trade should not require approval")
		}
		if !ComputeRequiresHumanApproval(small, false) {
			t.Fatal("failing trade must always require approval")
		}
		largeUSD := ReviewInput{Action: sampleAction("MSFT", contracts.ActionSideBuy, 1500), IPS: ips, Holdings: balancedHoldings}
		if !ComputeRequiresHumanApproval(largeUSD, true) {
			t.Fatal("trade above USD threshold must require approval")
		}
		ips.ApprovalRequiredAboveUSD = nil
		largePct := ReviewInput{Action: sampleAction("MSFT", contracts.ActionSideBuy, 6000), IPS: ips, Holdings: balancedHoldings}
		if !ComputeRequiresHumanApproval(largePct, true) {
			t.Fatal("trade above percent threshold must require approval")
		}
	})
}

func TestRuleAllocationBandDirection_SplitUSIntlBands(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	splitIPS := sampleIPS()
	splitIPS.TargetAllocation = []contracts.AllocationBand{
		{AssetClass: "Equities (US)", TargetPercent: 45, MinPercent: 35, MaxPercent: 55},
		{AssetClass: "Equities (Intl)", TargetPercent: 25, MinPercent: 15, MaxPercent: 35},
		{AssetClass: "Bonds", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
	}
	// US Equity is over-allocated (60% > 55%), Intl Equity is under-allocated (10% < 15%).
	splitHoldings := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "VTI", Quantity: 600, AssetClass: "Equities (US)", MarketValueUSD: 60000},
			{Ticker: "VXUS", Quantity: 100, AssetClass: "Equities (Intl)", MarketValueUSD: 10000},
			{Ticker: "BND", Quantity: 300, AssetClass: "Bonds", MarketValueUSD: 30000},
		},
		TotalValueUSD: fptr(100000),
	}

	tests := []struct {
		name     string
		ticker   string
		side     contracts.ActionSide
		val      float64
		wantPass bool
	}{
		{name: "unheld US equity NVDA blocked when Equities (US) over-allocated", ticker: "NVDA", side: contracts.ActionSideBuy, val: 2000, wantPass: false},
		{name: "unheld US equity AAPL blocked when Equities (US) over-allocated", ticker: "AAPL", side: contracts.ActionSideBuy, val: 2000, wantPass: false},
		{name: "held US equity VTI blocked when Equities (US) over-allocated", ticker: "VTI", side: contracts.ActionSideBuy, val: 2000, wantPass: false},
		{name: "unheld Intl equity VEA allowed when Equities (Intl) under-allocated", ticker: "VEA", side: contracts.ActionSideBuy, val: 5000, wantPass: true},
		{name: "held Intl equity VXUS sell blocked when Equities (Intl) under-allocated", ticker: "VXUS", side: contracts.ActionSideSell, val: 2000, wantPass: false},
		{name: "held US equity VTI trim allowed within min band", ticker: "VTI", side: contracts.ActionSideSell, val: 5000, wantPass: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := RuleAllocationBandDirection(ReviewInput{
				Action:   sampleAction(tc.ticker, tc.side, tc.val),
				IPS:      splitIPS,
				Holdings: splitHoldings,
			})
			if res.Passed != tc.wantPass {
				detail := ""
				if res.Detail != nil {
					detail = *res.Detail
				}
				t.Errorf("Passed=%v, want %v (detail=%q)", res.Passed, tc.wantPass, detail)
			}
		})
	}

	// Verify a single combined equity band still matches both US and Intl tickers.
	combinedIPS := sampleIPS()
	combinedIPS.TargetAllocation = []contracts.AllocationBand{
		{AssetClass: "Equities (US & Global)", TargetPercent: 60, MinPercent: 50, MaxPercent: 65},
		{AssetClass: "Fixed Income (Bonds)", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
		{AssetClass: "Cash & Equivalents", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
	}
	combinedHoldings := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "VTI", Quantity: 700, AssetClass: "Equity", MarketValueUSD: 70000},
			{Ticker: "BND", Quantity: 200, AssetClass: "Bonds", MarketValueUSD: 20000},
		},
		CashUSD:       fptr(10000),
		TotalValueUSD: fptr(100000),
	}
	for _, ticker := range []string{"NVDA", "VXUS", "AMZN"} {
		t.Run("combined band blocks "+ticker, func(t *testing.T) {
			res := RuleAllocationBandDirection(ReviewInput{
				Action:   sampleAction(ticker, contracts.ActionSideBuy, 2000),
				IPS:      combinedIPS,
				Holdings: combinedHoldings,
			})
			if res.Passed {
				t.Errorf("expected %s buy to fail against over-allocated Equities (US & Global)", ticker)
			}
		})
	}
}

func TestRuleAllocationBandDirection_UnknownUnheldTickers(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	drifted := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "AAPL", Quantity: 500, AssetClass: "US Equity", MarketValueUSD: 85000},
			{Ticker: "BND", Quantity: 150, AssetClass: "Fixed Income", MarketValueUSD: 15000},
		},
		TotalValueUSD: fptr(100000),
	}
	balanced := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "VOO", Quantity: 600, AssetClass: "US Equity", MarketValueUSD: 60000},
			{Ticker: "BND", Quantity: 300, AssetClass: "Fixed Income", MarketValueUSD: 30000},
		},
		CashUSD:       fptr(10000),
		TotalValueUSD: fptr(100000),
	}

	tests := []struct {
		name     string
		ticker   string
		side     contracts.ActionSide
		val      float64
		holdings *contracts.HoldingsSnapshot
		wantPass bool
	}{
		{name: "AMZN blocked on over-allocated US Equity", ticker: "AMZN", side: contracts.ActionSideBuy, val: 2000, holdings: drifted, wantPass: false},
		{name: "GOOG blocked on over-allocated US Equity", ticker: "GOOG", side: contracts.ActionSideBuy, val: 2000, holdings: drifted, wantPass: false},
		{name: "META blocked on over-allocated US Equity", ticker: "META", side: contracts.ActionSideBuy, val: 2000, holdings: drifted, wantPass: false},
		{name: "AMD blocked on over-allocated US Equity", ticker: "AMD", side: contracts.ActionSideBuy, val: 2000, holdings: drifted, wantPass: false},
		{name: "BRK.B blocked on over-allocated US Equity", ticker: "BRK.B", side: contracts.ActionSideBuy, val: 2000, holdings: drifted, wantPass: false},
		{name: "AMZN allowed when US Equity in-band and stays within max", ticker: "AMZN", side: contracts.ActionSideBuy, val: 5000, holdings: balanced, wantPass: true},
		{name: "AMZN blocked when US Equity in-band but trade pushes over max", ticker: "AMZN", side: contracts.ActionSideBuy, val: 15000, holdings: balanced, wantPass: false},
		{name: "non-equity unknown symbol fails closed on BUY", ticker: "BTC-USD", side: contracts.ActionSideBuy, val: 2000, holdings: balanced, wantPass: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := RuleAllocationBandDirection(ReviewInput{
				Action:   sampleAction(tc.ticker, tc.side, tc.val),
				IPS:      sampleIPS(),
				Holdings: tc.holdings,
			})
			if res.Passed != tc.wantPass {
				detail := ""
				if res.Detail != nil {
					detail = *res.Detail
				}
				t.Errorf("Passed=%v, want %v (detail=%q)", res.Passed, tc.wantPass, detail)
			}
		})
	}
}

func TestRuleAllocationBandDirection_ProjectedPostTradeBreach(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	ips := sampleIPS()
	ips.TargetAllocation = []contracts.AllocationBand{
		{AssetClass: "US Equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 65},
		{AssetClass: "Fixed Income", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
		{AssetClass: "Cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
	}
	inBandHoldings := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "AAPL", Quantity: 400, AssetClass: "US Equity", MarketValueUSD: 64000},
			{Ticker: "BND", Quantity: 260, AssetClass: "Fixed Income", MarketValueUSD: 26000},
		},
		CashUSD:       fptr(10000),
		TotalValueUSD: fptr(100000),
	}

	makeActionWithPrice := func(ticker string, side contracts.ActionSide, qty, price float64, limit bool) *contracts.ProposedAction {
		act := sampleAction(ticker, side, 0)
		act.EstimatedValueUSD = nil
		act.Quantity = qty
		if limit {
			act.LimitPriceUSD = fptr(price)
		} else {
			act.EstimatedPriceUSD = fptr(price)
		}
		return act
	}

	tests := []struct {
		name        string
		action      *contracts.ProposedAction
		wantPass    bool
		wantSnippet string
	}{
		{
			name:        "BUY pushes in-band US Equity from 64% to 70% (> 65% max)",
			action:      sampleAction("MSFT", contracts.ActionSideBuy, 6000),
			wantPass:    false,
			wantSnippet: "projected allocation 70.00%",
		},
		{
			name:        "BUY using qty*estimated_price pushes US Equity from 64% to 70%",
			action:      makeActionWithPrice("MSFT", contracts.ActionSideBuy, 60, 100, false),
			wantPass:    false,
			wantSnippet: "projected allocation 70.00%",
		},
		{
			name:     "BUY keeps US Equity at exact 65% max boundary",
			action:   sampleAction("MSFT", contracts.ActionSideBuy, 1000),
			wantPass: true,
		},
		{
			name:        "SELL drops in-band US Equity from 64% to 49% (< 50% min)",
			action:      sampleAction("AAPL", contracts.ActionSideSell, 15000),
			wantPass:    false,
			wantSnippet: "projected allocation 49.00%",
		},
		{
			name:     "SELL keeps US Equity in-band at 54%",
			action:   sampleAction("AAPL", contracts.ActionSideSell, 10000),
			wantPass: true,
		},
		{
			name:        "SELL using qty*limit_price drops Fixed Income from 26% to 19% (< 20% min)",
			action:      makeActionWithPrice("BND", contracts.ActionSideSell, 70, 100, true),
			wantPass:    false,
			wantSnippet: "projected allocation 19.00%",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := RuleAllocationBandDirection(ReviewInput{
				Action:   tc.action,
				IPS:      ips,
				Holdings: inBandHoldings,
			})
			if res.Passed != tc.wantPass {
				detail := ""
				if res.Detail != nil {
					detail = *res.Detail
				}
				t.Errorf("Passed=%v, want %v (detail=%q)", res.Passed, tc.wantPass, detail)
			}
			if tc.wantSnippet != "" && (res.Detail == nil || !strings.Contains(*res.Detail, tc.wantSnippet)) {
				t.Errorf("Detail=%v, want substring %q", res.Detail, tc.wantSnippet)
			}
		})
	}
}

func TestRuleConcentrationLimit_ReconciledTotalAndDuplicateTickers(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	t.Run("ignores inflated reported TotalValueUSD", func(t *testing.T) {
		holdings := &contracts.HoldingsSnapshot{
			UserID: "demo_user",
			AsOf:   now,
			Positions: []contracts.Position{
				{Ticker: "AAPL", Quantity: 100, AssetClass: "US Equity", MarketValueUSD: 20000},
				{Ticker: "BND", Quantity: 800, AssetClass: "Fixed Income", MarketValueUSD: 80000},
			},
			TotalValueUSD: fptr(1000000), // inflated 10x; actual sum is 100k
		}
		res := RuleConcentrationLimit(ReviewInput{
			Action:   sampleAction("AAPL", contracts.ActionSideBuy, 10000), // 30k / 100k = 30% > 25%
			IPS:      sampleIPS(),
			Holdings: holdings,
		})
		if res.Passed {
			t.Fatal("expected inflated TotalValueUSD to be ignored and concentration_limit to fail")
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
		res := RuleConcentrationLimit(ReviewInput{
			Action:   sampleAction("AAPL", contracts.ActionSideBuy, 1000), // (15k+10k+1k)/100k = 26% > 25%
			IPS:      sampleIPS(),
			Holdings: holdings,
		})
		if res.Passed {
			t.Fatal("expected duplicate ticker positions to be summed and concentration_limit to fail")
		}
	})
}

func TestRuleAllocationBandDirection_UnclassifiedAssetClass(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	ips := sampleIPS()
	holdings := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "IBIT", Quantity: 100, AssetClass: "Crypto", MarketValueUSD: 5000},
			{Ticker: "VTI", Quantity: 500, AssetClass: "US Equity", MarketValueUSD: 60000},
			{Ticker: "BND", Quantity: 350, AssetClass: "Fixed Income", MarketValueUSD: 35000},
		},
		TotalValueUSD: fptr(100000),
	}
	buyRes := RuleAllocationBandDirection(ReviewInput{
		Action:   sampleAction("IBIT", contracts.ActionSideBuy, 1000),
		IPS:      ips,
		Holdings: holdings,
	})
	if buyRes.Passed {
		t.Fatal("expected BUY of asset class outside IPS bands to fail closed")
	}
	sellRes := RuleAllocationBandDirection(ReviewInput{
		Action:   sampleAction("IBIT", contracts.ActionSideSell, 1000),
		IPS:      ips,
		Holdings: holdings,
	})
	if !sellRes.Passed {
		t.Fatalf("expected SELL of asset class outside IPS bands to pass, detail=%v", sellRes.Detail)
	}
}

func TestComputeRequiresHumanApproval_IgnoresInflatedTotal(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	ips := sampleIPS()
	ips.ApprovalRequiredAboveUSD = nil
	ips.ApprovalRequiredAbovePercent = fptr(5.0)
	holdings := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "VTI", Quantity: 600, AssetClass: "US Equity", MarketValueUSD: 60000},
			{Ticker: "BND", Quantity: 400, AssetClass: "Fixed Income", MarketValueUSD: 40000},
		},
		TotalValueUSD: fptr(10000000), // inflated 100x; actual sum is 100k
	}
	// $10k trade is 10% of reconciled $100k (> 5%), even though 0.1% of inflated $10M.
	if !ComputeRequiresHumanApproval(ReviewInput{
		Action:   sampleAction("BND", contracts.ActionSideBuy, 10000),
		IPS:      ips,
		Holdings: holdings,
	}, true) {
		t.Fatal("expected ComputeRequiresHumanApproval to use reconciled total and require approval")
	}
}
