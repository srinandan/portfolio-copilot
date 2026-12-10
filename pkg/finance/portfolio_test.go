package finance

import (
	"math"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
)

func fptr(v float64) *float64 { return &v }

func sampleIPS() *contracts.InvestmentPolicyStatement {
	thresh := 5.0
	return &contracts.InvestmentPolicyStatement{
		IPSID:            "ips-1",
		UserID:           "demo_user",
		Version:          1,
		Status:           contracts.IPSStatusActive,
		EffectiveDate:    "2026-01-01",
		RiskTolerance:    contracts.RiskToleranceModerate,
		TimeHorizonYears: 10,
		TargetAllocation: []contracts.AllocationBand{
			{AssetClass: "US Equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
			{AssetClass: "Fixed Income", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
			{AssetClass: "Cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
		},
		Constraints: contracts.Constraints{
			ConcentrationLimitPercent: 25.0,
			ExcludedTickers:           []string{"GME"},
			ExcludedSectors:           []string{"Energy"},
		},
		RebalancingRules: &contracts.RebalancingRules{
			DriftThresholdPercent: &thresh,
		},
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestCalculateDrift(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name                string
		holdings            *contracts.HoldingsSnapshot
		ips                 *contracts.InvestmentPolicyStatement
		wantRebalance       bool
		wantUnclassified    float64
		wantFirstBandPct    float64
		wantFirstBandInBand bool
	}{
		{
			name: "in-band balanced portfolio",
			holdings: &contracts.HoldingsSnapshot{
				UserID: "demo_user",
				AsOf:   now,
				Positions: []contracts.Position{
					{Ticker: "VOO", Quantity: 100, AssetClass: "US Equity", MarketValueUSD: 60000},
					{Ticker: "BND", Quantity: 300, AssetClass: "Fixed Income", MarketValueUSD: 30000},
				},
				CashUSD:       fptr(10000),
				TotalValueUSD: fptr(100000),
			},
			ips:                 sampleIPS(),
			wantRebalance:       false,
			wantUnclassified:    0,
			wantFirstBandPct:    60.0,
			wantFirstBandInBand: true,
		},
		{
			name: "drifted equity triggers rebalance",
			holdings: &contracts.HoldingsSnapshot{
				UserID: "demo_user",
				AsOf:   now,
				Positions: []contracts.Position{
					{Ticker: "AAPL", Quantity: 600, AssetClass: "US Equity", MarketValueUSD: 80000},
					{Ticker: "BND", Quantity: 150, AssetClass: "Fixed Income", MarketValueUSD: 15000},
				},
				CashUSD:       fptr(5000),
				TotalValueUSD: fptr(100000),
			},
			ips:                 sampleIPS(),
			wantRebalance:       true,
			wantUnclassified:    0,
			wantFirstBandPct:    80.0,
			wantFirstBandInBand: false,
		},
		{
			name: "cash deduplication prevents double counting",
			holdings: &contracts.HoldingsSnapshot{
				UserID: "demo_user",
				AsOf:   now,
				Positions: []contracts.Position{
					{Ticker: "VOO", Quantity: 100, AssetClass: "US Equity", MarketValueUSD: 60000},
					{Ticker: "BND", Quantity: 300, AssetClass: "Fixed Income", MarketValueUSD: 30000},
					{Ticker: "SPAXX", Quantity: 10000, AssetClass: "Cash", MarketValueUSD: 10000},
				},
				CashUSD:       fptr(10000),
				TotalValueUSD: fptr(120000), // intentionally wrong to trigger computed total reconciliation
			},
			ips:                 sampleIPS(),
			wantRebalance:       false,
			wantUnclassified:    0,
			wantFirstBandPct:    60.0,
			wantFirstBandInBand: true,
		},
		{
			name: "unclassified position and zero total",
			holdings: &contracts.HoldingsSnapshot{
				UserID: "demo_user",
				AsOf:   now,
				Positions: []contracts.Position{
					{Ticker: "VOO", Quantity: 100, AssetClass: "US Equity", MarketValueUSD: 60000},
					{Ticker: "BTC", Quantity: 1, AssetClass: "Crypto", MarketValueUSD: 40000},
				},
			},
			ips:                 sampleIPS(),
			wantRebalance:       true,
			wantUnclassified:    40000,
			wantFirstBandPct:    60.0,
			wantFirstBandInBand: true,
		},
		{
			name: "zero value portfolio",
			holdings: &contracts.HoldingsSnapshot{
				UserID:    "demo_user",
				AsOf:      now,
				Positions: nil,
			},
			ips:                 sampleIPS(),
			wantRebalance:       false,
			wantUnclassified:    0,
			wantFirstBandPct:    0,
			wantFirstBandInBand: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			report := CalculateDrift(tc.holdings, tc.ips)
			if report.RebalanceRecommended != tc.wantRebalance {
				t.Errorf("RebalanceRecommended=%v, want %v", report.RebalanceRecommended, tc.wantRebalance)
			}
			if math.Abs(report.UnclassifiedValueUSD-tc.wantUnclassified) > 1e-6 {
				t.Errorf("UnclassifiedValueUSD=%v, want %v", report.UnclassifiedValueUSD, tc.wantUnclassified)
			}
			if len(report.Bands) == 0 {
				t.Fatal("expected bands in report")
			}
			if math.Abs(report.Bands[0].CurrentPercent-tc.wantFirstBandPct) > 1e-6 {
				t.Errorf("first band pct=%v, want %v", report.Bands[0].CurrentPercent, tc.wantFirstBandPct)
			}
			if report.Bands[0].InBand != tc.wantFirstBandInBand {
				t.Errorf("first band InBand=%v, want %v", report.Bands[0].InBand, tc.wantFirstBandInBand)
			}
		})
	}
}
