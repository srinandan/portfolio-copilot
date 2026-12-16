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

func TestW2Document_ValidateEdgeCases(t *testing.T) {
	tests := []struct {
		name  string
		doc   contracts.W2Document
		valid bool
	}{
		{
			name: "valid minimal",
			doc: contracts.W2Document{
				ID:         "w2-1",
				UserID:     "user-1",
				TaxYear:    2024,
				UploadedAt: "2026-01-01T00:00:00Z",
				Status:     contracts.W2StatusSuccess,
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: 100000.0,
				},
			},
			valid: true,
		},
		{
			name: "missing ID",
			doc: contracts.W2Document{
				UserID:     "user-1",
				TaxYear:    2024,
				UploadedAt: "2026-01-01T00:00:00Z",
				Status:     contracts.W2StatusSuccess,
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: 100000.0,
				},
			},
			valid: false,
		},
		{
			name: "invalid tax year",
			doc: contracts.W2Document{
				ID:         "w2-1",
				UserID:     "user-1",
				TaxYear:    1800,
				UploadedAt: "2026-01-01T00:00:00Z",
				Status:     contracts.W2StatusSuccess,
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: 100000.0,
				},
			},
			valid: false,
		},
		{
			name: "negative wages",
			doc: contracts.W2Document{
				ID:         "w2-1",
				UserID:     "user-1",
				TaxYear:    2024,
				UploadedAt: "2026-01-01T00:00:00Z",
				Status:     contracts.W2StatusSuccess,
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: -500.0,
				},
			},
			valid: false,
		},
		{
			name: "invalid status",
			doc: contracts.W2Document{
				ID:         "w2-1",
				UserID:     "user-1",
				TaxYear:    2024,
				UploadedAt: "2026-01-01T00:00:00Z",
				Status:     "UNKNOWN",
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: 100000.0,
				},
			},
			valid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.doc.Validate(); got != tt.valid {
				t.Errorf("Validate() = %v, want %v", got, tt.valid)
			}
		})
	}
}
