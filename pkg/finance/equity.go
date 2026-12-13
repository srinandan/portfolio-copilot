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
	"fmt"
	"math"
	"strings"
	"time"

	"portfolio-copilot/pkg/contracts"
)

var equityDisclaimers = []string{
	"Model-derived estimate for informational purposes only; not investment advice.",
	"A DCF is highly sensitive to its growth and discount-rate assumptions.",
}

// ValuationAssumptions holds tunable DCF and verdict parameters.
type ValuationAssumptions struct {
	DiscountRate            float64
	TerminalGrowthRate      float64
	ProjectionYears         int
	DefaultFCFGrowth        float64
	FCFGrowthFloor          float64
	FCFGrowthCap            float64
	UndervaluedThresholdPct float64
	OvervaluedThresholdPct  float64
}

// DefaultAssumptions returns sensible large-cap US equity DCF defaults.
func DefaultAssumptions() ValuationAssumptions {
	return ValuationAssumptions{
		DiscountRate:            0.09,
		TerminalGrowthRate:      0.025,
		ProjectionYears:         5,
		DefaultFCFGrowth:        0.04,
		FCFGrowthFloor:          0.0,
		FCFGrowthCap:            0.12,
		UndervaluedThresholdPct: 15.0,
		OvervaluedThresholdPct:  15.0,
	}
}

func cagr(first, last *float64, years int) *float64 {
	if first == nil || last == nil || years <= 0 || *first <= 0 || *last <= 0 {
		return nil
	}
	v := math.Pow(*last / *first, 1.0/float64(years)) - 1.0
	return &v
}

func annualPeriods(s *contracts.FundamentalsSnapshot) []contracts.FinancialPeriod {
	var out []contracts.FinancialPeriod
	for _, p := range s.Periods {
		if p.PeriodType == contracts.FiscalPeriodAnnual {
			out = append(out, p)
		}
	}
	return out
}

func fcfGrowth(periods []contracts.FinancialPeriod, a ValuationAssumptions) float64 {
	type pair struct {
		year int
		fcf  float64
	}
	var fcfs []pair
	for _, p := range periods {
		if p.FreeCashFlowUSD != nil {
			fcfs = append(fcfs, pair{year: p.FiscalYear, fcf: *p.FreeCashFlowUSD})
		}
	}
	growth := a.DefaultFCFGrowth
	if len(fcfs) >= 2 {
		newest := fcfs[0]
		oldest := fcfs[len(fcfs)-1]
		if derived := cagr(&oldest.fcf, &newest.fcf, newest.year-oldest.year); derived != nil {
			growth = *derived
		}
	}
	return math.Max(a.FCFGrowthFloor, math.Min(a.FCFGrowthCap, growth))
}

