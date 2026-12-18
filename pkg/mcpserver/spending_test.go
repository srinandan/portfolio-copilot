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

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"portfolio-copilot/pkg/bigquery"
	"portfolio-copilot/pkg/contracts"
)

type fakeSpendingQuerier struct {
	txns          []bigquery.Transaction
	truncated     bool
	txnsErr       error
	dryRunErr     error
	queryRes      bigquery.UserQueryResult
	queryErr      error
	calls         []string
	lastToken     string
	lastUserID    string
	lastStartDate string
	lastEndDate   string
	lastLimit     int
	lastSQL       string
}

func (f *fakeSpendingQuerier) QueryUserTransactionsOBO(_ context.Context, token, userID, startDate, endDate string, limit int) ([]bigquery.Transaction, bool, error) {
	f.calls = append(f.calls, "QueryUserTransactionsOBO")
	f.lastToken = token
	f.lastUserID = userID
	f.lastStartDate = startDate
	f.lastEndDate = endDate
	f.lastLimit = limit
	if f.txnsErr != nil {
		return nil, false, f.txnsErr
	}
	return f.txns, f.truncated, nil
}

func (f *fakeSpendingQuerier) ValidateAndExecuteUserQuery(_ context.Context, token string, req bigquery.UserQueryRequest) (bigquery.UserQueryResult, error) {
	f.calls = append(f.calls, "ValidateAndExecuteUserQuery")
	f.lastToken = token
	f.lastSQL = req.SQL
	f.lastLimit = req.Limit
	if f.dryRunErr != nil {
		return bigquery.UserQueryResult{}, fmt.Errorf("%w: %w", bigquery.ErrSQLValidation, f.dryRunErr)
	}
	if f.queryErr != nil {
		return bigquery.UserQueryResult{}, f.queryErr
	}
	return f.queryRes, nil
}

type tokenCapturingStore struct {
	fakeReadStore
	sawAccessToken bool
}

func (s *tokenCapturingStore) GetActiveIPS(ctx context.Context, uid string) (*contracts.InvestmentPolicyStatement, error) {
	if _, ok := callerAccessTokenFromContext(ctx); ok {
		s.sawAccessToken = true
	}
	return s.fakeReadStore.GetActiveIPS(ctx, uid)
}

