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
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"portfolio-copilot/pkg/contracts"
)

const (
	collectionHoldings    = "holdings"
	collectionLiabilities = "liabilities"
	collectionAuditLog    = "audit_log"
	collectionIPS         = "ips"
	collectionW2Documents = "w2_documents"
)

// SetHoldings overwrites the holdings snapshot for a given user.
func (c *Client) SetHoldings(ctx context.Context, userID string, snapshot *contracts.HoldingsSnapshot) error {
	if err := ValidateUserID(userID); err != nil {
		return err
	}
	if snapshot == nil {
		return fmt.Errorf("snapshot is nil")
	}

	if err := validate(c.holdingsSchema, snapshot); err != nil {
		return fmt.Errorf("invalid holdings snapshot: %w", err)
	}

	_, err := c.fs.Collection(collectionHoldings).Doc(userID).Set(ctx, snapshot)
	if err != nil {
		return fmt.Errorf("failed to set holdings in firestore: %w", err)
	}

	return nil
}

// SetLiabilities overwrites the liabilities snapshot for a given user.
func (c *Client) SetLiabilities(ctx context.Context, userID string, snapshot *contracts.LiabilitiesSnapshot) error {
	if err := ValidateUserID(userID); err != nil {
		return err
	}
	if snapshot == nil {
		return fmt.Errorf("snapshot is nil")
	}

	if err := validate(c.liabilitiesSchema, snapshot); err != nil {
		return fmt.Errorf("invalid liabilities snapshot: %w", err)
	}

	_, err := c.fs.Collection(collectionLiabilities).Doc(userID).Set(ctx, snapshot)
	if err != nil {
		return fmt.Errorf("failed to set liabilities in firestore: %w", err)
	}

	return nil
}

// AppendAuditLog adds a new immutable audit log entry.
func (c *Client) AppendAuditLog(ctx context.Context, entry *contracts.AuditLogEntry) error {
	if entry == nil {
		return fmt.Errorf("entry is nil")
	}
	if err := ValidateDocID(entry.LogID); err != nil {
		return fmt.Errorf("invalid log_id: %w", err)
	}

	if err := validate(c.auditLogSchema, entry); err != nil {
		return fmt.Errorf("invalid audit log entry: %w", err)
	}

	// Use LogID as the document ID with Create so existing audit entries cannot be overwritten.
	docRef := c.fs.Collection(collectionAuditLog).Doc(entry.LogID)
	_, err := docRef.Create(ctx, entry)
	if err != nil {
		return fmt.Errorf("failed to append audit log in firestore: %w", err)
	}

	return nil
}

func nextIPSVersion(activeVersions []int) int {
	maxVersion := 0
	for _, v := range activeVersions {
		if v > maxVersion {
			maxVersion = v
		}
	}
	return maxVersion + 1
}

