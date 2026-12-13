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

package contracts

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

// FundamentalsSource identifies where a FundamentalsSnapshot's data originated.
type FundamentalsSource string

const (
	FundamentalsSourceSECEdgar        FundamentalsSource = "sec_edgar"
	FundamentalsSourceFundamentalsAPI FundamentalsSource = "fundamentals_api"
	FundamentalsSourceMock            FundamentalsSource = "mock"
)

// FiscalPeriodType defines the granularity of a reported financial period.
type FiscalPeriodType string

const (
	FiscalPeriodAnnual    FiscalPeriodType = "annual"
	FiscalPeriodQuarterly FiscalPeriodType = "quarterly"
)

// FinancialPeriod holds key line items for a single reported fiscal period.
// Every figure is optional because coverage varies by filer and period.
type FinancialPeriod struct {
	FiscalYear            int              `json:"fiscal_year" firestore:"fiscal_year"`
	PeriodType            FiscalPeriodType `json:"period_type" firestore:"period_type"`
	PeriodEnd             *string          `json:"period_end,omitempty" firestore:"period_end,omitempty"`
	RevenueUSD            *float64         `json:"revenue_usd,omitempty" firestore:"revenue_usd,omitempty"`
	NetIncomeUSD          *float64         `json:"net_income_usd,omitempty" firestore:"net_income_usd,omitempty"`
	OperatingIncomeUSD    *float64         `json:"operating_income_usd,omitempty" firestore:"operating_income_usd,omitempty"`
	OperatingCashFlowUSD  *float64         `json:"operating_cash_flow_usd,omitempty" firestore:"operating_cash_flow_usd,omitempty"`
	CapitalExpenditureUSD *float64         `json:"capital_expenditure_usd,omitempty" firestore:"capital_expenditure_usd,omitempty"`
	FreeCashFlowUSD       *float64         `json:"free_cash_flow_usd,omitempty" firestore:"free_cash_flow_usd,omitempty"`
	TotalDebtUSD          *float64         `json:"total_debt_usd,omitempty" firestore:"total_debt_usd,omitempty"`
	CashAndEquivalentsUSD *float64         `json:"cash_and_equivalents_usd,omitempty" firestore:"cash_and_equivalents_usd,omitempty"`
	TotalAssetsUSD        *float64         `json:"total_assets_usd,omitempty" firestore:"total_assets_usd,omitempty"`
	TotalEquityUSD        *float64         `json:"total_equity_usd,omitempty" firestore:"total_equity_usd,omitempty"`
	SharesDiluted         *float64         `json:"shares_diluted,omitempty" firestore:"shares_diluted,omitempty"`
}

// FundamentalsSnapshot holds normalized, cacheable fundamentals for a single equity.
// Periods are ordered most-recent-first. Public financial data only (no user data).
type FundamentalsSnapshot struct {
	Ticker            string             `json:"ticker" firestore:"ticker"`
	CompanyName       *string            `json:"company_name,omitempty" firestore:"company_name,omitempty"`
	CIK               *string            `json:"cik,omitempty" firestore:"cik,omitempty"`
	Currency          string             `json:"currency" firestore:"currency"`
	Periods           []FinancialPeriod  `json:"periods" firestore:"periods"`
	LatestPriceUSD    *float64           `json:"latest_price_usd,omitempty" firestore:"latest_price_usd,omitempty"`
	SharesOutstanding *float64           `json:"shares_outstanding,omitempty" firestore:"shares_outstanding,omitempty"`
	Source            FundamentalsSource `json:"source" firestore:"source"`
	AsOf              time.Time          `json:"as_of" firestore:"as_of"`
}

// LatestAnnual returns the most recent annual period, or nil if none exist.
func (s *FundamentalsSnapshot) LatestAnnual() *FinancialPeriod {
	for i := range s.Periods {
		if s.Periods[i].PeriodType == FiscalPeriodAnnual {
			return &s.Periods[i]
		}
	}
	return nil
}

// ConfidenceLevel classifies confidence in an assessment or recommendation.
type ConfidenceLevel string

