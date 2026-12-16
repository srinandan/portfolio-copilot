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
	"os"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
)

// setupTestClient ensures the Firestore emulator is running and sets up a client.
// It relies on FIRESTORE_EMULATOR_HOST being set.
func setupTestClient(t *testing.T) (*Client, context.Context) {
	t.Helper()
	if os.Getenv("FIRESTORE_EMULATOR_HOST") == "" {
		t.Skip("Skipping test: FIRESTORE_EMULATOR_HOST not set")
	}

	// Override PROJECT_ID for the emulator client
	t.Setenv("PROJECT_ID", "demo-test-project")

	ctx := context.Background()
	c, err := NewClient(ctx)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	t.Cleanup(func() {
		c.Close()
	})
	return c, ctx
}

func ptrString(s string) *string { return &s }

func TestUpdateIPSTransaction(t *testing.T) {
	c, ctx := setupTestClient(t)

	// Clean up collection before test
	docs, err := c.fs.Collection(collectionIPS).Documents(ctx).GetAll()
	if err == nil {
		for _, doc := range docs {
			doc.Ref.Delete(ctx)
		}

		// give firestore emulator a little time to sync deletes
		time.Sleep(500 * time.Millisecond)
	}

	baseIPS := func(userID string, version int) *contracts.InvestmentPolicyStatement {
		return &contracts.InvestmentPolicyStatement{
			IPSID:            userID + "_ips",
			UserID:           userID,
			Version:          version,
			Status:           contracts.IPSStatusActive,
			EffectiveDate:    time.Now().Format("2006-01-02"),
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
			CreatedAt: time.Now().UTC().Truncate(time.Second),
		}
	}

	t.Run("initial creation", func(t *testing.T) {
		ips := baseIPS("user_ips_init", 1)
		err := c.UpdateIPS(ctx, ips)
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}

		// Verify exactly one active document
		docs, err := c.fs.Collection(collectionIPS).Where("ips_id", "==", "user_ips_init_ips").Where("status", "==", contracts.IPSStatusActive).Documents(ctx).GetAll()
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		if len(docs) != 1 {
			t.Fatalf("expected 1 active doc, got %d", len(docs))
		}
	})

	t.Run("persisted field names match schema (raw document check)", func(t *testing.T) {
		if err := c.UpdateIPS(ctx, baseIPS("user_ips_fields", 1)); err != nil {
			t.Fatalf("seed UpdateIPS failed: %v", err)
		}
		docs, err := c.fs.Collection(collectionIPS).
			Where("ips_id", "==", "user_ips_fields_ips").
			Where("status", "==", contracts.IPSStatusActive).
			Documents(ctx).GetAll()
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		if len(docs) != 1 {
			t.Fatalf("expected 1 active doc, got %d", len(docs))
		}

		// Bypass the Go struct entirely — read the raw persisted map.
		raw := docs[0].Data()

		// Documented schema field names (schemas/ips.schema.json) must
		// actually be present in what's stored.
		expectedFields := []string{
			"ips_id", "user_id", "version", "status", "effective_date",
			"risk_tolerance", "time_horizon_years", "target_allocation",
			"constraints", "created_at",
		}
		for _, field := range expectedFields {
			if _, ok := raw[field]; !ok {
				t.Errorf("expected persisted document to contain field %q, but it was missing. raw keys: %v", field, raw)
			}
		}

		// Go's default PascalCase field names must NOT be present — this
		// is the specific regression the firestore struct tags fix guards
		// against. If this ever fails, someone removed a `firestore:` tag.
		unexpectedFields := []string{"IPSID", "UserID", "Status", "RiskTolerance", "TargetAllocation"}
		for _, field := range unexpectedFields {
			if _, ok := raw[field]; ok {
				t.Errorf("persisted document contains Go field name %q instead of the documented schema name — firestore struct tags regression", field)
			}
		}
	})

	t.Run("revision (supersede old, create new)", func(t *testing.T) {
		if err := c.UpdateIPS(ctx, baseIPS("user_ips_rev", 1)); err != nil {
			t.Fatalf("seed UpdateIPS v1 failed: %v", err)
		}
		newIPS := baseIPS("user_ips_rev", 2)
		err := c.UpdateIPS(ctx, newIPS)
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}

		// Verify new document is active
		docs, err := c.fs.Collection(collectionIPS).Where("ips_id", "==", "user_ips_rev_ips").Where("status", "==", contracts.IPSStatusActive).Documents(ctx).GetAll()
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		if len(docs) != 1 {
			t.Fatalf("expected exactly 1 active doc, got %d", len(docs))
		}

		var activeIPS contracts.InvestmentPolicyStatement
		if err := docs[0].DataTo(&activeIPS); err != nil {
			t.Fatalf("failed to decode: %v", err)
		}
		if activeIPS.Version != 2 {
			t.Fatalf("expected version 2 to be active, got %d", activeIPS.Version)
		}

		// Verify old document is superseded
		oldDoc, err := c.fs.Collection(collectionIPS).Doc("user_ips_rev_ips_v1").Get(ctx)
		if err != nil {
			t.Fatalf("failed to get old doc: %v", err)
		}
		var oldIPS contracts.InvestmentPolicyStatement
		if err := oldDoc.DataTo(&oldIPS); err != nil {
			t.Fatalf("failed to decode old doc: %v", err)
		}
		if oldIPS.Status != contracts.IPSStatusSuperseded {
			t.Fatalf("expected status superseded, got %s", oldIPS.Status)
		}
		if oldIPS.SupersededBy == nil || *oldIPS.SupersededBy != "user_ips_rev_ips_v2" {
			if oldIPS.SupersededBy == nil {
				t.Fatalf("expected superseded by user_ips_rev_ips_v2, got nil")
			} else {
				t.Fatalf("expected superseded by user_ips_rev_ips_v2, got %v", *oldIPS.SupersededBy)
			}
		}
	})

	t.Run("fails on non-active status", func(t *testing.T) {
		ips := baseIPS("user_ips_draft", 1)
		ips.Status = contracts.IPSStatusDraft // Should fail, must be "active"
		err := c.UpdateIPS(ctx, ips)
		if err == nil {
			t.Fatalf("expected error due to non-active status")
		}
	})

	t.Run("fails schema validation", func(t *testing.T) {
		ips := baseIPS("user_ips_schema", 1)
		ips.RiskTolerance = "crazy" // Invalid
		err := c.UpdateIPS(ctx, ips)
		if err == nil {
			t.Fatalf("expected error due to schema validation")
		}
	})

	t.Run("computes next version transactionally when caller passes stale version", func(t *testing.T) {
		if err := c.UpdateIPS(ctx, baseIPS("user_ips_stale", 1)); err != nil {
			t.Fatalf("seed UpdateIPS v1 failed: %v", err)
		}
		if err := c.UpdateIPS(ctx, baseIPS("user_ips_stale", 2)); err != nil {
			t.Fatalf("seed UpdateIPS v2 failed: %v", err)
		}
		stale := baseIPS("user_ips_stale", 1) // active is currently v2; UpdateIPS must assign v3 instead of overwriting v1
		if err := c.UpdateIPS(ctx, stale); err != nil {
			t.Fatalf("expected UpdateIPS to assign next version, got %v", err)
		}
		if stale.Version != 3 {
			t.Fatalf("expected assigned version 3, got %d", stale.Version)
		}
	})
}

