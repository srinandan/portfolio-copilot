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
	"time"
)

// IPS constraint integrity floor (SEC-04, issue #355). Rejects permissive-but-
// schema-valid policies so the deterministic reviewer cannot be neutered,
// regardless of which write path produced the IPS.
const (
	concentrationLimitMinPercent  = 5.0
	concentrationLimitMaxPercent  = 50.0
	maxAllocationBandWidthPercent = 50.0
	allocationSumTargetPercent    = 100.0
	allocationSumTolerancePercent = 1.0
)

// IPSStatus defines allowed status values for an InvestmentPolicyStatement.
type IPSStatus string

const (
	IPSStatusDraft      IPSStatus = "draft"
	IPSStatusActive     IPSStatus = "active"
	IPSStatusSuperseded IPSStatus = "superseded"
)

// RiskTolerance defines allowed risk tolerance tiers.
type RiskTolerance string

const (
	RiskToleranceConservative RiskTolerance = "conservative"
	RiskToleranceModerate     RiskTolerance = "moderate"
	RiskToleranceAggressive   RiskTolerance = "aggressive"
)

// AccountType defines allowed account types across contracts.
type AccountType string

const (
	AccountTypeTaxable    AccountType = "taxable"
	AccountTypeRetirement AccountType = "retirement"
)

// RebalancingTriggerType defines allowed trigger mechanisms for rebalancing.
type RebalancingTriggerType string

const (
	RebalancingTriggerThreshold RebalancingTriggerType = "threshold"
	RebalancingTriggerCalendar  RebalancingTriggerType = "calendar"
	RebalancingTriggerBoth      RebalancingTriggerType = "both"
)

// Goal represents a financial goal in InvestmentPolicyStatement.
type Goal struct {
	Name            string  `json:"name" firestore:"name"`
	TargetAmountUSD float64 `json:"target_amount_usd" firestore:"target_amount_usd"`
	TargetDate      string  `json:"target_date" firestore:"target_date"` // format: date (e.g., YYYY-MM-DD)
}

// LiquidityNeeds represents liquidity needs of a user.
type LiquidityNeeds struct {
	ReserveMonths            *float64 `json:"reserve_months,omitempty" firestore:"reserve_months,omitempty"`
	KnownUpcomingExpensesUSD *float64 `json:"known_upcoming_expenses_usd,omitempty" firestore:"known_upcoming_expenses_usd,omitempty"`
}

// AllocationBand represents a target allocation band for an asset class.
type AllocationBand struct {
	AssetClass    string  `json:"asset_class" firestore:"asset_class"`
	TargetPercent float64 `json:"target_percent" firestore:"target_percent"`
	MinPercent    float64 `json:"min_percent" firestore:"min_percent"`
	MaxPercent    float64 `json:"max_percent" firestore:"max_percent"`
}

// Constraints represents constraints on investment policies.
type Constraints struct {
	ExcludedTickers           []string     `json:"excluded_tickers,omitempty" firestore:"excluded_tickers,omitempty"`
	ExcludedSectors           []string     `json:"excluded_sectors,omitempty" firestore:"excluded_sectors,omitempty"`
	ConcentrationLimitPercent float64      `json:"concentration_limit_percent" firestore:"concentration_limit_percent"`
	TaxLossHarvestingEnabled  *bool        `json:"tax_loss_harvesting_enabled,omitempty" firestore:"tax_loss_harvesting_enabled,omitempty"`
	AccountType               *AccountType `json:"account_type,omitempty" firestore:"account_type,omitempty"` // taxable, retirement
}

// RebalancingRules represents rules for portfolio rebalancing.
type RebalancingRules struct {
	TriggerType              *RebalancingTriggerType `json:"trigger_type,omitempty" firestore:"trigger_type,omitempty"` // threshold, calendar, both
	DriftThresholdPercent    *float64                `json:"drift_threshold_percent,omitempty" firestore:"drift_threshold_percent,omitempty"`
	RebalancingFrequencyDays *int                    `json:"rebalancing_frequency_days,omitempty" firestore:"rebalancing_frequency_days,omitempty"`
}

