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
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
)

func TestM24UnclassifiedAssetClassAndReconciledTotals(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)

	t.Run("asset_class absent from IPS bands fails closed on BUY and passes on SELL", func(t *testing.T) {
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
	})

	t.Run("ComputeRequiresHumanApproval ignores inflated reported TotalValueUSD", func(t *testing.T) {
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
	})

	t.Run("Recommend ignores inflated reported TotalValueUSD", func(t *testing.T) {
		ips := sampleIPS()
		ips.Constraints.ConcentrationLimitPercent = 25
		holdings := &contracts.HoldingsSnapshot{
			UserID: "demo_user",
			AsOf:   now,
			Positions: []contracts.Position{
				{Ticker: "AAPL", Quantity: 300, AssetClass: "US Equity", MarketValueUSD: 30000},
				{Ticker: "BND", Quantity: 700, AssetClass: "Fixed Income", MarketValueUSD: 70000},
			},
			TotalValueUSD: fptr(10000000), // inflated 100x; actual sum is 100k
		}
		rec := Recommend(&contracts.EquityAssessment{
			Ticker:           "AAPL",
			ValuationVerdict: contracts.ValuationVerdictUndervalued,
		}, ips, holdings, nil)
		// Current weight should be ~30% (reconciled), not ~0.3% (inflated).
		if rec.CurrentWeightPct < 29.9 || rec.CurrentWeightPct > 30.1 {
			t.Fatalf("CurrentWeightPct = %.2f, want ~30.0 (reconciled total)", rec.CurrentWeightPct)
		}
	})
}