// UpdateIPS implements the IPS versioning invariant.
// It ensures there is at most one active IPS per user.
// When adding a new version, any previously active IPS for that user is marked as superseded.
func (c *Client) UpdateIPS(ctx context.Context, newIPS *contracts.InvestmentPolicyStatement) error {
	if newIPS == nil {
		return fmt.Errorf("newIPS is nil")
	}
	if err := ValidateUserID(newIPS.UserID); err != nil {
		return err
	}
	if err := ValidateDocID(newIPS.IPSID); err != nil {
		return fmt.Errorf("invalid ips_id: %w", err)
	}

	if newIPS.Status != contracts.IPSStatusActive {
		return fmt.Errorf("new IPS must have status 'active'")
	}

	// Validate the incoming write before opening a transaction. Because Version is
	// assigned authoritatively inside the transaction, validate a copy with a
	// placeholder version >= 1 when the caller omits it.
	candidate := *newIPS
	if candidate.Version < 1 {
		candidate.Version = 1
	}
	if err := validate(c.ipsSchema, &candidate); err != nil {
		return fmt.Errorf("invalid IPS document: %w", err)
	}

	var assignedVersion int
	err := c.fs.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// 1. Find any currently active IPS for this user so a user can never
		// accumulate multiple active IPS documents across onboarding and uploads.
		query := c.fs.Collection(collectionIPS).
			Where("user_id", "==", newIPS.UserID).
			Where("status", "==", contracts.IPSStatusActive)

		docs, err := tx.Documents(query).GetAll()
		if err != nil {
			return fmt.Errorf("failed to query active IPS: %w", err)
		}

		type existingActiveIPS struct {
			ref *firestore.DocumentRef
			ips contracts.InvestmentPolicyStatement
		}
		existing := make([]existingActiveIPS, 0, len(docs))
		versions := make([]int, 0, len(docs))
		for _, oldDoc := range docs {
			var oldIPS contracts.InvestmentPolicyStatement
			if err := oldDoc.DataTo(&oldIPS); err != nil {
				return fmt.Errorf("failed to parse existing IPS: %w", err)
			}
			existing = append(existing, existingActiveIPS{ref: oldDoc.Ref, ips: oldIPS})
			versions = append(versions, oldIPS.Version)
		}

		nextVersion := nextIPSVersion(versions)
		newDocID := fmt.Sprintf("%s_v%d", newIPS.IPSID, nextVersion)
		newDocRef := c.fs.Collection(collectionIPS).Doc(newDocID)

		for _, item := range existing {
			oldIPS := item.ips
			oldIPS.Status = contracts.IPSStatusSuperseded
			oldIPS.SupersededBy = &newDocID

			if err := validate(c.ipsSchema, &oldIPS); err != nil {
				return fmt.Errorf("modified old IPS fails validation: %w", err)
			}

			if err := tx.Set(item.ref, oldIPS); err != nil {
				return fmt.Errorf("failed to supersede old IPS: %w", err)
			}
		}

		toWrite := *newIPS
		toWrite.Version = nextVersion
		if err := validate(c.ipsSchema, &toWrite); err != nil {
			return fmt.Errorf("invalid IPS document: %w", err)
		}

		// 2. Create the new active document so concurrent or replayed versions cannot overwrite history.
		if err := tx.Create(newDocRef, &toWrite); err != nil {
			return fmt.Errorf("failed to create new IPS: %w", err)
		}

		assignedVersion = nextVersion
		return nil
	})

	if err != nil {
		return fmt.Errorf("failed to update IPS transactionally: %w", err)
	}
	newIPS.Version = assignedVersion

	return nil
}

// SetUserProfile sets the user profile for a given user.
func (c *Client) SetUserProfile(ctx context.Context, userID string, profile *contracts.UserProfile) error {
	if err := ValidateUserID(userID); err != nil {
		return err
	}
	if profile == nil {
		return fmt.Errorf("profile is nil")
	}
	if profile.UserID == "" {
		profile.UserID = userID
	} else if err := ValidateUserID(profile.UserID); err != nil {
		return err
	}

	if c.userProfileSchema != nil {
		if err := validate(c.userProfileSchema, profile); err != nil {
			return fmt.Errorf("invalid user profile: %w", err)
		}
	}

	_, err := c.fs.Collection(collectionUserProfiles).Doc(userID).Set(ctx, profile)
	if err != nil {
		return fmt.Errorf("failed to set user profile in firestore: %w", err)
	}

	return nil
}

// SetDocument records a DocumentItem in Firestore.
func (c *Client) SetDocument(ctx context.Context, item *contracts.DocumentItem) error {
	if item == nil {
		return fmt.Errorf("document item is nil")
	}
	if err := ValidateDocID(item.ID); err != nil {
		return fmt.Errorf("invalid document id: %w", err)
	}
	if item.UserID != "" {
		if err := ValidateUserID(item.UserID); err != nil {
			return err
		}
	}

	_, err := c.fs.Collection(collectionDocuments).Doc(item.ID).Set(ctx, item)
	if err != nil {
		return fmt.Errorf("failed to set document in firestore: %w", err)
	}

	return nil
}

