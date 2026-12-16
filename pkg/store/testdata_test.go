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
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"portfolio-copilot/pkg/contracts"
)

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
