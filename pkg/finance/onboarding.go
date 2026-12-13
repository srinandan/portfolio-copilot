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
	"time"

	"github.com/google/uuid"
	"portfolio-copilot/pkg/contracts"
)

// CalculateRiskTolerance deterministically maps time horizon and drawdown reaction to a RiskTolerance tier.
// Reaction is one of "sell", "hold", "buy_more".
func CalculateRiskTolerance(timeHorizonYears int, drawdownReaction string) contracts.RiskTolerance {
	if drawdownReaction == "sell" {
		return contracts.RiskToleranceConservative
	}
	if timeHorizonYears >= 15 {
		return contracts.RiskToleranceAggressive
	}
	return contracts.RiskToleranceModerate
}

// DefaultAllocationBands returns starter target allocation bands for a RiskTolerance tier.
func DefaultAllocationBands(risk contracts.RiskTolerance) ([]contracts.AllocationBand, error) {
	switch risk {
	case contracts.RiskToleranceConservative:
		return []contracts.AllocationBand{
			{AssetClass: "equity", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
			{AssetClass: "bonds", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
			{AssetClass: "cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
		}, nil
	case contracts.RiskToleranceModerate:
		return []contracts.AllocationBand{
			{AssetClass: "equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
			{AssetClass: "bonds", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
			{AssetClass: "cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
		}, nil
	case contracts.RiskToleranceAggressive:
		return []contracts.AllocationBand{
			{AssetClass: "equity", TargetPercent: 85, MinPercent: 75, MaxPercent: 95},
			{AssetClass: "bonds", TargetPercent: 10, MinPercent: 0, MaxPercent: 20},
			{AssetClass: "cash", TargetPercent: 5, MinPercent: 0, MaxPercent: 10},
		}, nil
	default:
		return nil, fmt.Errorf("unknown risk tolerance: %q", risk)
	}
}

// OnboardingArtifacts groups the validated records constructed from a GoalsOnboardingResult.
type OnboardingArtifacts struct {
	IPS         *contracts.InvestmentPolicyStatement
	Liabilities *contracts.LiabilitiesSnapshot
	AuditEntry  *contracts.AuditLogEntry
}

// BuildOnboardingArtifacts constructs a validated active IPS, LiabilitiesSnapshot, and
// AuditLogEntry from a GoalsOnboardingResult. If existingIPS is non-nil, its IPSID is
// reused and its version incremented (event type ips_superseded); otherwise version 1 is
// created with a fresh UUID (event type ips_created).
func BuildOnboardingArtifacts(
	result *contracts.GoalsOnboardingResult,
	existingIPS *contracts.InvestmentPolicyStatement,
	approvalAboveUSD *float64,
	approvalAbovePct *float64,
	now time.Time,
) (*OnboardingArtifacts, error) {
	if result == nil {
		return nil, fmt.Errorf("onboarding result is nil")
	}
	if err := result.Validate(); err != nil {
		return nil, fmt.Errorf("invalid onboarding result: %w", err)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var ipsID string
	var version int
	var eventType contracts.AuditEventType
	if existingIPS != nil {
		ipsID = existingIPS.IPSID
		version = existingIPS.Version + 1
		eventType = contracts.AuditEventIPSSuperseded
	} else {
		ipsID = uuid.NewString()
		version = 1
		eventType = contracts.AuditEventIPSCreated
	}

	var goals []contracts.Goal
	if result.PrimaryGoal != nil {
		goals = append(goals, *result.PrimaryGoal)
	}
	goals = append(goals, result.AdditionalGoals...)

	constraints := contracts.Constraints{ConcentrationLimitPercent: 15.0}
	if result.Constraints != nil {
		constraints = *result.Constraints
	}
	liquidity := &contracts.LiquidityNeeds{}
	if result.LiquidityNeeds != nil {
		liquidity = result.LiquidityNeeds
	}

	newIPS := &contracts.InvestmentPolicyStatement{
		IPSID:                        ipsID,
		UserID:                       result.UserID,
		Version:                      version,
		Status:                       contracts.IPSStatusActive,
		EffectiveDate:                now.Format("2006-01-02"),
		RiskTolerance:                result.RiskTolerance,
		TimeHorizonYears:             result.TimeHorizonYears,
		Goals:                        goals,
		LiquidityNeeds:               liquidity,
		TargetAllocation:             result.TargetAllocation,
		Constraints:                  constraints,
		RebalancingRules:             result.RebalancingRules,
		ApprovalRequiredAboveUSD:     approvalAboveUSD,
		ApprovalRequiredAbovePercent: approvalAbovePct,
		CreatedAt:                    now,
	}

	if !newIPS.Validate() {
		return nil, fmt.Errorf("synthesized IPS failed schema validation")
	}
	if err := newIPS.ValidateIntegrity(); err != nil {
		return nil, fmt.Errorf("synthesized IPS failed integrity check: %w", err)
	}

	liabs := result.IdentifiedLiabilities
	if liabs == nil {
		liabs = []contracts.Liability{}
	}
	liabSnapshot := &contracts.LiabilitiesSnapshot{
		UserID:      result.UserID,
		AsOf:        now,
		Liabilities: liabs,
	}
	if !liabSnapshot.Validate() {
		return nil, fmt.Errorf("synthesized liabilities snapshot failed validation")
	}

	userID := result.UserID
	detail := fmt.Sprintf("IPS %s version %d written from goals onboarding.", ipsID, version)
	auditEntry := &contracts.AuditLogEntry{
		LogID:     uuid.NewString(),
		EventType: eventType,
		Timestamp: now,
		Actor: contracts.ActorRef{
			Type:   contracts.ActorTypeHuman,
			UserID: &userID,
		},
		RelatedIPSVersion: &contracts.IPSVersionRef{
			IPSID:   ipsID,
			Version: version,
		},
		Detail: &detail,
	}

	return &OnboardingArtifacts{
		IPS:         newIPS,
		Liabilities: liabSnapshot,
		AuditEntry:  auditEntry,
	}, nil
}
