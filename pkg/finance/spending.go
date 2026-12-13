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

import "math"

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
