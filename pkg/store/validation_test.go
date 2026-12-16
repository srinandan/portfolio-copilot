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

package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
)

// We can test validation completely offline without a Firestore emulator.
// c.fs will be nil, but validate() doesn't use it.

func getTestClient(t *testing.T) *Client {
	t.Helper()
	c := &Client{}
	if err := c.loadSchemas(); err != nil {
		t.Fatalf("failed to load schemas: %v", err)
	}
	return c
}

func ptrFloat64(f float64) *float64 { return &f }

func TestIPSValidation(t *testing.T) {
	c := getTestClient(t)

	tests := []struct {
		name    string
		ips     *contracts.InvestmentPolicyStatement
		wantErr bool
	}{
		{
			name: "valid IPS (golden path)",
			ips: &contracts.InvestmentPolicyStatement{
				IPSID:            "user123_ips",
				UserID:           "user123",
				Version:          1,
				Status:           contracts.IPSStatusActive,
				EffectiveDate:    "2023-10-01",
				RiskTolerance:    contracts.RiskToleranceModerate,
				TimeHorizonYears: 10,
				TargetAllocation: []contracts.AllocationBand{
					{AssetClass: "equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
					{AssetClass: "bonds", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
					{AssetClass: "cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
				},
				Constraints: contracts.Constraints{
					ConcentrationLimitPercent: 15,
				},
				CreatedAt: time.Date(2023, 10, 1, 10, 0, 0, 0, time.UTC),
			},
			wantErr: false,
		},
		{
			name: "invalid risk tolerance (not in enum)",
			ips: &contracts.InvestmentPolicyStatement{
				IPSID:            "user123_ips",
				UserID:           "user123",
				Version:          1,
				Status:           contracts.IPSStatusActive,
				EffectiveDate:    "2023-10-01",
				RiskTolerance:    "SUPER_AGGRESSIVE", // Invalid
				TimeHorizonYears: 10,
				TargetAllocation: []contracts.AllocationBand{
					{AssetClass: "equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
				},
				Constraints: contracts.Constraints{
					ConcentrationLimitPercent: 15,
				},
				CreatedAt: time.Date(2023, 10, 1, 10, 0, 0, 0, time.UTC),
			},
			wantErr: true,
		},
		{
			name: "missing required fields",
			ips: &contracts.InvestmentPolicyStatement{
				IPSID:   "user123_ips",
				Version: 1,
				// Missing UserID, Status, RiskTolerance, etc.
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(c.ipsSchema, tt.ips)
			if (err != nil) != tt.wantErr {
				t.Errorf("validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestHoldingsValidation(t *testing.T) {
	c := getTestClient(t)

	tests := []struct {
		name    string
		h       *contracts.HoldingsSnapshot
		wantErr bool
	}{
		{
			name: "valid holdings",
			h: &contracts.HoldingsSnapshot{
				UserID: "user123",
				AsOf:   time.Date(2023, 10, 1, 10, 0, 0, 0, time.UTC),
				Positions: []contracts.Position{
					{Ticker: "AAPL", Quantity: 10, AssetClass: "equity", MarketValueUSD: 1500},
				},
			},
			wantErr: false,
		},
		{
			name: "negative quantity",
			h: &contracts.HoldingsSnapshot{
				UserID: "user123",
				AsOf:   time.Date(2023, 10, 1, 10, 0, 0, 0, time.UTC),
				Positions: []contracts.Position{
					{Ticker: "AAPL", Quantity: -10, AssetClass: "equity", MarketValueUSD: 1500},
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(c.holdingsSchema, tt.h)
			if (err != nil) != tt.wantErr {
				t.Errorf("validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestW2DocumentValidation(t *testing.T) {
	c := getTestClient(t)

	tests := []struct {
		name    string
		w2      *contracts.W2Document
		wantErr bool
	}{
		{
			name: "valid W2 golden path",
			w2: &contracts.W2Document{
				ID:         "w2-2024-test",
				UserID:     "user123",
				TaxYear:    2024,
				Status:     contracts.W2StatusSuccess,
				UploadedAt: "2026-08-01T12:00:00Z",
				Employer: &contracts.W2Employer{
					Name: "Acme Corp",
					EIN:  "12-3456789",
				},
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: 150000.0,
					Box2FederalIncomeTaxUSD:   ptrFloat64(25000.0),
				},
				Box12Items: []contracts.W2Box12Item{
					{Code: "D", Description: "401(k)", AmountUSD: 22500.0},
				},
				StateTaxes: []contracts.W2StateTax{
					{State: "CA", StateWagesUSD: 150000.0, StateIncomeTaxUSD: 12000.0},
				},
			},
			wantErr: false,
		},
		{
			name: "negative box1 wages",
			w2: &contracts.W2Document{
				ID:         "w2-2024-test",
				UserID:     "user123",
				TaxYear:    2024,
				Status:     contracts.W2StatusSuccess,
				UploadedAt: "2026-08-01T12:00:00Z",
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: -500.0,
				},
			},
			wantErr: true,
		},
		{
			name: "missing required UserID",
			w2: &contracts.W2Document{
				ID:         "w2-2024-test",
				TaxYear:    2024,
				Status:     contracts.W2StatusSuccess,
				UploadedAt: "2026-08-01T12:00:00Z",
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: 100000.0,
				},
			},
			wantErr: true,
		},
		{
			name: "invalid tax year out of range",
			w2: &contracts.W2Document{
				ID:         "w2-2024-test",
				UserID:     "user123",
				TaxYear:    1850,
				Status:     contracts.W2StatusSuccess,
				UploadedAt: "2026-08-01T12:00:00Z",
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: 100000.0,
				},
			},
			wantErr: true,
		},
		{
			name: "invalid status enum",
			w2: &contracts.W2Document{
				ID:         "w2-2024-test",
				UserID:     "user123",
				TaxYear:    2024,
				Status:     "INVALID_STATUS",
				UploadedAt: "2026-08-01T12:00:00Z",
				WagesAndCompensation: contracts.W2Wages{
					Box1WagesTipsOtherCompUSD: 100000.0,
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(c.w2Schema, tt.w2)
			if (err != nil) != tt.wantErr {
				t.Errorf("validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateUserID(t *testing.T) {
	validIDs := []string{
		"demo_user",
		"user-123",
		"USER_456",
		"a",
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_",
		"  trimmed_user  ",
	}
	for _, id := range validIDs {
		if err := ValidateUserID(id); err != nil {
			t.Errorf("expected valid user_id %q, got error: %v", id, err)
		}
	}

	invalidIDs := []string{
		"",
		"   ",
		"../traversal",
		"user/subdoc",
		"user\\backslash",
		"user space",
		"user@domain",
		"user;DROP",
		"user#1",
		"user$2",
		"toolong_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	for _, id := range invalidIDs {
		if err := ValidateUserID(id); err == nil {
			t.Errorf("expected invalid user_id %q to return error, got nil", id)
		}
	}
}

func TestValidateDocID(t *testing.T) {
	validIDs := []string{
		"ips_user1",
		"550e8400-e29b-41d4-a716-446655440000",
		"act_1",
		strings.Repeat("a", 128),
	}
	for _, id := range validIDs {
		if err := ValidateDocID(id); err != nil {
			t.Errorf("expected valid doc id %q, got error: %v", id, err)
		}
	}

	invalidIDs := []string{
		"",
		" ",
		"ips_user1/sub/doc",
		"../escape",
		"act.1",
		"act 1",
		strings.Repeat("a", 129),
	}
	for _, id := range invalidIDs {
		if err := ValidateDocID(id); err == nil {
			t.Errorf("expected invalid doc id %q to return error, got nil", id)
		}
	}
}

func TestUpdateIPS_InputValidation(t *testing.T) {
	c := getTestClient(t)
	ctx := context.Background()

	validIPS := func(userID, ipsID string) *contracts.InvestmentPolicyStatement {
		return &contracts.InvestmentPolicyStatement{
			IPSID:            ipsID,
			UserID:           userID,
			Version:          1,
			Status:           contracts.IPSStatusActive,
			EffectiveDate:    "2026-01-01",
			RiskTolerance:    contracts.RiskToleranceModerate,
			TimeHorizonYears: 10,
			TargetAllocation: []contracts.AllocationBand{
				{AssetClass: "equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
				{AssetClass: "bonds", TargetPercent: 40, MinPercent: 30, MaxPercent: 50},
			},
			Constraints: contracts.Constraints{ConcentrationLimitPercent: 15},
			CreatedAt:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		}
	}

	tests := []struct {
		name string
		ips  *contracts.InvestmentPolicyStatement
	}{
		{"nil IPS", nil},
		{"invalid user_id with slash", validIPS("user/sub", "ips_user")},
		{"empty ips_id", validIPS("user1", "")},
		{"path injection ips_id", validIPS("user1", "ips_user1/sub/doc")},
		{"overlong ips_id", validIPS("user1", strings.Repeat("a", 129))},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := c.UpdateIPS(ctx, tc.ips); err == nil {
				t.Fatalf("expected UpdateIPS to reject %s, got nil", tc.name)
			}
		})
	}
}

func TestRejectProposedAction_InputValidation(t *testing.T) {
	c := getTestClient(t)
	ctx := context.Background()

	tests := []struct {
		name     string
		actionID string
		userID   string
	}{
		{"invalid user_id", "act_1", "bad/user"},
		{"empty action_id", "", "demo_user"},
		{"path injection action_id", "act_1/sub/doc", "demo_user"},
		{"dot traversal action_id", "../act_1", "demo_user"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := c.RejectProposedAction(ctx, tc.actionID, tc.userID); err == nil {
				t.Fatalf("expected RejectProposedAction to reject %s, got nil", tc.name)
			}
		})
	}
}

func TestStoreMethods_ValidateDocID(t *testing.T) {
	c := getTestClient(t)
	ctx := context.Background()
	badIDs := []string{"", " ", "a/b", "../escape", ".", "..", "id.with.dot", strings.Repeat("a", 129)}

	for _, bad := range badIDs {
		t.Run("id="+bad, func(t *testing.T) {
			if _, err := c.GetProposedAction(ctx, bad); err == nil {
				t.Errorf("GetProposedAction(%q) = nil, want error", bad)
			}
			if err := c.UpdateProposedActionStatus(ctx, bad, contracts.ActionStatusApproved); err == nil {
				t.Errorf("UpdateProposedActionStatus(%q) = nil, want error", bad)
			}
			if err := c.ClaimProposedActionForExecution(ctx, bad, "demo_user", &contracts.ProposedAction{}); err == nil {
				t.Errorf("ClaimProposedActionForExecution(%q) = nil, want error", bad)
			}
			if err := c.CreateProposedAction(ctx, &contracts.ProposedAction{ActionID: bad}); err == nil {
				t.Errorf("CreateProposedAction(%q) = nil, want error", bad)
			}
			if err := c.SetProposedAction(ctx, &contracts.ProposedAction{ActionID: bad}); err == nil {
				t.Errorf("SetProposedAction(%q) = nil, want error", bad)
			}
			if _, err := c.GetW2Document(ctx, "demo_user", bad); err == nil {
				t.Errorf("GetW2Document(%q) = nil, want error", bad)
			}
			if err := c.DeleteW2Document(ctx, "demo_user", bad); err == nil {
				t.Errorf("DeleteW2Document(%q) = nil, want error", bad)
			}
			if err := c.SetDocument(ctx, &contracts.DocumentItem{ID: bad, UserID: "demo_user"}); err == nil {
				t.Errorf("SetDocument(%q) = nil, want error", bad)
			}
			if err := c.SetW2Document(ctx, &contracts.W2Document{ID: bad, UserID: "demo_user"}); err == nil {
				t.Errorf("SetW2Document(%q) = nil, want error", bad)
			}
			if err := c.AppendAuditLog(ctx, &contracts.AuditLogEntry{LogID: bad}); err == nil {
				t.Errorf("AppendAuditLog(%q) = nil, want error", bad)
			}
		})
	}
}

func TestNextIPSVersion(t *testing.T) {
	if got := nextIPSVersion(nil); got != 1 {
		t.Errorf("nextIPSVersion(nil) = %d, want 1", got)
	}
	if got := nextIPSVersion([]int{1}); got != 2 {
		t.Errorf("nextIPSVersion([1]) = %d, want 2", got)
	}
	if got := nextIPSVersion([]int{2, 5, 3}); got != 6 {
		t.Errorf("nextIPSVersion([2,5,3]) = %d, want 6", got)
	}
}

func TestUserProfileValidation(t *testing.T) {
	c := getTestClient(t)

	tooManyMembers := make([]contracts.FamilyMember, 51)
	for i := range tooManyMembers {
		tooManyMembers[i] = contracts.FamilyMember{Name: "Member", Relationship: "child", Age: 5}
	}

	tests := []struct {
		name    string
		profile *contracts.UserProfile
		wantErr bool
	}{
		{
			name: "valid profile within bounds",
			profile: &contracts.UserProfile{
				UserID:              "user_123",
				FullName:            "Alex Mercer",
				Email:               "alex@example.com",
				DateOfBirth:         "1985-04-12",
				Age:                 41,
				Occupation:          "Engineer",
				RiskToleranceNotes:  strings.Repeat("r", 2000),
				FinancialGoalsNotes: strings.Repeat("g", 2000),
				FamilyMembers:       []contracts.FamilyMember{{Name: "Sam", Relationship: "spouse", Age: 40}},
				UpdatedAt:           "2026-08-01T00:00:00Z",
			},
			wantErr: false,
		},
		{
			name:    "user_id exceeds maxLength",
			profile: &contracts.UserProfile{UserID: strings.Repeat("u", 65)},
			wantErr: true,
		},
		{
			name:    "full_name exceeds maxLength",
			profile: &contracts.UserProfile{UserID: "user_123", FullName: strings.Repeat("a", 201)},
			wantErr: true,
		},
		{
			name:    "email exceeds maxLength",
			profile: &contracts.UserProfile{UserID: "user_123", Email: strings.Repeat("a", 310) + "@example.com"},
			wantErr: true,
		},
		{
			name:    "occupation exceeds maxLength",
			profile: &contracts.UserProfile{UserID: "user_123", Occupation: strings.Repeat("o", 201)},
			wantErr: true,
		},
		{
			name:    "risk_tolerance_notes exceeds maxLength",
			profile: &contracts.UserProfile{UserID: "user_123", RiskToleranceNotes: strings.Repeat("r", 2001)},
			wantErr: true,
		},
		{
			name:    "financial_goals_notes exceeds maxLength",
			profile: &contracts.UserProfile{UserID: "user_123", FinancialGoalsNotes: strings.Repeat("g", 2001)},
			wantErr: true,
		},
		{
			name:    "family_members exceeds maxItems",
			profile: &contracts.UserProfile{UserID: "user_123", FamilyMembers: tooManyMembers},
			wantErr: true,
		},
		{
			name: "family_member name exceeds maxLength",
			profile: &contracts.UserProfile{
				UserID:        "user_123",
				FamilyMembers: []contracts.FamilyMember{{Name: strings.Repeat("n", 201), Relationship: "child"}},
			},
			wantErr: true,
		},
		{
			name: "family_member relationship exceeds maxLength",
			profile: &contracts.UserProfile{
				UserID:        "user_123",
				FamilyMembers: []contracts.FamilyMember{{Name: "Sam", Relationship: strings.Repeat("x", 65)}},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(c.userProfileSchema, tt.profile)
			if (err != nil) != tt.wantErr {
				t.Errorf("validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestCanonicalFixturesValidate(t *testing.T) {
	c := getTestClient(t)

	// 1. Validate Holdings fixture
	holdingsPath := filepath.Join("..", "..", "testdata", "holdings.json")
	holdingsBytes, err := os.ReadFile(holdingsPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", holdingsPath, err)
	}

	var holdings contracts.HoldingsSnapshot
	if err := json.Unmarshal(holdingsBytes, &holdings); err != nil {
		t.Fatalf("failed to unmarshal holdings JSON: %v", err)
	}

	if err := validate(c.holdingsSchema, &holdings); err != nil {
		t.Errorf("testdata/holdings.json failed schema validation: %v", err)
	}

	// 2. Validate Liabilities fixture
	liabilitiesPath := filepath.Join("..", "..", "testdata", "liabilities.json")
	liabilitiesBytes, err := os.ReadFile(liabilitiesPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", liabilitiesPath, err)
	}

	var liabilities contracts.LiabilitiesSnapshot
	if err := json.Unmarshal(liabilitiesBytes, &liabilities); err != nil {
		t.Fatalf("failed to unmarshal liabilities JSON: %v", err)
	}

	if err := validate(c.liabilitiesSchema, &liabilities); err != nil {
		t.Errorf("testdata/liabilities.json failed schema validation: %v", err)
	}

	// 3. Validate IPS fixture
	ipsPath := filepath.Join("..", "..", "testdata", "ips.json")
	ipsBytes, err := os.ReadFile(ipsPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", ipsPath, err)
	}

	var ips contracts.InvestmentPolicyStatement
	if err := json.Unmarshal(ipsBytes, &ips); err != nil {
		t.Fatalf("failed to unmarshal ips JSON: %v", err)
	}

	if err := validate(c.ipsSchema, &ips); err != nil {
		t.Errorf("testdata/ips.json failed schema validation: %v", err)
	}

	// 4. Validate UserProfile fixture
	profilePath := filepath.Join("..", "..", "testdata", "user_profile.json")
	profileBytes, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", profilePath, err)
	}

	var profile contracts.UserProfile
	if err := json.Unmarshal(profileBytes, &profile); err != nil {
		t.Fatalf("failed to unmarshal user_profile JSON: %v", err)
	}

	if err := validate(c.userProfileSchema, &profile); err != nil {
		t.Errorf("testdata/user_profile.json failed schema validation: %v", err)
	}
}