// SetW2Document saves a validated W2Document to Firestore.
func (c *Client) SetW2Document(ctx context.Context, doc *contracts.W2Document) error {
	if doc == nil {
		return fmt.Errorf("w2 document is nil")
	}
	if err := ValidateDocID(doc.ID); err != nil {
		return fmt.Errorf("invalid w2 document id: %w", err)
	}
	if err := ValidateUserID(doc.UserID); err != nil {
		return err
	}

	if c.w2Schema != nil {
		if err := validate(c.w2Schema, doc); err != nil {
			return fmt.Errorf("invalid w2 document: %w", err)
		}
	}

	_, err := c.fs.Collection(collectionW2Documents).Doc(doc.ID).Set(ctx, doc)
	if err != nil {
		return fmt.Errorf("failed to set w2 document in firestore: %w", err)
	}

	return nil
}

// DeleteW2Document deletes a W2 document and its mirrored documents catalog row
// for a given user from Firestore.
func (c *Client) DeleteW2Document(ctx context.Context, userID string, docID string) error {
	if err := ValidateUserID(userID); err != nil {
		return err
	}
	if err := ValidateDocID(docID); err != nil {
		return fmt.Errorf("invalid doc_id: %w", err)
	}

	w2Ref := c.fs.Collection(collectionW2Documents).Doc(docID)
	catalogRef := c.fs.Collection(collectionDocuments).Doc(docID)

	return c.fs.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(w2Ref)
		if err != nil {
			return err
		}

		var w2 contracts.W2Document
		if err := doc.DataTo(&w2); err != nil {
			return fmt.Errorf("failed to parse existing w2 document: %w", err)
		}
		if w2.UserID != userID {
			return status.Error(codes.NotFound, fmt.Sprintf("w2 document %s not found", docID))
		}

		deleteCatalog := false
		catalogDoc, err := tx.Get(catalogRef)
		if err != nil {
			if !IsNotFound(err) {
				return fmt.Errorf("failed to read mirrored document from firestore: %w", err)
			}
		} else {
			var item contracts.DocumentItem
			if err := catalogDoc.DataTo(&item); err != nil {
				return fmt.Errorf("failed to parse mirrored document: %w", err)
			}
			deleteCatalog = item.UserID == userID
		}

		if err := tx.Delete(w2Ref); err != nil {
			return fmt.Errorf("failed to delete w2 document from firestore: %w", err)
		}
		if deleteCatalog {
			if err := tx.Delete(catalogRef); err != nil {
				return fmt.Errorf("failed to delete mirrored document from firestore: %w", err)
			}
		}
		return nil
	})
}

// CreateProposedAction inserts a new ProposedAction in Firestore and fails if action_id already exists.
func (c *Client) CreateProposedAction(ctx context.Context, action *contracts.ProposedAction) error {
	if action == nil {
		return fmt.Errorf("proposed action is nil")
	}
	if err := ValidateDocID(action.ActionID); err != nil {
		return fmt.Errorf("invalid action_id: %w", err)
	}
	if !action.Validate() {
		return fmt.Errorf("invalid proposed action %q", action.ActionID)
	}
	_, err := c.fs.Collection(collectionProposedActions).Doc(action.ActionID).Create(ctx, action)
	if err != nil {
		return fmt.Errorf("failed to create proposed action in firestore: %w", err)
	}
	return nil
}

// SetProposedAction persists or updates a ProposedAction in Firestore keyed by action_id.
func (c *Client) SetProposedAction(ctx context.Context, action *contracts.ProposedAction) error {
	if action == nil {
		return fmt.Errorf("proposed action is nil")
	}
	if err := ValidateDocID(action.ActionID); err != nil {
		return fmt.Errorf("invalid action_id: %w", err)
	}
	if !action.Validate() {
		return fmt.Errorf("invalid proposed action %q", action.ActionID)
	}
	_, err := c.fs.Collection(collectionProposedActions).Doc(action.ActionID).Set(ctx, action)
	if err != nil {
		return fmt.Errorf("failed to set proposed action in firestore: %w", err)
	}
	return nil
}

