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

import "time"

// BrokerProviderAlpacaPaper identifies user-supplied Alpaca paper trading credentials.
const BrokerProviderAlpacaPaper = "alpaca_paper"

// BrokerCredentialRecord stores a user's Cloud KMS-encrypted brokerage credentials
// (base64-encoded ciphertext) in Firestore. It is strictly an internal storage contract
// and must never be returned directly to clients.
type BrokerCredentialRecord struct {
	UserID           string    `firestore:"user_id" json:"user_id"`
	Provider         string    `firestore:"provider" json:"provider"`
	EncryptedPayload string    `firestore:"encrypted_payload" json:"encrypted_payload"`
	KeyHint          string    `firestore:"key_hint" json:"key_hint"`
	AccountNumber    string    `firestore:"account_number,omitempty" json:"account_number,omitempty"`
	AccountStatus    string    `firestore:"account_status,omitempty" json:"account_status,omitempty"`
	UpdatedAt        time.Time `firestore:"updated_at" json:"updated_at"`
}

// BrokerConnectionStatus is the safe API view of a user's optional brokerage connection.
// It never exposes raw API keys or secrets.
type BrokerConnectionStatus struct {
	Connected            bool   `json:"connected"`
	Provider             string `json:"provider"`
	KeyHint              string `json:"key_hint,omitempty"`
	AccountNumber        string `json:"account_number,omitempty"`
	AccountStatus        string `json:"account_status,omitempty"`
	UpdatedAt            string `json:"updated_at,omitempty"`
	EncryptionConfigured bool   `json:"encryption_configured"`
}
