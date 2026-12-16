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

package contracts_test

import (
	"testing"

	"portfolio-copilot/pkg/contracts"
)

func TestFundamentalsSnapshot_LatestAnnual(t *testing.T) {
	s := contracts.FundamentalsSnapshot{
		Ticker: "AAPL",
		Periods: []contracts.FinancialPeriod{
			{FiscalYear: 2025, PeriodType: contracts.FiscalPeriodQuarterly},
			{FiscalYear: 2024, PeriodType: contracts.FiscalPeriodAnnual},
			{FiscalYear: 2023, PeriodType: contracts.FiscalPeriodAnnual},
		},
	}
	latest := s.LatestAnnual()
	if latest == nil || latest.FiscalYear != 2024 {
		t.Fatalf("expected 2024 annual period, got %+v", latest)
	}

	empty := contracts.FundamentalsSnapshot{Ticker: "AAPL"}
	if empty.LatestAnnual() != nil {
		t.Fatal("expected nil for empty periods")
	}
}

func TestGoalsOnboardingResult_Validate(t *testing.T) {
	validBands := []contracts.AllocationBand{
		{AssetClass: "equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
		{AssetClass: "bonds", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
		{AssetClass: "cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
	}

	tests := []struct {
		name    string
		res     contracts.GoalsOnboardingResult
		wantErr bool
	}{
		{
			name: "valid moderate onboarding",
			res: contracts.GoalsOnboardingResult{
				UserID:           "demo_user",
				RiskTolerance:    contracts.RiskToleranceModerate,
				TimeHorizonYears: 10,
				TargetAllocation: validBands,
			},
			wantErr: false,
		},
		{
			name: "invalid user_id",
			res: contracts.GoalsOnboardingResult{
				UserID:           "bad/user",
				RiskTolerance:    contracts.RiskToleranceModerate,
				TimeHorizonYears: 10,
				TargetAllocation: validBands,
			},
			wantErr: true,
		},
		{
			name: "invalid risk_tolerance",
			res: contracts.GoalsOnboardingResult{
				UserID:           "demo_user",
				RiskTolerance:    contracts.RiskTolerance("yolo"),
				TimeHorizonYears: 10,
				TargetAllocation: validBands,
			},
			wantErr: true,
		},
		{
			name: "time horizon out of range",
			res: contracts.GoalsOnboardingResult{
				UserID:           "demo_user",
				RiskTolerance:    contracts.RiskToleranceModerate,
				TimeHorizonYears: 150,
				TargetAllocation: validBands,
			},
			wantErr: true,
		},
		{
			name: "empty target allocation",
			res: contracts.GoalsOnboardingResult{
				UserID:           "demo_user",
				RiskTolerance:    contracts.RiskToleranceModerate,
				TimeHorizonYears: 10,
			},
			wantErr: true,
		},
		{
			name: "allocation band exceeds maximum integrity width",
			res: contracts.GoalsOnboardingResult{
				UserID:           "demo_user",
				RiskTolerance:    contracts.RiskToleranceModerate,
				TimeHorizonYears: 10,
				TargetAllocation: []contracts.AllocationBand{
					{AssetClass: "equity", TargetPercent: 60, MinPercent: 10, MaxPercent: 90},
					{AssetClass: "bonds", TargetPercent: 40, MinPercent: 20, MaxPercent: 60},
				},
			},
			wantErr: true,
		},
		{
			name: "allocation targets do not sum to 100",
			res: contracts.GoalsOnboardingResult{
				UserID:           "demo_user",
				RiskTolerance:    contracts.RiskToleranceModerate,
				TimeHorizonYears: 10,
				TargetAllocation: []contracts.AllocationBand{
					{AssetClass: "equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
				},
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.res.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}