func computeDCF(s *contracts.FundamentalsSnapshot, periods []contracts.FinancialPeriod, a ValuationAssumptions) *contracts.DcfResult {
	if len(periods) == 0 {
		return nil
	}
	latest := periods[0]
	if latest.FreeCashFlowUSD == nil || *latest.FreeCashFlowUSD <= 0 {
		return nil
	}
	if a.DiscountRate <= a.TerminalGrowthRate {
		return nil
	}

	baseFCF := *latest.FreeCashFlowUSD
	g := fcfGrowth(periods, a)
	r := a.DiscountRate
	tg := a.TerminalGrowthRate
	n := a.ProjectionYears

	var pvSum float64
	fcfT := baseFCF
	for t := 1; t <= n; t++ {
		fcfT = baseFCF * math.Pow(1+g, float64(t))
		pvSum += fcfT / math.Pow(1+r, float64(t))
	}
	terminalValue := fcfT * (1 + tg) / (r - tg)
	pvTerminal := terminalValue / math.Pow(1+r, float64(n))
	ev := pvSum + pvTerminal

	var netDebt *float64
	if latest.TotalDebtUSD != nil || latest.CashAndEquivalentsUSD != nil {
		var debt, cash float64
		if latest.TotalDebtUSD != nil {
			debt = *latest.TotalDebtUSD
		}
		if latest.CashAndEquivalentsUSD != nil {
			cash = *latest.CashAndEquivalentsUSD
		}
		nd := debt - cash
		netDebt = &nd
	}
	equityVal := ev
	if netDebt != nil {
		equityVal = ev - *netDebt
	}

	shares := s.SharesOutstanding
	if shares == nil || *shares <= 0 {
		shares = latest.SharesDiluted
	}
	var intrinsicPerShare *float64
	if shares != nil && *shares > 0 {
		v := equityVal / *shares
		intrinsicPerShare = &v
	}

	var upside *float64
	if intrinsicPerShare != nil && s.LatestPriceUSD != nil && *s.LatestPriceUSD > 0 {
		u := (*intrinsicPerShare - *s.LatestPriceUSD) / *s.LatestPriceUSD * 100.0
		upside = &u
	}

	return &contracts.DcfResult{
		IntrinsicValuePerShareUSD: intrinsicPerShare,
		CurrentPriceUSD:           s.LatestPriceUSD,
		UpsidePct:                 upside,
		EnterpriseValueUSD:        &ev,
		EquityValueUSD:            &equityVal,
		NetDebtUSD:                netDebt,
		BaseFCFUSD:                &baseFCF,
		FCFGrowthRate:             g,
		DiscountRate:              r,
		TerminalGrowthRate:        tg,
		ProjectionYears:           n,
	}
}

func optDiv(numer, denom *float64, scale float64) *float64 {
	if numer == nil || denom == nil || *denom == 0 {
		return nil
	}
	v := (*numer / *denom) * scale
	return &v
}

func computeQuality(periods []contracts.FinancialPeriod) *contracts.QualityMetrics {
	if len(periods) == 0 {
		return nil
	}
	latest := periods[0]

	type revPair struct {
		year int
		rev  float64
	}
	var revs []revPair
	for _, p := range periods {
		if p.RevenueUSD != nil {
			revs = append(revs, revPair{year: p.FiscalYear, rev: *p.RevenueUSD})
		}
	}
	var revCAGR *float64
	if len(revs) >= 2 {
		if d := cagr(&revs[len(revs)-1].rev, &revs[0].rev, revs[0].year-revs[len(revs)-1].year); d != nil {
			v := *d * 100.0
			revCAGR = &v
		}
	}

	return &contracts.QualityMetrics{
		NetMarginPct:      optDiv(latest.NetIncomeUSD, latest.RevenueUSD, 100.0),
		FCFMarginPct:      optDiv(latest.FreeCashFlowUSD, latest.RevenueUSD, 100.0),
		RevenueCAGRPct:    revCAGR,
		ReturnOnEquityPct: optDiv(latest.NetIncomeUSD, latest.TotalEquityUSD, 100.0),
		DebtToEquity:      optDiv(latest.TotalDebtUSD, latest.TotalEquityUSD, 1.0),
	}
}

func computeMultiples(s *contracts.FundamentalsSnapshot, periods []contracts.FinancialPeriod, dcf *contracts.DcfResult) *contracts.TradingMultiples {
	if len(periods) == 0 || s.LatestPriceUSD == nil || *s.LatestPriceUSD <= 0 {
		return nil
	}
	latest := periods[0]
	shares := s.SharesOutstanding
	if shares == nil || *shares <= 0 {
		shares = latest.SharesDiluted
	}
	if shares == nil || *shares <= 0 {
		return nil
	}
	price := *s.LatestPriceUSD
	marketCap := price * *shares
	eps := optDiv(latest.NetIncomeUSD, shares, 1.0)
	ev := marketCap
	if dcf != nil && dcf.NetDebtUSD != nil {
		ev += *dcf.NetDebtUSD
	}
	return &contracts.TradingMultiples{
		MarketCapUSD:        &marketCap,
		PriceToEarnings:     optDiv(&price, eps, 1.0),
		PriceToFCF:          optDiv(&marketCap, latest.FreeCashFlowUSD, 1.0),
		EVToOperatingIncome: optDiv(&ev, latest.OperatingIncomeUSD, 1.0),
	}
}