// ClaimProposedActionForExecution atomically verifies tenant ownership and the
// pending_approval guard in a Firestore transaction, then transitions the action
// to approved so concurrent resume requests cannot race broker execution.
func (c *Client) ClaimProposedActionForExecution(ctx context.Context, actionID, userID string, updated *contracts.ProposedAction) error {
	if err := ValidateUserID(userID); err != nil {
		return err
	}
	if err := ValidateDocID(actionID); err != nil {
		return fmt.Errorf("invalid action_id: %w", err)
	}
	if updated == nil {
		return fmt.Errorf("updated action is required")
	}
	docRef := c.fs.Collection(collectionProposedActions).Doc(actionID)
	return c.fs.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(docRef)
		if err != nil {
			return err
		}
		var existing contracts.ProposedAction
		if err := doc.DataTo(&existing); err != nil {
			return fmt.Errorf("parse existing proposed action: %w", err)
		}
		if existing.UserID == "" || existing.UserID != userID {
			return status.Error(codes.PermissionDenied, fmt.Sprintf("proposed action %q does not belong to caller", actionID))
		}
		if existing.Status != contracts.ActionStatusPendingApproval {
			return status.Error(codes.FailedPrecondition, fmt.Sprintf("proposed action %q is in status %q and cannot be modified", actionID, existing.Status))
		}
		if existing.CreatedAt.IsZero() || time.Since(existing.CreatedAt) > contracts.DefaultPendingActionTTL {
			return status.Error(codes.FailedPrecondition, fmt.Sprintf("proposed action %q has expired", actionID))
		}
		toWrite := *updated
		toWrite.ActionID = actionID
		toWrite.UserID = userID
		toWrite.CreatedAt = existing.CreatedAt
		toWrite.Status = contracts.ActionStatusApproved
		if !toWrite.Validate() {
			return fmt.Errorf("invalid proposed action %q", actionID)
		}
		return tx.Set(docRef, &toWrite)
	})
}

// RejectProposedAction atomically verifies tenant ownership and the
// pending_approval guard in a Firestore transaction, then transitions the action
// to rejected so a concurrent reject cannot overwrite an approved or executed order.
func (c *Client) RejectProposedAction(ctx context.Context, actionID, userID string) error {
	if err := ValidateUserID(userID); err != nil {
		return err
	}
	if err := ValidateDocID(actionID); err != nil {
		return fmt.Errorf("invalid action_id: %w", err)
	}
	docRef := c.fs.Collection(collectionProposedActions).Doc(actionID)
	return c.fs.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(docRef)
		if err != nil {
			return err
		}
		var existing contracts.ProposedAction
		if err := doc.DataTo(&existing); err != nil {
			return fmt.Errorf("parse existing proposed action: %w", err)
		}
		if existing.UserID == "" || existing.UserID != userID {
			return status.Error(codes.PermissionDenied, fmt.Sprintf("proposed action %q does not belong to caller", actionID))
		}
		if existing.Status != contracts.ActionStatusPendingApproval {
			return status.Error(codes.FailedPrecondition, fmt.Sprintf("proposed action %q is in status %q and cannot be modified", actionID, existing.Status))
		}
		return tx.Update(docRef, []firestore.Update{
			{Path: "status", Value: string(contracts.ActionStatusRejected)},
		})
	})
}

// SetBrokerCredentials persists a user's encrypted brokerage credentials in a dedicated
// Firestore collection isolated from user profiles.
func (c *Client) SetBrokerCredentials(ctx context.Context, userID string, rec *contracts.BrokerCredentialRecord) error {
	if err := ValidateUserID(userID); err != nil {
		return err
	}
	if rec == nil || rec.EncryptedPayload == "" {
		return fmt.Errorf("broker credential record and encrypted payload are required")
	}
	toWrite := *rec
	toWrite.UserID = userID
	_, err := c.fs.Collection(collectionBrokerCreds).Doc(userID).Set(ctx, &toWrite)
	if err != nil {
		return fmt.Errorf("failed to set broker credentials in firestore: %w", err)
	}
	return nil
}

// DeleteBrokerCredentials removes a user's stored brokerage credentials from Firestore.
func (c *Client) DeleteBrokerCredentials(ctx context.Context, userID string) error {
	if err := ValidateUserID(userID); err != nil {
		return err
	}
	_, err := c.fs.Collection(collectionBrokerCreds).Doc(userID).Delete(ctx)
	if err != nil && !IsNotFound(err) {
		return fmt.Errorf("failed to delete broker credentials from firestore: %w", err)
	}
	return nil
}
