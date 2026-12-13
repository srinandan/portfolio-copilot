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

func TestCalculateDrift_AssetClassSynonymNormalization(t *testing.T) {
	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	thresh := 5.0

	t.Run("maps canonical holding labels to verbose IPS band names", func(t *testing.T) {
		ips := &contracts.InvestmentPolicyStatement{
			IPSID:            "ips-verbose",
			UserID:           "user-1",
			Version:          1,
			Status:           contracts.IPSStatusActive,
			EffectiveDate:    "2026-08-01",
			RiskTolerance:    contracts.RiskToleranceModerate,
			TimeHorizonYears: 10,
			TargetAllocation: []contracts.AllocationBand{
				{AssetClass: "Equities (US & Global)", TargetPercent: 60, MinPercent: 50, MaxPercent: 65},
				{AssetClass: "Fixed Income (Bonds)", TargetPercent: 30, MinPercent: 25, MaxPercent: 35},
				{AssetClass: "Cash & Equivalents", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
			},
			Constraints:      contracts.Constraints{ConcentrationLimitPercent: 15},
			RebalancingRules: &contracts.RebalancingRules{DriftThresholdPercent: &thresh},
			CreatedAt:        now,
		}
		holdings := &contracts.HoldingsSnapshot{
			UserID: "user-1",
			AsOf:   now,
			Positions: []contracts.Position{
				{Ticker: "VTI", Quantity: 400, AssetClass: "Equity", MarketValueUSD: 110000},
				{Ticker: "AAPL", Quantity: 100, AssetClass: "Equity", MarketValueUSD: 25000},
				{Ticker: "BND", Quantity: 400, AssetClass: "Bonds", MarketValueUSD: 35000},
				{Ticker: "BTC", Quantity: 0.15, AssetClass: "Crypto", MarketValueUSD: 10000},
			},
			CashUSD:       fptr(20000),
			TotalValueUSD: fptr(200000),
		}

		report := CalculateDrift(holdings, ips)
		if math.Abs(report.UnclassifiedValueUSD-10000) > 1e-6 {
			t.Fatalf("UnclassifiedValueUSD=%v, want 10000 (BTC only)", report.UnclassifiedValueUSD)
		}
		wantPcts := []float64{67.5, 17.5, 10.0}
		for i, want := range wantPcts {
			if math.Abs(report.Bands[i].CurrentPercent-want) > 1e-6 {
				t.Errorf("band[%d] (%s) CurrentPercent=%v, want %v", i, report.Bands[i].AssetClass, report.Bands[i].CurrentPercent, want)
			}
		}
		if !report.RebalanceRecommended {
			t.Errorf("expected RebalanceRecommended=true (Bonds 17.5%% vs min 25%%, drift 7.5%% >= 5%%)")
		}
		if band := findDriftBand(&report, "Equity"); band == nil || band.AssetClass != "Equities (US & Global)" {
			t.Errorf("findDriftBand(Equity) = %+v, want Equities (US & Global)", band)
		}
		if band := findDriftBand(&report, "Bonds"); band == nil || band.AssetClass != "Fixed Income (Bonds)" {
			t.Errorf("findDriftBand(Bonds) = %+v, want Fixed Income (Bonds)", band)
		}
	})

	t.Run("does not ambiguously collapse split equity bands", func(t *testing.T) {
		ips := &contracts.InvestmentPolicyStatement{
			IPSID:            "ips-split",
			UserID:           "user-1",
			Version:          1,
			Status:           contracts.IPSStatusActive,
			EffectiveDate:    "2026-08-01",
			RiskTolerance:    contracts.RiskToleranceModerate,
			TimeHorizonYears: 10,
			TargetAllocation: []contracts.AllocationBand{
				{AssetClass: "Equities (US)", TargetPercent: 45, MinPercent: 35, MaxPercent: 55},
				{AssetClass: "Equities (Intl)", TargetPercent: 25, MinPercent: 15, MaxPercent: 35},
				{AssetClass: "Bonds", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
			},
			Constraints: contracts.Constraints{ConcentrationLimitPercent: 15},
			CreatedAt:   now,
		}
		holdings := &contracts.HoldingsSnapshot{
			UserID: "user-1",
			AsOf:   now,
			Positions: []contracts.Position{
				{Ticker: "VTI", Quantity: 100, AssetClass: "Equities (US)", MarketValueUSD: 50000},
				{Ticker: "VT", Quantity: 100, AssetClass: "Equity", MarketValueUSD: 20000},
				{Ticker: "BND", Quantity: 300, AssetClass: "Fixed Income (Bonds)", MarketValueUSD: 30000},
			},
			TotalValueUSD: fptr(100000),
		}

		report := CalculateDrift(holdings, ips)
		if math.Abs(report.Bands[0].CurrentPercent-50.0) > 1e-6 {
			t.Errorf("Equities (US) CurrentPercent=%v, want 50.0", report.Bands[0].CurrentPercent)
		}
		if math.Abs(report.Bands[1].CurrentPercent-0.0) > 1e-6 {
			t.Errorf("Equities (Intl) CurrentPercent=%v, want 0.0", report.Bands[1].CurrentPercent)
		}
		if math.Abs(report.Bands[2].CurrentPercent-30.0) > 1e-6 {
			t.Errorf("Bonds CurrentPercent=%v, want 30.0", report.Bands[2].CurrentPercent)
		}
		if math.Abs(report.UnclassifiedValueUSD-20000) > 1e-6 {
			t.Errorf("UnclassifiedValueUSD=%v, want 20000 (ambiguous generic Equity)", report.UnclassifiedValueUSD)
		}
		if band := findDriftBand(&report, "Equity"); band != nil {
			t.Errorf("findDriftBand(Equity) should be nil when split equity bands exist, got %+v", band)
		}
		if band := findDriftBand(&report, "US Equity"); band == nil || band.AssetClass != "Equities (US)" {
			t.Errorf("findDriftBand(US Equity) = %+v, want Equities (US)", band)
		}
		if band := findDriftBand(&report, "International Equity"); band == nil || band.AssetClass != "Equities (Intl)" {
			t.Errorf("findDriftBand(International Equity) = %+v, want Equities (Intl)", band)
		}
	})
}