func valuationVerdict(dcf *contracts.DcfResult, a ValuationAssumptions) contracts.ValuationVerdict {
	if dcf == nil || dcf.UpsidePct == nil {
		return contracts.ValuationVerdictUnknown
	}
	if *dcf.UpsidePct >= a.UndervaluedThresholdPct {
		return contracts.ValuationVerdictUndervalued
	}
	if *dcf.UpsidePct <= -a.OvervaluedThresholdPct {
		return contracts.ValuationVerdictOvervalued
	}
	return contracts.ValuationVerdictFairlyValued
}

func assessmentConfidence(dcf *contracts.DcfResult, numPeriods int) contracts.ConfidenceLevel {
	if dcf == nil || dcf.UpsidePct == nil {
		return contracts.ConfidenceLow
	}
	if numPeriods >= 3 {
		return contracts.ConfidenceHigh
	}
	return contracts.ConfidenceMedium
}

func driversAndRisks(q *contracts.QualityMetrics, dcf *contracts.DcfResult) ([]string, []string) {
	drivers := []string{}
	risks := []string{}
	if q != nil {
		if q.FCFMarginPct != nil {
			drivers = append(drivers, fmt.Sprintf("Free-cash-flow margin of %.1f%%.", *q.FCFMarginPct))
		}
		if q.RevenueCAGRPct != nil {
			msg := fmt.Sprintf("Revenue CAGR of %.1f%% over the reported window.", *q.RevenueCAGRPct)
			if *q.RevenueCAGRPct >= 0 {
				drivers = append(drivers, msg)
			} else {
				risks = append(risks, msg)
			}
		}
		if q.NetMarginPct != nil && *q.NetMarginPct < 0 {
			risks = append(risks, fmt.Sprintf("Unprofitable on a net basis (net margin %.1f%%).", *q.NetMarginPct))
		}
		if q.DebtToEquity != nil && *q.DebtToEquity > 2.0 {
			risks = append(risks, fmt.Sprintf("Elevated leverage (debt/equity %.1f).", *q.DebtToEquity))
		}
	}
	if dcf != nil && dcf.UpsidePct != nil {
		if *dcf.UpsidePct >= 0 {
			drivers = append(drivers, fmt.Sprintf("DCF implies about %.0f%% upside to intrinsic value.", *dcf.UpsidePct))
		} else {
			risks = append(risks, fmt.Sprintf("Trades about %.0f%% above DCF intrinsic value.", math.Abs(*dcf.UpsidePct)))
		}
	}
	return drivers, risks
}

// AssessEquity builds a standalone EquityAssessment from a FundamentalsSnapshot.
func AssessEquity(snapshot *contracts.FundamentalsSnapshot, assumptions ValuationAssumptions) contracts.EquityAssessment {
	periods := annualPeriods(snapshot)
	dcf := computeDCF(snapshot, periods, assumptions)
	quality := computeQuality(periods)
	multiples := computeMultiples(snapshot, periods, dcf)
	verdict := valuationVerdict(dcf, assumptions)
	confidence := assessmentConfidence(dcf, len(periods))
	drivers, risks := driversAndRisks(quality, dcf)

	disclaimers := make([]string, len(equityDisclaimers))
	copy(disclaimers, equityDisclaimers)

	return contracts.EquityAssessment{
		Ticker:           strings.ToUpper(snapshot.Ticker),
		CompanyName:      snapshot.CompanyName,
		AsOf:             time.Now().UTC(),
		DataSource:       string(snapshot.Source),
		DCF:              dcf,
		Quality:          quality,
		Multiples:        multiples,
		ValuationVerdict: verdict,
		Confidence:       confidence,
		KeyDrivers:       drivers,
		KeyRisks:         risks,
		Disclaimers:      disclaimers,
	}
}