// InvestmentPolicyStatement represents the reference plan produced by Goals & Onboarding.
// Append-only: a change creates a new version rather than editing in place.
type InvestmentPolicyStatement struct {
	IPSID                        string            `json:"ips_id" firestore:"ips_id"`
	UserID                       string            `json:"user_id" firestore:"user_id"`
	Version                      int               `json:"version" firestore:"version"`
	Status                       IPSStatus         `json:"status" firestore:"status"` // draft, active, superseded
	SupersededBy                 *string           `json:"superseded_by,omitempty" firestore:"superseded_by,omitempty"`
	EffectiveDate                string            `json:"effective_date" firestore:"effective_date"` // format: date
	RiskTolerance                RiskTolerance     `json:"risk_tolerance" firestore:"risk_tolerance"` // conservative, moderate, aggressive
	TimeHorizonYears             int               `json:"time_horizon_years" firestore:"time_horizon_years"`
	Goals                        []Goal            `json:"goals,omitempty" firestore:"goals,omitempty"`
	LiquidityNeeds               *LiquidityNeeds   `json:"liquidity_needs,omitempty" firestore:"liquidity_needs,omitempty"`
	TargetAllocation             []AllocationBand  `json:"target_allocation" firestore:"target_allocation"`
	Constraints                  Constraints       `json:"constraints" firestore:"constraints"`
	RebalancingRules             *RebalancingRules `json:"rebalancing_rules,omitempty" firestore:"rebalancing_rules,omitempty"`
	ApprovalRequiredAboveUSD     *float64          `json:"approval_required_above_usd,omitempty" firestore:"approval_required_above_usd,omitempty"`
	ApprovalRequiredAbovePercent *float64          `json:"approval_required_above_percent,omitempty" firestore:"approval_required_above_percent,omitempty"`
	CreatedAt                    time.Time         `json:"created_at" firestore:"created_at"`
	UpdatedAt                    *time.Time        `json:"updated_at,omitempty" firestore:"updated_at,omitempty"`
}

// IsActive returns true if the status of the IPS is active.
func (ips *InvestmentPolicyStatement) IsActive() bool {
	return ips.Status == IPSStatusActive
}

// Validate returns true if the IPS meets basic schema validation rules.
func (ips *InvestmentPolicyStatement) Validate() bool {
	if ips.IPSID == "" || ips.UserID == "" || ips.EffectiveDate == "" || ips.CreatedAt.IsZero() {
		return false
	}
	switch ips.Status {
	case IPSStatusDraft, IPSStatusActive, IPSStatusSuperseded:
	default:
		return false
	}
	switch ips.RiskTolerance {
	case RiskToleranceConservative, RiskToleranceModerate, RiskToleranceAggressive:
	default:
		return false
	}
	if ips.Version < 1 || ips.TimeHorizonYears < 0 {
		return false
	}
	for _, g := range ips.Goals {
		if g.Name == "" || g.TargetAmountUSD < 0 || g.TargetDate == "" {
			return false
		}
	}
	if ips.LiquidityNeeds != nil {
		if ips.LiquidityNeeds.ReserveMonths != nil && *ips.LiquidityNeeds.ReserveMonths < 0 {
			return false
		}
		if ips.LiquidityNeeds.KnownUpcomingExpensesUSD != nil && *ips.LiquidityNeeds.KnownUpcomingExpensesUSD < 0 {
			return false
		}
	}
	if len(ips.TargetAllocation) == 0 {
		return false
	}
	for _, allocation := range ips.TargetAllocation {
		if allocation.AssetClass == "" {
			return false
		}
		if allocation.TargetPercent < 0 || allocation.TargetPercent > 100 {
			return false
		}
		if allocation.MinPercent < 0 || allocation.MinPercent > 100 {
			return false
		}
		if allocation.MaxPercent < 0 || allocation.MaxPercent > 100 {
			return false
		}
		if allocation.MinPercent > allocation.TargetPercent || allocation.TargetPercent > allocation.MaxPercent {
			return false
		}
	}
	if ips.Constraints.ConcentrationLimitPercent < 0 || ips.Constraints.ConcentrationLimitPercent > 100 {
		return false
	}
	if ips.Constraints.AccountType != nil {
		switch *ips.Constraints.AccountType {
		case AccountTypeTaxable, AccountTypeRetirement:
		default:
			return false
		}
	}
	if ips.RebalancingRules != nil {
		if ips.RebalancingRules.TriggerType != nil {
			switch *ips.RebalancingRules.TriggerType {
			case RebalancingTriggerThreshold, RebalancingTriggerCalendar, RebalancingTriggerBoth:
			default:
				return false
			}
		}
		if ips.RebalancingRules.DriftThresholdPercent != nil && *ips.RebalancingRules.DriftThresholdPercent < 0 {
			return false
		}
		if ips.RebalancingRules.RebalancingFrequencyDays != nil && *ips.RebalancingRules.RebalancingFrequencyDays < 1 {
			return false
		}
	}
	if ips.ApprovalRequiredAboveUSD != nil && *ips.ApprovalRequiredAboveUSD < 0 {
		return false
	}
	if ips.ApprovalRequiredAbovePercent != nil && (*ips.ApprovalRequiredAbovePercent < 0 || *ips.ApprovalRequiredAbovePercent > 100) {
		return false
	}
	return true
}

