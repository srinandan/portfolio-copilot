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
	"sort"
	"strings"

	"portfolio-copilot/pkg/contracts"
)

// SpendingTransaction is the minimal transaction projection needed to compute a
// deterministic SpendingSummary without coupling pkg/finance to storage packages.
type SpendingTransaction struct {
	TransactionDate    string  `json:"transaction_date"`
	Amount             float64 `json:"amount"`
	NormalizedCategory string  `json:"normalized_category"`
}

// SpendingSummary holds deterministic income, outflow, category, and liquidity
// metrics aggregated from a slice of spending transactions.
type SpendingSummary struct {
	TotalIncomeUSD            float64                      `json:"total_income_usd"`
	TotalOutflowUSD           float64                      `json:"total_outflow_usd"`
	AverageMonthlyExpensesUSD float64                      `json:"average_monthly_expenses_usd"`
	SavingsRate               float64                      `json:"savings_rate"`
	ReserveMonths             *float64                     `json:"reserve_months"`
	MonthCount                int                          `json:"month_count"`
	TransactionCount          int                          `json:"transaction_count"`
	CategoryBreakdown         []contracts.CategorySpending `json:"category_breakdown"`
	Anomalies                 []contracts.SpendingAnomaly  `json:"anomalies"`
}

// SummarizeSpending aggregates rows into a deterministic SpendingSummary.
// Positive amounts (and rows categorized as "income" with positive amounts) count
// toward income; negative amounts count toward outflow and category totals
// (blank or "<nil>" categories fall into "other"). CategoryBreakdown and Anomalies
// are always non-nil slices so JSON encoding emits [] instead of null.
// ReserveMonths is nil when cashUSD is nil or when average monthly expenses are
// non-positive while cashUSD > 0.
func SummarizeSpending(rows []SpendingTransaction, cashUSD *float64) SpendingSummary {
	var totalIncome, totalOutflow float64
	catTotals := make(map[string]float64)
	months := make(map[string]struct{})

	for _, row := range rows {
		cat := strings.ToLower(strings.TrimSpace(row.NormalizedCategory))
		if dateStr := strings.TrimSpace(row.TransactionDate); len(dateStr) >= 7 {
			months[dateStr[:7]] = struct{}{}
		}
		if row.Amount > 0 || cat == "income" {
			if row.Amount > 0 {
				totalIncome += row.Amount
			}
		} else if row.Amount < 0 {
			spend := -row.Amount
			totalOutflow += spend
			if cat == "" || cat == "<nil>" {
				cat = "other"
			}
			catTotals[cat] += spend
		}
	}

	monthCount := len(months)
	divisor := float64(monthCount)
	if divisor < 1 {
		divisor = 1
	}
	if len(rows) > 0 && monthCount < 1 {
		monthCount = 1
	}

	avgMonthlyExpenses := totalOutflow / divisor
	breakdown := make([]contracts.CategorySpending, 0, len(catTotals))
	for cat, amt := range catTotals {
		pct := 0.0
		if totalOutflow > 0 {
			pct = (amt / totalOutflow) * 100
		}
		monthlyAvg := amt / divisor
		breakdown = append(breakdown, contracts.CategorySpending{
			Category:          cat,
			AmountUSD:         amt,
			PercentOfTotal:    pct,
			MonthlyAverageUSD: &monthlyAvg,
		})
	}
	sort.Slice(breakdown, func(i, j int) bool {
		if breakdown[i].AmountUSD != breakdown[j].AmountUSD {
			return breakdown[i].AmountUSD > breakdown[j].AmountUSD
		}
		return breakdown[i].Category < breakdown[j].Category
	})

	var reserveMonths *float64
	if cashUSD != nil && !(avgMonthlyExpenses <= 0 && *cashUSD > 0) {
		rm := CalculateReserveMonths(*cashUSD, avgMonthlyExpenses)
		reserveMonths = &rm
	}

	return SpendingSummary{
		TotalIncomeUSD:            totalIncome,
		TotalOutflowUSD:           totalOutflow,
		AverageMonthlyExpensesUSD: avgMonthlyExpenses,
		SavingsRate:               CalculateSavingsRate(totalIncome, totalOutflow),
		ReserveMonths:             reserveMonths,
		MonthCount:                monthCount,
		TransactionCount:          len(rows),
		CategoryBreakdown:         breakdown,
		Anomalies:                 []contracts.SpendingAnomaly{},
	}
}

// IsAnomalous returns true when a category's spend exceeds both 1.4x its trailing
// 3-month average and trailing average + $100.
func IsAnomalous(currentMonthSpend, trailing3MoAvg float64) bool {
	return currentMonthSpend > trailing3MoAvg*1.4 && currentMonthSpend > trailing3MoAvg+100.0
}

// CalculateSavingsRate returns (income - outflow) / income, or 0 when income <= 0.
func CalculateSavingsRate(totalIncome, totalOutflow float64) float64 {
	if totalIncome <= 0 {
		return 0.0
	}
	return (totalIncome - totalOutflow) / totalIncome
}

// CalculateReserveMonths returns cashUSD / averageMonthlyExpenses.
// Returns +Inf when cash > 0 and expenses <= 0, or 0 when both are <= 0.
func CalculateReserveMonths(cashUSD, averageMonthlyExpenses float64) float64 {
	if averageMonthlyExpenses <= 0 {
		if cashUSD > 0 {
			return math.Inf(1)
		}
		return 0.0
	}
	return cashUSD / averageMonthlyExpenses
}
