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

func mockFundamentals(price float64) *contracts.FundamentalsSnapshot {
	name := "Mock Corporation"
	cik := "0000000000"
	pe24, pe23, pe22 := "2024-09-28", "2023-09-30", "2022-09-24"
	return &contracts.FundamentalsSnapshot{
		Ticker:            "AAPL",
		CompanyName:       &name,
		CIK:               &cik,
		Currency:          "USD",
		LatestPriceUSD:    fptr(price),
		SharesOutstanding: fptr(15115823000),
		Source:            contracts.FundamentalsSourceMock,
		AsOf:              time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		Periods: []contracts.FinancialPeriod{
			{
				FiscalYear: 2024, PeriodType: contracts.FiscalPeriodAnnual, PeriodEnd: &pe24,
				RevenueUSD: fptr(391035e6), NetIncomeUSD: fptr(93736e6), OperatingIncomeUSD: fptr(123216e6),
				FreeCashFlowUSD: fptr(108807e6), TotalDebtUSD: fptr(106629e6), CashAndEquivalentsUSD: fptr(29943e6),
				TotalEquityUSD: fptr(56950e6), SharesDiluted: fptr(15408095000),
			},
			{
				FiscalYear: 2023, PeriodType: contracts.FiscalPeriodAnnual, PeriodEnd: &pe23,
				RevenueUSD: fptr(383285e6), NetIncomeUSD: fptr(96995e6), OperatingIncomeUSD: fptr(114301e6),
				FreeCashFlowUSD: fptr(99584e6), TotalDebtUSD: fptr(111088e6), CashAndEquivalentsUSD: fptr(29965e6),
				TotalEquityUSD: fptr(62146e6), SharesDiluted: fptr(15812547000),
			},
			{
				FiscalYear: 2022, PeriodType: contracts.FiscalPeriodAnnual, PeriodEnd: &pe22,
				RevenueUSD: fptr(394328e6), NetIncomeUSD: fptr(99803e6), OperatingIncomeUSD: fptr(119437e6),
				FreeCashFlowUSD: fptr(111443e6), TotalDebtUSD: fptr(120069e6), CashAndEquivalentsUSD: fptr(23646e6),
				TotalEquityUSD: fptr(50672e6), SharesDiluted: fptr(16325819000),
			},
		},
	}
}

func TestAssessEquity(t *testing.T) {
	t.Run("overvalued mock snapshot at 225", func(t *testing.T) {
		a := AssessEquity(mockFundamentals(225.0), DefaultAssumptions())
		if a.DCF == nil || a.Quality == nil || a.Multiples == nil {
			t.Fatalf("expected DCF, Quality, and Multiples populated (verdict=%s)", a.ValuationVerdict)
		}
		if a.ValuationVerdict != contracts.ValuationVerdictOvervalued {
			t.Fatalf("expected overvalued at $225, got %s (upside=%v)", a.ValuationVerdict, a.DCF.UpsidePct)
		}
		if a.Confidence != contracts.ConfidenceHigh {
			t.Errorf("expected high confidence for 3 periods, got %s", a.Confidence)
		}
		// FCF declined from 2022 to 2024 => CAGR clamped to 0.0 floor.
		if a.DCF.FCFGrowthRate != 0.0 {
			t.Errorf("expected clamped 0.0 FCF growth, got %v", a.DCF.FCFGrowthRate)
		}
		if math.Abs(*a.Quality.NetMarginPct-(93736.0/391035.0*100.0)) > 1e-6 {
			t.Errorf("unexpected net margin: %v", *a.Quality.NetMarginPct)
		}
	})

	t.Run("undervalued at low price", func(t *testing.T) {
		a := AssessEquity(mockFundamentals(50.0), DefaultAssumptions())
		if a.ValuationVerdict != contracts.ValuationVerdictUndervalued {
			t.Fatalf("expected undervalued at $50, got %s", a.ValuationVerdict)
		}
	})

	t.Run("missing FCF yields unknown and low confidence", func(t *testing.T) {
		s := &contracts.FundamentalsSnapshot{
			Ticker:         "NEWCO",
			Source:         contracts.FundamentalsSourceSECEdgar,
			LatestPriceUSD: fptr(100.0),
			Periods: []contracts.FinancialPeriod{
				{FiscalYear: 2024, PeriodType: contracts.FiscalPeriodAnnual, RevenueUSD: fptr(10e6)},
			},
		}
		a := AssessEquity(s, DefaultAssumptions())
		if a.DCF != nil || a.ValuationVerdict != contracts.ValuationVerdictUnknown || a.Confidence != contracts.ConfidenceLow {
			t.Fatalf("unexpected assessment for missing FCF: %+v", a)
		}
	})

	t.Run("invalid discount rate <= terminal growth returns nil DCF", func(t *testing.T) {
		assumptions := DefaultAssumptions()
		assumptions.DiscountRate = 0.02
		a := AssessEquity(mockFundamentals(100.0), assumptions)
		if a.DCF != nil || a.ValuationVerdict != contracts.ValuationVerdictUnknown {
			t.Fatalf("expected nil DCF when discount <= terminal, got %+v", a.DCF)
		}
	})
}