func TestAppendAuditLog_RejectsDuplicateLogID(t *testing.T) {
	c, ctx := setupTestClient(t)
	uid := "demo_user"
	entry := &contracts.AuditLogEntry{
		LogID:     "audit-immutable-test-1",
		EventType: contracts.AuditEventActionProposed,
		Timestamp: time.Now().UTC().Truncate(time.Second),
		Actor:     contracts.ActorRef{Type: contracts.ActorTypeHuman, UserID: &uid},
	}
	_, _ = c.fs.Collection(collectionAuditLog).Doc(entry.LogID).Delete(ctx)
	if err := c.AppendAuditLog(ctx, entry); err != nil {
		t.Fatalf("first AppendAuditLog failed: %v", err)
	}
	if err := c.AppendAuditLog(ctx, entry); err == nil {
		t.Fatal("expected duplicate AppendAuditLog to fail rather than overwrite")
	}
}

func TestSetDocumentAndGetDocuments(t *testing.T) {
	c, ctx := setupTestClient(t)

	doc := &contracts.DocumentItem{
		ID:          "doc-test-123",
		UserID:      "demo_user",
		Filename:    "statement.csv",
		AccountType: "checking",
		TargetTable: "checking_transactions",
		SizeBytes:   1024,
		UploadedAt:  time.Now().UTC().Format(time.RFC3339),
		Status:      "SUCCESS",
	}

	err := c.SetDocument(ctx, doc)
	if err != nil {
		t.Fatalf("SetDocument failed: %v", err)
	}

	docs, err := c.GetDocuments(ctx, "demo_user")
	if err != nil {
		t.Fatalf("GetDocuments failed: %v", err)
	}
	found := false
	for _, d := range docs {
		if d.ID == doc.ID {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected to find doc-test-123 in GetDocuments results")
	}
}

func TestSetAndGetLiabilities(t *testing.T) {
	c, ctx := setupTestClient(t)

	snapshot := &contracts.LiabilitiesSnapshot{
		UserID: "user_liab_test",
		AsOf:   time.Now(),
		Liabilities: []contracts.Liability{
			{
				LiabilityID:         "liab-1",
				Type:                contracts.LiabilityTypeMortgage,
				BalanceUSD:          100000,
				MinimumPaymentUSD:   1000,
				Description:         ptrString("Home Mortgage"),
				InterestRatePercent: func(f float64) *float64 { return &f }(4.5),
			},
		},
	}

	err := c.SetLiabilities(ctx, snapshot.UserID, snapshot)
	if err != nil {
		t.Fatalf("SetLiabilities failed: %v", err)
	}

	retrieved, err := c.GetLiabilities(ctx, snapshot.UserID)
	if err != nil {
		t.Fatalf("GetLiabilities failed: %v", err)
	}
	if len(retrieved.Liabilities) != 1 || retrieved.Liabilities[0].LiabilityID != "liab-1" {
		t.Errorf("unexpected liabilities snapshot: %+v", retrieved)
	}
}
