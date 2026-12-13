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

func TestSpendingFormulas(t *testing.T) {
	tests := []struct {
		name    string
		current float64
		avg     float64
		want    bool
	}{
		{"above both thresholds", 500, 300, true},
		{"above 1.4x but within +100", 150, 100, false},
		{"above +100 but below 1.4x", 1150, 1000, false},
		{"equal to average", 300, 300, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAnomalous(tc.current, tc.avg); got != tc.want {
				t.Errorf("IsAnomalous(%v,%v)=%v, want %v", tc.current, tc.avg, got, tc.want)
			}
		})
	}

	if got := CalculateSavingsRate(10000, 6000); math.Abs(got-0.4) > 1e-9 {
		t.Errorf("CalculateSavingsRate=%v, want 0.4", got)
	}
	if got := CalculateSavingsRate(0, 500); got != 0 {
		t.Errorf("zero income savings rate=%v, want 0", got)
	}
	if got := CalculateReserveMonths(15000, 3000); math.Abs(got-5.0) > 1e-9 {
		t.Errorf("CalculateReserveMonths=%v, want 5", got)
	}
	if got := CalculateReserveMonths(1000, 0); !math.IsInf(got, 1) {
		t.Errorf("zero expenses with cash should be +Inf, got %v", got)
	}
	if got := CalculateReserveMonths(0, 0); got != 0 {
		t.Errorf("zero cash and zero expenses should be 0, got %v", got)
	}
}

func TestOnboardingPrimitives(t *testing.T) {
	if got := CalculateRiskTolerance(20, "sell"); got != contracts.RiskToleranceConservative {
		t.Errorf("sell reaction=%v, want conservative", got)
	}
	if got := CalculateRiskTolerance(15, "hold"); got != contracts.RiskToleranceAggressive {
		t.Errorf("15y hold=%v, want aggressive", got)
	}
	if got := CalculateRiskTolerance(7, "buy_more"); got != contracts.RiskToleranceModerate {
		t.Errorf("7y buy_more=%v, want moderate", got)
	}

	for _, r := range []contracts.RiskTolerance{
		contracts.RiskToleranceConservative,
		contracts.RiskToleranceModerate,
		contracts.RiskToleranceAggressive,
	} {
		bands, err := DefaultAllocationBands(r)
		if err != nil || len(bands) != 3 {
			t.Fatalf("DefaultAllocationBands(%s) err=%v len=%d", r, err, len(bands))
		}
	}
	if _, err := DefaultAllocationBands("invalid"); err == nil {
		t.Fatal("expected error for unknown risk tolerance")
	}

	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	bands, _ := DefaultAllocationBands(contracts.RiskToleranceModerate)
	res := &contracts.GoalsOnboardingResult{
		UserID:           "demo_user",
		PrimaryGoal:      &contracts.Goal{Name: "Retirement", TargetAmountUSD: 1500000, TargetDate: "2045-01-01"},
		RiskTolerance:    contracts.RiskToleranceModerate,
		TimeHorizonYears: 19,
		TargetAllocation: bands,
		InterviewSummary: "Wizard summary",
	}

	art, err := BuildOnboardingArtifacts(res, nil, fptr(1000), fptr(5), now)
	if err != nil {
		t.Fatalf("BuildOnboardingArtifacts initial failed: %v", err)
	}
	if art.IPS.Version != 1 || art.AuditEntry.EventType != contracts.AuditEventIPSCreated {
		t.Errorf("expected v1 ips_created, got v%d %s", art.IPS.Version, art.AuditEntry.EventType)
	}

	art2, err := BuildOnboardingArtifacts(res, art.IPS, fptr(2000), fptr(10), now)
	if err != nil {
		t.Fatalf("BuildOnboardingArtifacts supersede failed: %v", err)
	}
	if art2.IPS.IPSID != art.IPS.IPSID || art2.IPS.Version != 2 || art2.AuditEntry.EventType != contracts.AuditEventIPSSuperseded {
		t.Errorf("expected same IPSID v2 ips_superseded, got %+v", art2.IPS)
	}
}