// ValidateIntegrity enforces the SEC-04 constraint floor (issue #355): it rejects a
// defanged-but-schema-valid policy so the deterministic reviewer can't be turned into
// a rubber stamp. Fail closed — a corrupted IPS is rejected rather than silently
// clamped. Callers that persist an externally-supplied IPS (e.g. the document-upload
// handler and onboarding synthesizer) must gate on it.
func (ips *InvestmentPolicyStatement) ValidateIntegrity() error {
	c := ips.Constraints.ConcentrationLimitPercent
	if c < concentrationLimitMinPercent || c > concentrationLimitMaxPercent {
		return fmt.Errorf(
			"concentration_limit_percent must be between %.0f and %.0f to remain a credible guardrail (got %g)",
			concentrationLimitMinPercent, concentrationLimitMaxPercent, c,
		)
	}
	var sum float64
	for _, a := range ips.TargetAllocation {
		if a.MaxPercent-a.MinPercent > maxAllocationBandWidthPercent {
			return fmt.Errorf(
				"allocation band for %q is too wide (%g-%g%%): a band wider than %.0f points can never constrain drift",
				a.AssetClass, a.MinPercent, a.MaxPercent, maxAllocationBandWidthPercent,
			)
		}
		sum += a.TargetPercent
	}
	if math.Abs(sum-allocationSumTargetPercent) > allocationSumTolerancePercent {
		return fmt.Errorf("target_allocation target_percent must sum to ~%.0f%% (got %.2f%%)", allocationSumTargetPercent, sum)
	}
	return nil
}

// OnboardingProfile represents the combined active onboarding profile returned to the frontend.
type OnboardingProfile struct {
	HasActiveIPS                 bool             `json:"has_active_ips"`
	UserID                       string           `json:"user_id"`
	IPSID                        string           `json:"ips_id,omitempty"`
	Version                      int              `json:"version,omitempty"`
	Goals                        []Goal           `json:"goals,omitempty"`
	TimeHorizonYears             int              `json:"time_horizon_years,omitempty"`
	KnownUpcomingExpensesUSD     float64          `json:"known_upcoming_expenses_usd,omitempty"`
	ReserveMonths                float64          `json:"reserve_months,omitempty"`
	RiskTolerance                RiskTolerance    `json:"risk_tolerance,omitempty"`
	TargetBands                  []AllocationBand `json:"target_bands,omitempty"`
	Constraints                  *Constraints     `json:"constraints,omitempty"`
	ApprovalRequiredAboveUSD     float64          `json:"approval_required_above_usd,omitempty"`
	ApprovalRequiredAbovePercent float64          `json:"approval_required_above_percent,omitempty"`
	Liabilities                  []Liability      `json:"liabilities,omitempty"`
}
