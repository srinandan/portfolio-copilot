package finance

import (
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
