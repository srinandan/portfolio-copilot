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
	"time"
)

// LiabilityType defines the allowed categories of liabilities.
type LiabilityType string

const (
	LiabilityTypeCreditCard  LiabilityType = "credit_card"
	LiabilityTypeMortgage    LiabilityType = "mortgage"
	LiabilityTypeAutoLoan    LiabilityType = "auto_loan"
	LiabilityTypeStudentLoan LiabilityType = "student_loan"
	LiabilityTypeHELOC       LiabilityType = "heloc"
	LiabilityTypeOther       LiabilityType = "other"
)

// Liability represents a single debt entry in LiabilitiesSnapshot.
type Liability struct {
	LiabilityID         string        `json:"liability_id" firestore:"liability_id"`
	Type                LiabilityType `json:"type" firestore:"type"`
	Description         *string       `json:"description,omitempty" firestore:"description,omitempty"`
	BalanceUSD          float64       `json:"balance_usd" firestore:"balance_usd"`
	InterestRatePercent *float64      `json:"interest_rate_percent,omitempty" firestore:"interest_rate_percent,omitempty"`
	MinimumPaymentUSD   float64       `json:"minimum_payment_usd" firestore:"minimum_payment_usd"`
}

// LiabilitiesSnapshot represents current debts (credit cards, mortgage, other loans).
// Parallel to HoldingsSnapshot — not versioned/append-only.
type LiabilitiesSnapshot struct {
	UserID              string      `json:"user_id" firestore:"user_id"`
	AsOf                time.Time   `json:"as_of" firestore:"as_of"`
	Liabilities         []Liability `json:"liabilities" firestore:"liabilities"`
	TotalLiabilitiesUSD *float64    `json:"total_liabilities_usd,omitempty" firestore:"total_liabilities_usd,omitempty"`
}

// Validate returns true if the liabilities snapshot meets basic validation rules.
func (l *LiabilitiesSnapshot) Validate() bool {
	if l.UserID == "" || l.AsOf.IsZero() {
		return false
	}
	for _, liab := range l.Liabilities {
		if liab.LiabilityID == "" || liab.BalanceUSD < 0 || liab.MinimumPaymentUSD < 0 {
			return false
		}
		switch liab.Type {
		case LiabilityTypeCreditCard, LiabilityTypeMortgage, LiabilityTypeAutoLoan, LiabilityTypeStudentLoan, LiabilityTypeHELOC, LiabilityTypeOther:
		default:
			return false
		}
		if liab.InterestRatePercent != nil && *liab.InterestRatePercent < 0 {
			return false
		}
	}
	if l.TotalLiabilitiesUSD != nil && *l.TotalLiabilitiesUSD < 0 {
		return false
	}
	return true
}
