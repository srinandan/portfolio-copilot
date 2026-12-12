package bigquery

import (
	"testing"
)

func TestQueryUserTransactions_RejectsInvalidUserID(t *testing.T) {
	runner := &BigQueryRunner{client: nil}
	for _, uid := range []string{"", "   ", "user' OR 1=1", "a/b"} {
		if _, err := runner.QueryUserTransactions(t.Context(), uid, 100); err == nil {
			t.Errorf("expected QueryUserTransactions to reject invalid user_id %q", uid)
		}
	}
}

func TestQueryUserTransactions_NilClientReturnsError(t *testing.T) {
	runner := &BigQueryRunner{client: nil}
	if _, err := runner.QueryUserTransactions(t.Context(), "user_123", 100); err == nil {
		t.Error("expected error when BigQuery client is nil")
	}
}

func TestInsertTransactions_EmptyRows(t *testing.T) {
	runner := &BigQueryRunner{client: nil}
	err := runner.InsertTransactions(t.Context(), "portfolio_copilot", "checking_transactions", nil)
	if err != nil {
		t.Errorf("expected nil error on empty rows, got: %v", err)
	}
}
