package contracts

import "time"

// BrokerProviderAlpacaPaper identifies user-supplied Alpaca paper trading credentials.
const BrokerProviderAlpacaPaper = "alpaca_paper"

// BrokerCredentialRecord stores a user's AES-256-GCM encrypted brokerage credentials in Firestore.
// It is strictly an internal storage contract and must never be returned directly to clients.
type BrokerCredentialRecord struct {
	UserID           string    `firestore:"user_id" json:"user_id"`
	Provider         string    `firestore:"provider" json:"provider"`
	EncryptedPayload string    `firestore:"encrypted_payload" json:"encrypted_payload"`
	KeyVersion       int       `firestore:"key_version" json:"key_version"`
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