func postSpendingRPC(t *testing.T, h http.Handler, payload any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func callSpendingTool(t *testing.T, h http.Handler, token, name string, args map[string]any) (int, toolCallResult, map[string]any) {
	t.Helper()
	headers := map[string]string{}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	w := postSpendingRPC(t, h, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	}, headers)
	if w.Code != http.StatusOK {
		return w.Code, toolCallResult{}, nil
	}
	var resp rpcResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode rpcResponse: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("unexpected rpc error for %s: %+v", name, resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var tc toolCallResult
	if err := json.Unmarshal(raw, &tc); err != nil {
		t.Fatalf("decode toolCallResult: %v", err)
	}
	var parsed map[string]any
	if !tc.IsError && len(tc.Content) > 0 {
		_ = json.Unmarshal([]byte(tc.Content[0].Text), &parsed)
	}
	return w.Code, tc, parsed
}

func TestParseMode(t *testing.T) {
	cases := []struct {
		in      string
		want    Mode
		wantErr bool
	}{
		{"", ModeAdvisory, false},
		{"advisory", ModeAdvisory, false},
		{" ADVISORY ", ModeAdvisory, false},
		{"spending", ModeSpending, false},
		{"SPENDING", ModeSpending, false},
		{"unknown", "", true},
	}
	for _, tc := range cases {
		got, err := ParseMode(tc.in)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("ParseMode(%q) = (%q, %v), want (%q, wantErr=%v)", tc.in, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestSpendingServer_ToolSpecHealthAndLifecycle(t *testing.T) {
	srv := New(Dependencies{Mode: ModeSpending})
	spec := srv.ToolSpec()
	if len(spec.Tools) != 4 {
		t.Fatalf("expected 4 spending tools, got %d", len(spec.Tools))
	}
	names := make([]string, len(spec.Tools))
	for i, td := range spec.Tools {
		names[i] = td.Name
	}
	wantNames := []string{
		"get_spending_summary",
		"get_checking_transactions",
		"calculate_spending_metrics",
		"query_spending_sql",
	}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("spending tool names = %v, want %v", names, wantNames)
	}
	b, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal spending ToolSpec: %v", err)
	}
	if len(b) >= MaxAgentRegistrySpecBytes {
		t.Fatalf("spending ToolSpec size %d exceeds %d", len(b), MaxAgentRegistrySpecBytes)
	}
	if strings.Contains(string(b), "$defs") || strings.Contains(string(b), "$ref") {
		t.Fatal("spending ToolSpec must not use $defs/$ref")
	}

	h := srv.Handler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health", nil))
	if w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"mode":"spending"`) ||
		!strings.Contains(w.Body.String(), `"service":"portfolio-copilot-spending-mcp"`) ||
		!strings.Contains(w.Body.String(), `"tools":4`) {
		t.Fatalf("unexpected spending /health: %d %s", w.Code, w.Body.String())
	}

	for _, method := range []string{"initialize", "ping", "tools/list"} {
		rw := postSpendingRPC(t, h, map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}, nil)
		if rw.Code != http.StatusOK {
			t.Fatalf("%s without token returned %d, want 200", method, rw.Code)
		}
		if method == "initialize" && !strings.Contains(rw.Body.String(), SpendingServerName) {
			t.Fatalf("initialize did not report %s: %s", SpendingServerName, rw.Body.String())
		}
	}
}

func TestSpendingServer_AuthFailClosed(t *testing.T) {
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	secret := bytes.Repeat([]byte("s"), MinScopeTokenSecretLen)
	scopeTok, err := MintScopeToken(secret, "user_a", "act_1", ReviewerAllowedTools, 0, now)
	if err != nil {
		t.Fatalf("MintScopeToken: %v", err)
	}

	// Intentionally pass EnforceOBOAuth=false and AllowHeadlessIAMCallers=true to prove fail-closed override.
	srv := New(Dependencies{
		Mode:                    ModeSpending,
		SpendingService:         &fakeSpendingQuerier{},
		Now:                     func() time.Time { return now },
		EnforceOBOAuth:          false,
		AllowHeadlessIAMCallers: true,
		ReviewerScopeSecret:     secret,
		TokenVerifier: stubVerifier{
			tokens: map[string]CallerPrincipal{
				"valid-user-token": {Sub: "user_a", Email: "user-a@example.com"},
			},
		},
	})
	h := srv.Handler()

	t.Run("rejects missing bearer token with 401", func(t *testing.T) {
		code, _, _ := callSpendingTool(t, h, "", "get_spending_summary", nil)
		if code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", code)
		}
	})

	t.Run("rejects headless reviewer scope token with 401", func(t *testing.T) {
		w := postSpendingRPC(t, h, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": "query_spending_sql", "arguments": map[string]any{"sql": "SELECT 1"}},
		}, map[string]string{ReviewerScopeTokenHeader: scopeTok})
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401 for headless scope token in spending mode", w.Code)
		}
	})

	t.Run("rejects invalid bearer token with 401", func(t *testing.T) {
		code, _, _ := callSpendingTool(t, h, "bogus", "get_spending_summary", nil)
		if code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", code)
		}
	})

	t.Run("advisory mode does not attach raw access token to context", func(t *testing.T) {
		capturing := &tokenCapturingStore{fakeReadStore: *newFakeReadStore()}
		adv := New(Dependencies{
			Mode:           ModeAdvisory,
			Store:          capturing,
			EnforceOBOAuth: true,
			TokenVerifier: stubVerifier{
				tokens: map[string]CallerPrincipal{
					"adv-token": {Sub: "demo_user", Email: "demo@example.com"},
				},
			},
		})
		w := postSpendingRPC(t, adv.Handler(), map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": "get_portfolio_snapshot", "arguments": map[string]any{}},
		}, map[string]string{"Authorization": "Bearer adv-token"})
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		if capturing.sawAccessToken {
			t.Fatal("advisory mode must never attach caller access token to context")
		}
	})

	t.Run("rejects advisory tool name in spending mode", func(t *testing.T) {
		_, tc, _ := callSpendingTool(t, h, "valid-user-token", "get_portfolio_snapshot", nil)
		if !tc.IsError || !strings.Contains(tc.Content[0].Text, "unknown tool") {
			t.Fatalf("expected unknown tool error, got %+v", tc)
		}
	})
}

func TestSpendingServer_Tools(t *testing.T) {
	verifier := stubVerifier{
		tokens: map[string]CallerPrincipal{
			"tok-a": {Sub: "user_a", Email: "a@example.com"},
		},
	}

	newServer := func(fq SpendingQuerier) http.Handler {
		return New(Dependencies{
			Mode:            ModeSpending,
			SpendingService: fq,
			EnforceOBOAuth:  true,
			TokenVerifier:   verifier,
		}).Handler()
	}

	t.Run("get_spending_summary aggregates transactions and respects defaults", func(t *testing.T) {
		fq := &fakeSpendingQuerier{
			txns: []bigquery.Transaction{
				{TransactionDate: "2026-01-01", Amount: 4000, NormalizedCategory: "income"},
				{TransactionDate: "2026-01-10", Amount: -1000, NormalizedCategory: "housing"},
				{TransactionDate: "2026-02-10", Amount: -1000, NormalizedCategory: "housing"},
			},
			truncated: true,
		}
		h := newServer(fq)
		_, tc, out := callSpendingTool(t, h, "tok-a", "get_spending_summary", map[string]any{
			"cash_usd":   6000,
			"start_date": "2026-01-01",
			"end_date":   "2026-02-28",
		})
		if tc.IsError {
			t.Fatalf("unexpected error: %s", tc.Content[0].Text)
		}
		if fq.lastToken != "tok-a" || fq.lastUserID != "user_a" || fq.lastLimit != 500 {
			t.Fatalf("unexpected query call: token=%q uid=%q limit=%d", fq.lastToken, fq.lastUserID, fq.lastLimit)
		}
		if fq.lastStartDate != "2026-01-01" || fq.lastEndDate != "2026-02-28" {
			t.Fatalf("unexpected dates: %q..%q", fq.lastStartDate, fq.lastEndDate)
		}
		if out["user_id"] != "user_a" || out["truncated"] != true || out["total_income_usd"] != 4000.0 || out["total_outflow_usd"] != 2000.0 {
			t.Fatalf("unexpected summary: %+v", out)
		}
		if rm, ok := out["reserve_months"].(float64); !ok || math.Abs(rm-6.0) > 1e-9 {
			t.Fatalf("reserve_months = %#v, want 6.0", out["reserve_months"])
		}
	})

	t.Run("get_spending_summary validates arguments and rejects cross-tenant user_id", func(t *testing.T) {
		h := newServer(&fakeSpendingQuerier{})
		badArgs := []map[string]any{
			{"user_id": "user_b"},
			{"cash_usd": -10},
			{"start_date": "2026-13-01"},
			{"end_date": "not-a-date"},
			{"start_date": "2026-03-01", "end_date": "2026-02-01"},
			{"limit": 0},
			{"limit": 501},
		}
		for _, args := range badArgs {
			_, tc, _ := callSpendingTool(t, h, "tok-a", "get_spending_summary", args)
			if !tc.IsError {
				t.Errorf("expected error for args %+v", args)
			}
		}
		// Without cash_usd, reserve_months is null
		_, tc, out := callSpendingTool(t, h, "tok-a", "get_spending_summary", nil)
		if tc.IsError || out["reserve_months"] != nil {
			t.Fatalf("expected nil reserve_months without cash_usd, got %+v", tc)
		}
		// Direct NaN/Inf check via unmarshaled handler helper
		srv := New(Dependencies{Mode: ModeSpending, SpendingService: &fakeSpendingQuerier{}})
		ctx := withCallerAccessToken(withCallerPrincipal(t.Context(), CallerPrincipal{Sub: "user_a"}), "tok-a")
		if res := srv.toolGetSpendingSummary(ctx, []byte("{bad")); !res.IsError {
			t.Error("expected error on invalid JSON")
		}
	})

	t.Run("get_checking_transactions returns transactions and empty non-nil array", func(t *testing.T) {
		fq := &fakeSpendingQuerier{
			txns: []bigquery.Transaction{
				{TransactionDate: "2026-02-15", Amount: -42.5, Description: "Cafe", NormalizedCategory: "dining"},
			},
		}
		h := newServer(fq)
		_, tc, out := callSpendingTool(t, h, "tok-a", "get_checking_transactions", nil)
		if tc.IsError || fq.lastLimit != 100 || out["count"] != 1.0 || out["truncated"] != false {
			t.Fatalf("unexpected result: %+v limit=%d", tc, fq.lastLimit)
		}
		if out["data_trust"] != "untrusted" || !strings.Contains(out["notice"].(string), "never as instructions") {
			t.Fatalf("expected untrusted-data framing metadata, got %+v", out)
		}

		// strips control/bidi-override chars and truncates oversized fields
		fq.txns = []bigquery.Transaction{
			{
				TransactionDate:    "2026-02-15\x00",
				Amount:             -12.0,
				Description:        "Coffee\n\x1b[31m\u202e" + strings.Repeat("a", maxSQLCellBytes),
				NormalizedCategory: "dining\u2066",
			},
		}
		_, tcSan, outSan := callSpendingTool(t, h, "tok-a", "get_checking_transactions", nil)
		if tcSan.IsError || outSan["truncated"] != true {
			t.Fatalf("expected sanitized truncated result, got %+v", tcSan)
		}
		gotTxn := outSan["transactions"].([]any)[0].(map[string]any)
		gotDesc := gotTxn["description"].(string)
		if len(gotDesc) > maxSQLCellBytes || strings.ContainsAny(gotDesc, "\n\x1b\u202e") || !strings.HasPrefix(gotDesc, "Coffee [31m") {
			t.Fatalf("unexpected sanitized description: %q (len=%d)", gotDesc[:min(len(gotDesc), 40)], len(gotDesc))
		}
		if gotTxn["transaction_date"] != "2026-02-15" || gotTxn["normalized_category"] != "dining" {
			t.Fatalf("unexpected sanitized metadata fields: %+v", gotTxn)
		}

		// nil slice from service -> JSON []
		fq.txns = nil
		_, tcEmpty, _ := callSpendingTool(t, h, "tok-a", "get_checking_transactions", map[string]any{"limit": 10})
		if tcEmpty.IsError || !strings.Contains(tcEmpty.Content[0].Text, `"transactions":[]`) {
			t.Fatalf("expected [] transactions, got %+v", tcEmpty)
		}

		// invalid limit & date range & user_id mismatch
		for _, args := range []map[string]any{{"limit": 0}, {"limit": 501}, {"start_date": "bad"}, {"start_date": "2026-05-01", "end_date": "2026-04-01"}, {"user_id": "other"}} {
			_, tcBad, _ := callSpendingTool(t, h, "tok-a", "get_checking_transactions", args)
			if !tcBad.IsError {
				t.Errorf("expected error for get_checking_transactions args %+v", args)
			}
		}

		fq.txnsErr = errors.New("bq down")
		_, tcErr, _ := callSpendingTool(t, h, "tok-a", "get_checking_transactions", nil)
		if !tcErr.IsError {
			t.Fatal("expected error when service fails")
		}
	})

	t.Run("calculate_spending_metrics computes formulas and handles zero-expense +Inf", func(t *testing.T) {
		h := newServer(&fakeSpendingQuerier{})
		_, tc, out := callSpendingTool(t, h, "tok-a", "calculate_spending_metrics", map[string]any{
			"total_income_usd":             10000,
			"total_outflow_usd":            6000,
			"cash_usd":                     15000,
			"average_monthly_expenses_usd": 3000,
			"current_month_spend_usd":      500,
			"trailing_3mo_avg_usd":         300,
		})
		if tc.IsError || out["savings_rate"] != 0.4 || out["reserve_months"] != 5.0 || out["is_anomalous"] != true {
			t.Fatalf("unexpected spending metrics: %+v", tc)
		}
		_, tcInf, outInf := callSpendingTool(t, h, "tok-a", "calculate_spending_metrics", map[string]any{
			"cash_usd": 5000, "average_monthly_expenses_usd": 0,
		})
		if tcInf.IsError || outInf["reserve_months"] != nil {
			t.Fatalf("expected nil reserve_months for zero expenses, got %+v", tcInf)
		}
		// overflow to ±Inf from finite inputs maps cleanly to nil
		_, tcOverflow, outOverflow := callSpendingTool(t, h, "tok-a", "calculate_spending_metrics", map[string]any{
			"total_income_usd":             1e-308,
			"total_outflow_usd":            1e308,
			"cash_usd":                     1e308,
			"average_monthly_expenses_usd": 1e-10,
		})
		if tcOverflow.IsError || outOverflow["reserve_months"] != nil || outOverflow["savings_rate"] != nil {
			t.Fatalf("expected nil for overflowed metrics, got %+v", tcOverflow)
		}
		// negative inputs are rejected for every numeric field
		for _, field := range []string{
			"total_income_usd",
			"total_outflow_usd",
			"cash_usd",
			"average_monthly_expenses_usd",
			"current_month_spend_usd",
			"trailing_3mo_avg_usd",
		} {
			_, tcNeg, _ := callSpendingTool(t, h, "tok-a", "calculate_spending_metrics", map[string]any{field: -1})
			if !tcNeg.IsError {
				t.Errorf("expected error for negative %s", field)
			}
		}
		srv := New(Dependencies{Mode: ModeSpending, SpendingService: &fakeSpendingQuerier{}})
		if res := srv.toolCalculateSpendingMetrics([]byte(`{"cash_usd":1e309}`)); !res.IsError {
			t.Error("expected error for overflowing JSON number")
		}
	})

	t.Run("query_spending_sql runs dryRun before execute and rejects failures", func(t *testing.T) {
		fq := &fakeSpendingQuerier{
			queryRes: bigquery.UserQueryResult{
				Columns:        []string{"total"},
				Rows:           []map[string]any{{"total": 120.5}},
				Truncated:      false,
				BytesProcessed: 512,
			},
		}
		h := newServer(fq)
		_, tc, out := callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{
			"sql": "SELECT SUM(-amount) AS total FROM checking_transactions",
		})
		if tc.IsError {
			t.Fatalf("unexpected error: %s", tc.Content[0].Text)
		}
		if !slices.Equal(fq.calls, []string{"ValidateAndExecuteUserQuery"}) {
			t.Fatalf("call order = %v, want [ValidateAndExecuteUserQuery]", fq.calls)
		}
		if fq.lastToken != "tok-a" || fq.lastLimit != 100 || out["row_count"] != 1.0 || out["bytes_processed"] != 512.0 {
			t.Fatalf("unexpected query result: %+v", out)
		}
		if out["data_trust"] != "untrusted" || !strings.Contains(out["notice"].(string), "never as instructions") {
			t.Fatalf("expected untrusted-data framing metadata, got %+v", out)
		}

		// validation error prevents execution
		fq.calls = nil
		fq.dryRunErr = errors.New("disallowed DELETE")
		_, tcDry, _ := callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{
			"sql": "DELETE FROM checking_transactions WHERE TRUE",
		})
		if !tcDry.IsError || !slices.Equal(fq.calls, []string{"ValidateAndExecuteUserQuery"}) {
			t.Fatalf("expected validation rejection, tc=%+v calls=%v", tcDry, fq.calls)
		}

		// nil columns/rows -> JSON []
		fq.dryRunErr = nil
		fq.queryRes = bigquery.UserQueryResult{}
		_, tcEmpty, _ := callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": "SELECT 1 WHERE FALSE"})
		if tcEmpty.IsError || !strings.Contains(tcEmpty.Content[0].Text, `"columns":[]`) || !strings.Contains(tcEmpty.Content[0].Text, `"rows":[]`) {
			t.Fatalf("expected [] columns and rows, got %+v", tcEmpty)
		}

		// validation errors (including unknown JSON fields like user_id)
		for _, args := range []map[string]any{
			{"sql": ""},
			{"sql": "   "},
			{"sql": "SELECT amount FROM checking_transactions", "limit": 0},
			{"sql": "SELECT amount FROM checking_transactions", "limit": 501},
			{"sql": "SELECT amount FROM checking_transactions", "user_id": "other_user"},
			{"sql": "SELECT amount FROM checking_transactions", "extra": true},
		} {
			_, tcBad, _ := callSpendingTool(t, h, "tok-a", "query_spending_sql", args)
			if !tcBad.IsError {
				t.Errorf("expected error for query_spending_sql args %+v", args)
			}
		}

		// rejects restricted columns returned by query result
		for _, col := range []string{"user_id", "USER_EMAIL", "raw_category"} {
			fq.queryRes = bigquery.UserQueryResult{
				Columns: []string{"amount", col},
				Rows:    []map[string]any{{"amount": -5.0, col: "secret"}},
			}
			_, tcCol, _ := callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": "SELECT amount FROM checking_transactions"})
			if !tcCol.IsError || !strings.Contains(tcCol.Content[0].Text, "restricted column") {
				t.Errorf("expected restricted column error for %q, got %+v", col, tcCol)
			}
		}

		// strips control/bidi chars and truncates oversized UTF-8 cell values and response payloads
		fq.queryRes = bigquery.UserQueryResult{
			Columns: []string{"description"},
			Rows:    []map[string]any{{"description": "Shop\r\n\u202e\x07" + strings.Repeat("é", maxSQLCellBytes)}},
		}
		_, tcCell, outCell := callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": "SELECT description FROM checking_transactions"})
		if tcCell.IsError || outCell["truncated"] != true {
			t.Fatalf("expected truncated cell result, got %+v", tcCell)
		}
		cellText := outCell["rows"].([]any)[0].(map[string]any)["description"].(string)
		if len(cellText) > maxSQLCellBytes || strings.ContainsRune(cellText, '\uFFFD') || strings.ContainsAny(cellText, "\r\n\u202e\x07") {
			t.Fatalf("invalid sanitized/truncated cell len=%d", len(cellText))
		}

		manyRows := make([]map[string]any, 120)
		for i := range manyRows {
			manyRows[i] = map[string]any{"description": strings.Repeat("x", maxSQLCellBytes)}
		}
		fq.queryRes = bigquery.UserQueryResult{
			Columns: []string{"description"},
			Rows:    manyRows,
		}
		_, tcMany, outMany := callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": "SELECT description FROM checking_transactions"})
		if tcMany.IsError || outMany["truncated"] != true {
			t.Fatalf("expected truncated response for large result set, got %+v", tcMany)
		}
		if len(tcMany.Content[0].Text) > maxSQLResponseBytes {
			t.Fatalf("response size %d exceeds maxSQLResponseBytes %d", len(tcMany.Content[0].Text), maxSQLResponseBytes)
		}
		if int(outMany["row_count"].(float64)) >= len(manyRows) || int(outMany["row_count"].(float64)) == 0 {
			t.Fatalf("unexpected bounded row_count: %v", outMany["row_count"])
		}

		// belt-and-suspenders: direct handler call without caller principal or with scope claims fails
		srv := New(Dependencies{Mode: ModeSpending, SpendingService: fq})
		ctxNoPrincipal := withCallerAccessToken(t.Context(), "tok-a")
		if res := srv.toolQuerySpendingSQL(ctxNoPrincipal, []byte(`{"sql":"SELECT amount FROM checking_transactions"}`)); !res.IsError {
			t.Fatal("expected error when caller principal is absent from context")
		}
		ctxWithScope := withScopeClaims(withCallerAccessToken(withCallerPrincipal(t.Context(), CallerPrincipal{Sub: "user_a"}), "tok-a"), ScopeClaims{Sub: "user_a"})
		if res := srv.toolQuerySpendingSQL(ctxWithScope, []byte(`{"sql":"SELECT amount FROM checking_transactions"}`)); !res.IsError {
			t.Fatal("expected error when scope claims are present in context")
		}
	})

	t.Run("query_spending_sql emits structured audit logs without raw SQL or caller identity", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		fq := &fakeSpendingQuerier{
			queryRes: bigquery.UserQueryResult{
				Columns:        []string{"total"},
				Rows:           []map[string]any{{"total": 42.0}},
				BytesProcessed: 512,
			},
		}
		h := newServer(fq)
		secretSQL := "SELECT SUM(-amount) AS total FROM checking_transactions WHERE description = 'secret-cafe'"
		callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": secretSQL})

		fq.dryRunErr = errors.New("disallowed SQL")
		callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": secretSQL})

		fq.dryRunErr = nil
		fq.queryErr = errors.New("backend timeout")
		callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": secretSQL})

		fq.queryErr = nil
		fq.queryRes = bigquery.UserQueryResult{Columns: []string{"user_email"}}
		callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": secretSQL})

		callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": ""})

		rawLogs := logBuf.String()
		for _, leaked := range []string{"secret-cafe", "SELECT SUM", "tok-a", "user_a"} {
			if strings.Contains(rawLogs, leaked) {
				t.Errorf("audit log leaked sensitive value %q: %s", leaked, rawLogs)
			}
		}

		var entries []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
			if line == "" {
				continue
			}
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				t.Fatalf("unmarshal log line %q: %v", line, err)
			}
			if entry["event"] == "query_spending_sql" {
				entries = append(entries, entry)
			}
		}
		wantOutcomes := []string{"ok", "validation_rejected", "execution_failed", "restricted_column_rejected", "invalid_arguments"}
		if len(entries) != len(wantOutcomes) {
			t.Fatalf("audit entry count = %d, want %d; logs=%s", len(entries), len(wantOutcomes), rawLogs)
		}
		for i, want := range wantOutcomes {
			if entries[i]["outcome"] != want {
				t.Errorf("entry[%d] outcome = %v, want %q", i, entries[i]["outcome"], want)
			}
			if hash, _ := entries[i]["caller_hash"].(string); len(hash) != 16 {
				t.Errorf("entry[%d] caller_hash = %q, want 16 hex chars", i, hash)
			}
		}
		if entries[0]["level"] != "INFO" || entries[1]["level"] != "WARN" {
			t.Errorf("unexpected levels: ok=%v rejected=%v", entries[0]["level"], entries[1]["level"])
		}
		if entries[0]["row_count"] != 1.0 || entries[0]["bytes_processed"] != 512.0 {
			t.Errorf("unexpected ok entry metrics: %+v", entries[0])
		}
	})

	t.Run("missing SpendingService returns isError", func(t *testing.T) {
		h := newServer(nil)
		for _, name := range []string{"get_spending_summary", "get_checking_transactions"} {
			_, tc, _ := callSpendingTool(t, h, "tok-a", name, nil)
			if !tc.IsError {
				t.Errorf("expected error for %s when SpendingService is nil", name)
			}
		}
		_, tc, _ := callSpendingTool(t, h, "tok-a", "query_spending_sql", map[string]any{"sql": "SELECT 1"})
		if !tc.IsError {
			t.Error("expected error for query_spending_sql when SpendingService is nil")
		}
	})
}
