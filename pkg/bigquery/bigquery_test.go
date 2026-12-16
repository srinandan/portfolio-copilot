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

package bigquery

import (
	"strings"
	"testing"
)

func TestValidateUserID(t *testing.T) {
	tests := []struct {
		name    string
		userID  string
		wantErr bool
	}{
		{name: "valid alphanumeric", userID: "user_123-abc", wantErr: false},
		{name: "valid numeric sub", userID: "100000000000000000001", wantErr: false},
		{name: "empty", userID: "", wantErr: true},
		{name: "whitespace only", userID: "   ", wantErr: true},
		{name: "sql injection attempt", userID: "u1' OR '1'='1", wantErr: true},
		{name: "path traversal", userID: "../admin", wantErr: true},
		{name: "too long", userID: strings.Repeat("a", 65), wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateUserID(tc.userID)
			if (err != nil) != tc.wantErr {
				t.Errorf("ValidateUserID(%q) error=%v, wantErr=%v", tc.userID, err, tc.wantErr)
			}
		})
	}
}

func TestNormalizeQueryLimit(t *testing.T) {
	tests := []struct {
		in   int
		want int64
	}{
		{-10, DefaultQueryLimit},
		{0, DefaultQueryLimit},
		{50, 50},
		{500, 500},
		{5000, MaxQueryLimit},
	}

	for _, tc := range tests {
		if got := normalizeQueryLimit(tc.in); got != tc.want {
			t.Errorf("normalizeQueryLimit(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestValidateDataset(t *testing.T) {
	tests := []struct {
		name    string
		dataset string
		wantErr bool
	}{
		{name: "default dataset", dataset: "portfolio_copilot", wantErr: false},
		{name: "custom alphanumeric underscore", dataset: "staging_portfolio_2026", wantErr: false},
		{name: "max length 128", dataset: strings.Repeat("a", 128), wantErr: false},
		{name: "empty", dataset: "", wantErr: true},
		{name: "whitespace only", dataset: "   ", wantErr: true},
		{name: "hyphen disallowed", dataset: "portfolio-copilot", wantErr: true},
		{name: "dot disallowed", dataset: "proj.dataset", wantErr: true},
		{name: "sql injection attempt", dataset: "portfolio_copilot; DROP TABLE x", wantErr: true},
		{name: "too long", dataset: strings.Repeat("a", 129), wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDataset(tc.dataset)
			if (err != nil) != tc.wantErr {
				t.Errorf("ValidateDataset(%q) error=%v, wantErr=%v", tc.dataset, err, tc.wantErr)
			}
		})
	}
}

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

func TestBigQueryRunner_DatasetHandling(t *testing.T) {
	t.Run("defaults to portfolio_copilot when env unset", func(t *testing.T) {
		t.Setenv("BIGQUERY_DATASET", "")
		runner := NewBigQueryRunner(nil)
		sql, err := runner.userTransactionsSQL()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(sql, "FROM portfolio_copilot.checking_transactions") {
			t.Errorf("expected default dataset in SQL, got: %s", sql)
		}
	})

	t.Run("uses custom BIGQUERY_DATASET", func(t *testing.T) {
		t.Setenv("BIGQUERY_DATASET", "custom_analytics_2026")
		runner := NewBigQueryRunner(nil)
		sql, err := runner.userTransactionsSQL()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(sql, "FROM custom_analytics_2026.checking_transactions") {
			t.Errorf("expected custom dataset in SQL, got: %s", sql)
		}
	})

	t.Run("rejects invalid BIGQUERY_DATASET in QueryUserTransactions", func(t *testing.T) {
		t.Setenv("BIGQUERY_DATASET", "bad-dataset; DROP TABLE x")
		runner := NewBigQueryRunner(nil)
		if _, err := runner.userTransactionsSQL(); err == nil {
			t.Fatal("expected userTransactionsSQL to reject invalid dataset")
		}
		_, err := runner.QueryUserTransactions(t.Context(), "user_123", 50)
		if err == nil || !strings.Contains(err.Error(), "invalid BigQuery dataset") {
			t.Fatalf("expected invalid dataset error, got: %v", err)
		}
	})
}

func TestBigQueryRunner_CloseNilSafe(t *testing.T) {
	var nilRunner *BigQueryRunner
	if err := nilRunner.Close(); err != nil {
		t.Errorf("expected nil runner Close() to return nil, got %v", err)
	}
	runner := NewBigQueryRunner(nil)
	if err := runner.Close(); err != nil {
		t.Errorf("expected nil-client runner Close() to return nil, got %v", err)
	}
}

func TestInsertTransactions_EmptyRows(t *testing.T) {
	runner := &BigQueryRunner{client: nil}
	err := runner.InsertTransactions(t.Context(), "portfolio_copilot", "checking_transactions", nil)
	if err != nil {
		t.Errorf("expected nil error on empty rows, got: %v", err)
	}
}
