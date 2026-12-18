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
	"encoding/json"
	"math"
	"strings"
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

func TestSummarizeSpending(t *testing.T) {
	t.Run("aggregates income, outflow, categories, month count, and reserve months", func(t *testing.T) {
		rows := []SpendingTransaction{
			{TransactionDate: "2026-01-15", Amount: 5000, NormalizedCategory: "Income"},
			{TransactionDate: "2026-01-20", Amount: -1200, NormalizedCategory: "Housing"},
			{TransactionDate: "2026-01-25", Amount: -300, NormalizedCategory: " dining "},
			{TransactionDate: "2026-02-01", Amount: 5000, NormalizedCategory: "other_deposit"},
			{TransactionDate: "2026-02-05", Amount: -1200, NormalizedCategory: "housing"},
			{TransactionDate: "2026-02-10", Amount: -300, NormalizedCategory: ""},
			{TransactionDate: "2026-02-12", Amount: -100, NormalizedCategory: "<nil>"},
			{TransactionDate: "2026-02-15", Amount: -50, NormalizedCategory: "income"},
			{TransactionDate: "2026-02-16", Amount: 0, NormalizedCategory: "dining"},
		}
		got := SummarizeSpending(rows, fptr(15500))
		if got.TransactionCount != 9 {
			t.Errorf("TransactionCount = %d, want 9", got.TransactionCount)
		}
		if got.MonthCount != 2 {
			t.Errorf("MonthCount = %d, want 2", got.MonthCount)
		}
		if got.TotalIncomeUSD != 10000 {
			t.Errorf("TotalIncomeUSD = %v, want 10000", got.TotalIncomeUSD)
		}
		if got.TotalOutflowUSD != 3100 {
			t.Errorf("TotalOutflowUSD = %v, want 3100", got.TotalOutflowUSD)
		}
		if got.AverageMonthlyExpensesUSD != 1550 {
			t.Errorf("AverageMonthlyExpensesUSD = %v, want 1550", got.AverageMonthlyExpensesUSD)
		}
		if math.Abs(got.SavingsRate-0.69) > 1e-9 {
			t.Errorf("SavingsRate = %v, want 0.69", got.SavingsRate)
		}
		if got.ReserveMonths == nil || math.Abs(*got.ReserveMonths-10.0) > 1e-9 {
			t.Errorf("ReserveMonths = %v, want 10.0", got.ReserveMonths)
		}
		if len(got.CategoryBreakdown) != 3 {
			t.Fatalf("CategoryBreakdown len = %d, want 3 (%+v)", len(got.CategoryBreakdown), got.CategoryBreakdown)
		}
		// Sorted descending by AmountUSD: housing (2400), other (400), dining (300)
		wantOrder := []struct {
			cat string
			amt float64
			avg float64
		}{
			{"housing", 2400, 1200},
			{"other", 400, 200},
			{"dining", 300, 150},
		}
		for i, w := range wantOrder {
			c := got.CategoryBreakdown[i]
			if c.Category != w.cat || c.AmountUSD != w.amt {
				t.Errorf("breakdown[%d] = {%s, %v}, want {%s, %v}", i, c.Category, c.AmountUSD, w.cat, w.amt)
			}
			wantPct := (w.amt / 3100.0) * 100
			if math.Abs(c.PercentOfTotal-wantPct) > 1e-9 {
				t.Errorf("breakdown[%d].PercentOfTotal = %v, want %v", i, c.PercentOfTotal, wantPct)
			}
			if c.MonthlyAverageUSD == nil || math.Abs(*c.MonthlyAverageUSD-w.avg) > 1e-9 {
				t.Errorf("breakdown[%d].MonthlyAverageUSD = %v, want %v", i, c.MonthlyAverageUSD, w.avg)
			}
		}
		if got.Anomalies == nil || len(got.Anomalies) != 0 {
			t.Errorf("Anomalies = %#v, want empty non-nil slice", got.Anomalies)
		}
	})

	t.Run("breaks category sorting ties alphabetically", func(t *testing.T) {
		rows := []SpendingTransaction{
			{TransactionDate: "2026-01-01", Amount: -100, NormalizedCategory: "travel"},
			{TransactionDate: "2026-01-02", Amount: -100, NormalizedCategory: "dining"},
		}
		got := SummarizeSpending(rows, nil)
		if got.CategoryBreakdown[0].Category != "dining" || got.CategoryBreakdown[1].Category != "travel" {
			t.Errorf("unexpected tie order: %+v", got.CategoryBreakdown)
		}
	})

	t.Run("empty input produces non-nil JSON slices and zero counts", func(t *testing.T) {
		got := SummarizeSpending(nil, nil)
		if got.CategoryBreakdown == nil || got.Anomalies == nil {
			t.Fatalf("expected non-nil slices, got %+v", got)
		}
		if got.MonthCount != 0 || got.TransactionCount != 0 || got.ReserveMonths != nil {
			t.Fatalf("unexpected empty summary: %+v", got)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("marshal summary: %v", err)
		}
		if !strings.Contains(string(raw), `"category_breakdown":[]`) || !strings.Contains(string(raw), `"anomalies":[]`) {
			t.Errorf("expected [] in JSON, got %s", raw)
		}
	})

	t.Run("rows without valid YYYY-MM dates default month count to 1", func(t *testing.T) {
		rows := []SpendingTransaction{
			{TransactionDate: "2026", Amount: -250, NormalizedCategory: "groceries"},
		}
		got := SummarizeSpending(rows, fptr(1000))
		if got.MonthCount != 1 || got.AverageMonthlyExpensesUSD != 250 {
			t.Errorf("got MonthCount=%d Avg=%v, want 1 and 250", got.MonthCount, got.AverageMonthlyExpensesUSD)
		}
	})

	t.Run("reserve months edge cases", func(t *testing.T) {
		incomeOnly := []SpendingTransaction{{TransactionDate: "2026-01-01", Amount: 1000, NormalizedCategory: "income"}}
		if got := SummarizeSpending(incomeOnly, nil); got.ReserveMonths != nil {
			t.Errorf("nil cash should yield nil ReserveMonths, got %v", *got.ReserveMonths)
		}
		if got := SummarizeSpending(incomeOnly, fptr(5000)); got.ReserveMonths != nil {
			t.Errorf("zero expenses with positive cash should yield nil ReserveMonths, got %v", *got.ReserveMonths)
		}
		if got := SummarizeSpending(incomeOnly, fptr(0)); got.ReserveMonths == nil || *got.ReserveMonths != 0 {
			t.Errorf("zero expenses with zero cash should yield 0 ReserveMonths, got %v", got.ReserveMonths)
		}
	})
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