const (
	ConfidenceLow    ConfidenceLevel = "low"
	ConfidenceMedium ConfidenceLevel = "medium"
	ConfidenceHigh   ConfidenceLevel = "high"
)

// ValuationVerdict is the standalone valuation lean derived from intrinsic value vs. market price.
type ValuationVerdict string

const (
	ValuationVerdictUndervalued  ValuationVerdict = "undervalued"
	ValuationVerdictFairlyValued ValuationVerdict = "fairly_valued"
	ValuationVerdictOvervalued   ValuationVerdict = "overvalued"
	ValuationVerdictUnknown      ValuationVerdict = "unknown"
)

// DcfResult holds outputs of the discounted-cash-flow model and its assumptions.
type DcfResult struct {
	IntrinsicValuePerShareUSD *float64 `json:"intrinsic_value_per_share_usd,omitempty"`
	CurrentPriceUSD           *float64 `json:"current_price_usd,omitempty"`
	UpsidePct                 *float64 `json:"upside_pct,omitempty"`
	EnterpriseValueUSD        *float64 `json:"enterprise_value_usd,omitempty"`
	EquityValueUSD            *float64 `json:"equity_value_usd,omitempty"`
	NetDebtUSD                *float64 `json:"net_debt_usd,omitempty"`
	BaseFCFUSD                *float64 `json:"base_fcf_usd,omitempty"`
	FCFGrowthRate             float64  `json:"fcf_growth_rate"`
	DiscountRate              float64  `json:"discount_rate"`
	TerminalGrowthRate        float64  `json:"terminal_growth_rate"`
	ProjectionYears           int      `json:"projection_years"`
}

// QualityMetrics holds fundamental quality ratios from the latest annual period.
type QualityMetrics struct {
	NetMarginPct      *float64 `json:"net_margin_pct,omitempty"`
	FCFMarginPct      *float64 `json:"fcf_margin_pct,omitempty"`
	RevenueCAGRPct    *float64 `json:"revenue_cagr_pct,omitempty"`
	ReturnOnEquityPct *float64 `json:"return_on_equity_pct,omitempty"`
	DebtToEquity      *float64 `json:"debt_to_equity,omitempty"`
}

// TradingMultiples holds trading multiples for a single equity.
type TradingMultiples struct {
	MarketCapUSD        *float64 `json:"market_cap_usd,omitempty"`
	PriceToEarnings     *float64 `json:"price_to_earnings,omitempty"`
	PriceToFCF          *float64 `json:"price_to_fcf,omitempty"`
	EVToOperatingIncome *float64 `json:"ev_to_operating_income,omitempty"`
}

// EquityAssessment is the standalone, user-independent assessment of a single equity.
type EquityAssessment struct {
	Ticker           string            `json:"ticker"`
	CompanyName      *string           `json:"company_name,omitempty"`
	AsOf             time.Time         `json:"as_of"`
	DataSource       string            `json:"data_source"`
	DCF              *DcfResult        `json:"dcf,omitempty"`
	Quality          *QualityMetrics   `json:"quality,omitempty"`
	Multiples        *TradingMultiples `json:"multiples,omitempty"`
	ValuationVerdict ValuationVerdict  `json:"valuation_verdict"`
	Confidence       ConfidenceLevel   `json:"confidence"`
	KeyDrivers       []string          `json:"key_drivers"`
	KeyRisks         []string          `json:"key_risks"`
	Disclaimers      []string          `json:"disclaimers"`
}

// RecommendationDirection is the advisory lean for a single equity.
type RecommendationDirection string

const (
	RecommendationBuy   RecommendationDirection = "buy"
	RecommendationAdd   RecommendationDirection = "add"
	RecommendationHold  RecommendationDirection = "hold"
	RecommendationTrim  RecommendationDirection = "trim"
	RecommendationAvoid RecommendationDirection = "avoid"
)

// SuitabilityFactor is one transparent input into an EquityRecommendation.
type SuitabilityFactor struct {
	Name      string `json:"name"`
	Detail    string `json:"detail"`
	Favorable *bool  `json:"favorable,omitempty"`
}

