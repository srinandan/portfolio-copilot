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
	"time"

	"portfolio-copilot/pkg/contracts"
)

func TestAuditLogEntryValidation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	tests := []struct {
		name          string
		input         contracts.AuditLogEntry
		expectedValid bool
	}{
		{
			name: "Valid AuditLogEntry (agent actor)",
			input: contracts.AuditLogEntry{
				LogID:     "log_001",
				EventType: contracts.AuditEventActionProposed,
				Timestamp: now,
				Actor: contracts.ActorRef{
					Type:         contracts.ActorTypeAgent,
					SkillName:    ptrString("action-drafting"),
					SkillVersion: ptrString("0.1.0"),
				},
				RelatedActionID: ptrString("action_777"),
				Detail:          ptrString("Proposed buy order of 15 AAPL"),
			},
			expectedValid: true,
		},
		{
			name: "Valid AuditLogEntry (human actor)",
			input: contracts.AuditLogEntry{
				LogID:     "log_002",
				EventType: contracts.AuditEventApprovalGranted,
				Timestamp: now,
				Actor: contracts.ActorRef{
					Type:   contracts.ActorTypeHuman,
					UserID: ptrString("user_123"),
				},
				RelatedActionID: ptrString("action_777"),
				Detail:          ptrString("User approved proposed action_777"),
			},
			expectedValid: true,
		},
		{
			name: "Missing log ID (invalid)",
			input: contracts.AuditLogEntry{
				LogID:     "",
				EventType: contracts.AuditEventActionProposed,
				Timestamp: now,
				Actor: contracts.ActorRef{
					Type: contracts.ActorTypeAgent,
				},
			},
			expectedValid: false,
		},
		{
			name: "Invalid event type enum (invalid)",
			input: contracts.AuditLogEntry{
				LogID:     "log_001",
				EventType: contracts.AuditEventType("unknown_event"),
				Timestamp: now,
				Actor: contracts.ActorRef{
					Type: contracts.ActorTypeAgent,
				},
			},
			expectedValid: false,
		},
		{
			name: "Missing/invalid actor type (invalid)",
			input: contracts.AuditLogEntry{
				LogID:     "log_001",
				EventType: contracts.AuditEventActionProposed,
				Timestamp: now,
				Actor: contracts.ActorRef{
					Type: contracts.ActorType("system"),
				},
			},
			expectedValid: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.input.Validate() != tc.expectedValid {
				t.Errorf("expected Validate() to be %v, got %v", tc.expectedValid, tc.input.Validate())
			}
		})
	}
}