func TestRecommend(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	holdings := &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		AsOf:   now,
		Positions: []contracts.Position{
			{Ticker: "AAPL", Quantity: 100, AssetClass: "US Equity", MarketValueUSD: 15000},
			{Ticker: "BND", Quantity: 850, AssetClass: "Fixed Income", MarketValueUSD: 85000},
		},
		TotalValueUSD: fptr(100000),
	}

	tests := []struct {
		name           string
		assessment     contracts.EquityAssessment
		ips            *contracts.InvestmentPolicyStatement
		holdings       *contracts.HoldingsSnapshot
		drift          *contracts.DriftReport
		wantDirection  contracts.RecommendationDirection
		wantConviction contracts.ConfidenceLevel
	}{
		{
			name: "excluded ticker always avoid high conviction",
			assessment: contracts.EquityAssessment{
				Ticker: "GME", ValuationVerdict: contracts.ValuationVerdictUndervalued,
				Confidence: contracts.ConfidenceHigh, DCF: &contracts.DcfResult{UpsidePct: fptr(50)},
			},
			ips: sampleIPS(), holdings: holdings,
			wantDirection: contracts.RecommendationAvoid, wantConviction: contracts.ConfidenceHigh,
		},
		{
			name: "overvalued and held -> trim",
			assessment: contracts.EquityAssessment{
				Ticker: "AAPL", ValuationVerdict: contracts.ValuationVerdictOvervalued,
				Confidence: contracts.ConfidenceHigh, DCF: &contracts.DcfResult{UpsidePct: fptr(-25)},
			},
			ips: sampleIPS(), holdings: holdings,
			wantDirection: contracts.RecommendationTrim, wantConviction: contracts.ConfidenceHigh,
		},
		{
			name: "overvalued and not held -> avoid",
			assessment: contracts.EquityAssessment{
				Ticker: "TSLA", ValuationVerdict: contracts.ValuationVerdictOvervalued,
				Confidence: contracts.ConfidenceMedium, DCF: &contracts.DcfResult{UpsidePct: fptr(-30)},
			},
			ips: sampleIPS(), holdings: holdings,
			wantDirection: contracts.RecommendationAvoid, wantConviction: contracts.ConfidenceMedium,
		},
		{
			name: "undervalued held with headroom -> add",
			assessment: contracts.EquityAssessment{
				Ticker: "AAPL", ValuationVerdict: contracts.ValuationVerdictUndervalued,
				Confidence: contracts.ConfidenceHigh, DCF: &contracts.DcfResult{UpsidePct: fptr(25)},
			},
			ips: sampleIPS(), holdings: holdings,
			wantDirection: contracts.RecommendationAdd, wantConviction: contracts.ConfidenceHigh,
		},
		{
			name: "undervalued not held -> buy",
			assessment: contracts.EquityAssessment{
				Ticker: "MSFT", ValuationVerdict: contracts.ValuationVerdictUndervalued,
				Confidence: contracts.ConfidenceHigh, DCF: &contracts.DcfResult{UpsidePct: fptr(25)},
			},
			ips: sampleIPS(), holdings: holdings,
			wantDirection: contracts.RecommendationBuy, wantConviction: contracts.ConfidenceHigh,
		},
		{
			name: "undervalued but sleeve over-allocated -> hold downgraded",
			assessment: contracts.EquityAssessment{
				Ticker: "AAPL", ValuationVerdict: contracts.ValuationVerdictUndervalued,
				Confidence: contracts.ConfidenceHigh, DCF: &contracts.DcfResult{UpsidePct: fptr(25)},
			},
			ips: sampleIPS(), holdings: holdings,
			drift: &contracts.DriftReport{
				Bands: []contracts.DriftBandItem{
					{AssetClass: "US Equity", CurrentPercent: 80, TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
				},
			},
			wantDirection: contracts.RecommendationHold, wantConviction: contracts.ConfidenceMedium,
		},
		{
			name: "unknown verdict -> hold low conviction",
			assessment: contracts.EquityAssessment{
				Ticker: "NEWCO", ValuationVerdict: contracts.ValuationVerdictUnknown,
				Confidence: contracts.ConfidenceLow,
			},
			ips: sampleIPS(), holdings: holdings,
			wantDirection: contracts.RecommendationHold, wantConviction: contracts.ConfidenceLow,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := Recommend(&tc.assessment, tc.ips, tc.holdings, tc.drift)
			if rec.Direction != tc.wantDirection {
				t.Errorf("Direction=%s, want %s", rec.Direction, tc.wantDirection)
			}
			if rec.Conviction != tc.wantConviction {
				t.Errorf("Conviction=%s, want %s", rec.Conviction, tc.wantConviction)
			}
		})
	}
}

func TestRecommend_IgnoresInflatedTotal(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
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
}