// EquityRecommendation is an advisory recommendation for a single equity personalized to user policy.
type EquityRecommendation struct {
	Ticker                string                  `json:"ticker"`
	AsOf                  time.Time               `json:"as_of"`
	Direction             RecommendationDirection `json:"direction"`
	Conviction            ConfidenceLevel         `json:"conviction"`
	Rationale             string                  `json:"rationale"`
	ValuationVerdict      ValuationVerdict        `json:"valuation_verdict"`
	UpsidePct             *float64                `json:"upside_pct,omitempty"`
	AssessmentConfidence  ConfidenceLevel         `json:"assessment_confidence"`
	AlreadyHeld           bool                    `json:"already_held"`
	CurrentWeightPct      float64                 `json:"current_weight_pct"`
	ConcentrationLimitPct *float64                `json:"concentration_limit_pct,omitempty"`
	HeadroomPct           *float64                `json:"headroom_pct,omitempty"`
	SuitabilityFactors    []SuitabilityFactor     `json:"suitability_factors"`
	KeyRisks              []string                `json:"key_risks"`
	Disclaimers           []string                `json:"disclaimers"`
}

var validOnboardingUserID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// GoalsOnboardingResult is the structured payload produced by the onboarding wizard or interview.
type GoalsOnboardingResult struct {
	UserID                string            `json:"user_id"`
	PrimaryGoal           *Goal             `json:"primary_goal,omitempty"`
	AdditionalGoals       []Goal            `json:"additional_goals,omitempty"`
	RiskTolerance         RiskTolerance     `json:"risk_tolerance"`
	TimeHorizonYears      int               `json:"time_horizon_years"`
	TargetAllocation      []AllocationBand  `json:"target_allocation"`
	Constraints           *Constraints      `json:"constraints,omitempty"`
	LiquidityNeeds        *LiquidityNeeds   `json:"liquidity_needs,omitempty"`
	RebalancingRules      *RebalancingRules `json:"rebalancing_rules,omitempty"`
	IdentifiedLiabilities []Liability       `json:"identified_liabilities,omitempty"`
	InterviewSummary      string            `json:"interview_summary"`
}

// Validate checks format, bounds, and SEC-04 allocation integrity on GoalsOnboardingResult.
func (r *GoalsOnboardingResult) Validate() error {
	trimmed := strings.TrimSpace(r.UserID)
	if !validOnboardingUserID.MatchString(trimmed) {
		return fmt.Errorf("invalid user_id format: %q", r.UserID)
	}
	r.UserID = trimmed

	switch r.RiskTolerance {
	case RiskToleranceConservative, RiskToleranceModerate, RiskToleranceAggressive:
	default:
		return fmt.Errorf("invalid risk_tolerance: %q", r.RiskTolerance)
	}
	if r.TimeHorizonYears < 0 || r.TimeHorizonYears > 100 {
		return fmt.Errorf("time_horizon_years must be between 0 and 100 (got %d)", r.TimeHorizonYears)
	}
	if len(r.TargetAllocation) == 0 {
		return fmt.Errorf("target_allocation must not be empty")
	}

	var sum float64
	for _, a := range r.TargetAllocation {
		if a.AssetClass == "" {
			return fmt.Errorf("target_allocation asset_class must not be empty")
		}
		if a.MinPercent < 0 || a.MaxPercent > 100 || a.MinPercent > a.TargetPercent || a.TargetPercent > a.MaxPercent {
			return fmt.Errorf("invalid allocation band for %q: min=%g target=%g max=%g", a.AssetClass, a.MinPercent, a.TargetPercent, a.MaxPercent)
		}
		if a.MaxPercent-a.MinPercent > maxAllocationBandWidthPercent {
			return fmt.Errorf("allocation band for %q is too wide (%g-%g%%): max width is %.0f points", a.AssetClass, a.MinPercent, a.MaxPercent, maxAllocationBandWidthPercent)
		}
		sum += a.TargetPercent
	}
	if math.Abs(sum-allocationSumTargetPercent) > allocationSumTolerancePercent {
		return fmt.Errorf("target_allocation target_percent must sum to ~%.0f%% (got %.2f%%)", allocationSumTargetPercent, sum)
	}
	return nil
}
