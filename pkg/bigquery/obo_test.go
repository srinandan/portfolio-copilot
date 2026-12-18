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
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type staticTokenSource struct {
	tok *oauth2.Token
	err error
}

func (s staticTokenSource) Token() (*oauth2.Token, error) {
	return s.tok, s.err
}

func newTestOBOClient(t *testing.T, handler http.HandlerFunc) (*OBOClient, *httptest.Server) {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	client, err := newOBOClient(
		"test-project",
		"portfolio_copilot",
		ts.URL,
		ts.Client(),
		staticTokenSource{tok: &oauth2.Token{AccessToken: "sa-dryrun-token"}},
	)
	if err != nil {
		t.Fatalf("newOBOClient: %v", err)
	}
	client.pollDelay = time.Millisecond
	return client, ts
}

func TestNewOBOClient_Validation(t *testing.T) {
	ts := staticTokenSource{tok: &oauth2.Token{AccessToken: "sa-tok"}}
	if _, err := newOBOClient("", "portfolio_copilot", "https://example.invalid", nil, ts); err == nil {
		t.Fatal("expected error for empty projectID")
	}
	if _, err := newOBOClient("proj", "bad-dataset;drop", "https://example.invalid", nil, ts); err == nil {
		t.Fatal("expected error for invalid dataset")
	}
	c, err := newOBOClient("proj", "", "https://example.invalid", nil, ts)
	if err != nil {
		t.Fatalf("unexpected error with empty dataset default: %v", err)
	}
	if c.dataset != DefaultDataset {
		t.Errorf("dataset = %q, want %q", c.dataset, DefaultDataset)
	}
}

func TestOBOClient_DryRunValidateSQL(t *testing.T) {
	t.Run("accepts valid SELECT referencing only checking_transactions", func(t *testing.T) {
		var gotAuth, gotPath string
		var gotBody map[string]any
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"statistics": {
					"query": {
						"statementType": "SELECT",
						"referencedTables": [
							{"projectId": "test-project", "datasetId": "portfolio_copilot", "tableId": "checking_transactions"}
						],
						"totalBytesProcessed": "4096"
					}
				}
			}`))
		})

		res, err := c.DryRunValidateSQL(t.Context(), "SELECT amount FROM checking_transactions LIMIT 10")
		if err != nil {
			t.Fatalf("DryRunValidateSQL: %v", err)
		}
		if res.StatementType != "SELECT" || res.TotalBytesProcessed != 4096 {
			t.Fatalf("unexpected DryRunResult: %+v", res)
		}
		if gotAuth != "Bearer sa-dryrun-token" {
			t.Errorf("Authorization = %q, want SA bearer token", gotAuth)
		}
		if gotPath != "/projects/test-project/jobs" {
			t.Errorf("path = %q, want /projects/test-project/jobs", gotPath)
		}
		cfg := gotBody["configuration"].(map[string]any)
		if cfg["dryRun"] != true {
			t.Errorf("configuration.dryRun = %v, want true", cfg["dryRun"])
		}
		qCfg := cfg["query"].(map[string]any)
		if qCfg["useLegacySql"] != false || qCfg["createSession"] != false {
			t.Errorf("unexpected query config: %+v", qCfg)
		}
	})

	t.Run("accepts exact MaxBytesBilled boundary", func(t *testing.T) {
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"statistics":{"query":{"statementType":"SELECT","totalBytesProcessed":"` + strconv.Itoa(MaxBytesBilled) + `"}}}`))
		})
		res, err := c.DryRunValidateSQL(t.Context(), "SELECT 1")
		if err != nil || res.TotalBytesProcessed != MaxBytesBilled {
			t.Fatalf("got res=%+v err=%v, want MaxBytesBilled", res, err)
		}
	})

	t.Run("precheck rejects empty, semicolon, and EXTERNAL_QUERY without network call", func(t *testing.T) {
		var calls atomic.Int32
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusOK)
		})
		for _, sql := range []string{
			"",
			"   ",
			"SELECT 1; DROP TABLE checking_transactions",
			"SELECT 1;",
			"SELECT * FROM EXTERNAL_QUERY('conn', 'SELECT 1')",
			"select * from external_query('conn', 'SELECT 1')",
		} {
			if _, err := c.DryRunValidateSQL(t.Context(), sql); err == nil {
				t.Errorf("expected precheck rejection for %q", sql)
			}
		}
		if calls.Load() != 0 {
			t.Errorf("expected 0 HTTP calls on precheck rejection, got %d", calls.Load())
		}
	})

	t.Run("rejects disallowed statement types, tables, routines, and byte counts", func(t *testing.T) {
		overCeiling := strconv.Itoa(MaxBytesBilled + 1)
		cases := []struct {
			name string
			body string
		}{
			{"DDL CREATE", `{"statistics":{"query":{"statementType":"CREATE_TABLE","totalBytesProcessed":"0"}}}`},
			{"DML DELETE", `{"statistics":{"query":{"statementType":"DELETE","totalBytesProcessed":"0"}}}`},
			{"DML UPDATE", `{"statistics":{"query":{"statementType":"UPDATE","totalBytesProcessed":"0"}}}`},
			{"DML INSERT", `{"statistics":{"query":{"statementType":"INSERT","totalBytesProcessed":"0"}}}`},
			{"SCRIPT", `{"statistics":{"query":{"statementType":"SCRIPT","totalBytesProcessed":"0"}}}`},
			{"EXPORT_DATA", `{"statistics":{"query":{"statementType":"EXPORT_DATA","totalBytesProcessed":"0"}}}`},
			{"missing statistics.query", `{"statistics":{}}`},
			{"cross-project table", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"other-proj","datasetId":"portfolio_copilot","tableId":"checking_transactions"}],"totalBytesProcessed":"10"}}}`},
			{"cross-dataset table", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"other_ds","tableId":"checking_transactions"}],"totalBytesProcessed":"10"}}}`},
			{"bigquery-public-data", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"bigquery-public-data","datasetId":"samples","tableId":"shakespeare"}],"totalBytesProcessed":"10"}}}`},
			{"INFORMATION_SCHEMA", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"INFORMATION_SCHEMA.TABLES"}],"totalBytesProcessed":"10"}}}`},
			{"wrong table in same dataset", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"other_table"}],"totalBytesProcessed":"10"}}}`},
			{"referenced routine", `{"statistics":{"query":{"statementType":"SELECT","referencedRoutines":[{"projectId":"test-project","datasetId":"portfolio_copilot","routineId":"my_udf"}],"totalBytesProcessed":"10"}}}`},
			{"exceeds MaxBytesBilled", `{"statistics":{"query":{"statementType":"SELECT","totalBytesProcessed":"` + overCeiling + `"}}}`},
			{"negative bytes", `{"statistics":{"query":{"statementType":"SELECT","totalBytesProcessed":"-1"}}}`},
			{"non-numeric bytes", `{"statistics":{"query":{"statementType":"SELECT","totalBytesProcessed":"abc"}}}`},
			{"empty bytes", `{"statistics":{"query":{"statementType":"SELECT","totalBytesProcessed":""}}}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(tc.body))
				})
				if _, err := c.DryRunValidateSQL(t.Context(), "SELECT 1"); err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
			})
		}
	})

	t.Run("handles token source error and strips token from HTTP error", func(t *testing.T) {
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"status":"PERMISSION_DENIED","message":"echo sa-dryrun-token"}}`))
		})
		_, err := c.DryRunValidateSQL(t.Context(), "SELECT 1")
		if err == nil || strings.Contains(err.Error(), "sa-dryrun-token") {
			t.Fatalf("expected sanitized error without token, got %v", err)
		}

		c.dryRunTokenSource = staticTokenSource{err: errors.New("adc failed")}
		if _, err := c.DryRunValidateSQL(t.Context(), "SELECT 1"); err == nil {
			t.Fatal("expected error when token source fails")
		}
	})
}

func TestOBOClient_ExecuteUserQuery(t *testing.T) {
	t.Run("happy path with typed value decoding and labels", func(t *testing.T) {
		var gotAuth, gotMethod, gotPath string
		var gotPayload map[string]any
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotMethod = r.Method
			gotPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&gotPayload)
			_, _ = w.Write([]byte(`{
				"jobComplete": true,
				"totalBytesProcessed": "2048",
				"schema": {
					"fields": [
						{"name": "cnt", "type": "INT64"},
						{"name": "amt", "type": "FLOAT64"},
						{"name": "flag", "type": "BOOL"},
						{"name": "dt", "type": "DATE"},
						{"name": "num", "type": "NUMERIC"},
						{"name": "note", "type": "STRING"},
						{"name": "empty", "type": "STRING"}
					]
				},
				"rows": [
					{"f": [{"v": "7"}, {"v": "-42.5"}, {"v": "true"}, {"v": "2026-03-01"}, {"v": "123.45"}, {"v": "coffee"}, {"v": null}]}
				]
			}`))
		})

		res, err := c.ExecuteUserQuery(t.Context(), "user-3lo-tok", UserQueryRequest{
			SQL:   "SELECT 1",
			Limit: 10,
		})
		if err != nil {
			t.Fatalf("ExecuteUserQuery: %v", err)
		}
		if gotAuth != "Bearer user-3lo-tok" || gotMethod != http.MethodPost || gotPath != "/projects/test-project/queries" {
			t.Fatalf("unexpected request: auth=%q method=%q path=%q", gotAuth, gotMethod, gotPath)
		}
		if gotPayload["maxResults"] != float64(11) {
			t.Errorf("maxResults = %v, want 11 (limit+1)", gotPayload["maxResults"])
		}
		if gotPayload["maximumBytesBilled"] != strconv.Itoa(MaxBytesBilled) {
			t.Errorf("maximumBytesBilled = %v, want %d", gotPayload["maximumBytesBilled"], MaxBytesBilled)
		}
		if gotPayload["timeoutMs"] != float64(15000) || gotPayload["jobTimeoutMs"] != "30000" {
			t.Errorf("unexpected timeouts: %v / %v", gotPayload["timeoutMs"], gotPayload["jobTimeoutMs"])
		}
		if gotPayload["useLegacySql"] != false || gotPayload["createSession"] != false {
			t.Errorf("unexpected flags: %+v", gotPayload)
		}
		labels := gotPayload["labels"].(map[string]any)
		if labels["app"] != "portfolio-copilot" || labels["appid"] != "portfolio-copilot" {
			t.Errorf("unexpected labels: %+v", labels)
		}
		if res.Truncated || res.BytesProcessed != 2048 || len(res.Rows) != 1 || len(res.Columns) != 7 {
			t.Fatalf("unexpected result: %+v", res)
		}
		row := res.Rows[0]
		if v, ok := row["cnt"].(int64); !ok || v != 7 {
			t.Errorf("cnt = %#v, want int64(7)", row["cnt"])
		}
		if v, ok := row["amt"].(float64); !ok || v != -42.5 {
			t.Errorf("amt = %#v, want float64(-42.5)", row["amt"])
		}
		if v, ok := row["flag"].(bool); !ok || !v {
			t.Errorf("flag = %#v, want true", row["flag"])
		}
		if v, ok := row["dt"].(string); !ok || v != "2026-03-01" {
			t.Errorf("dt = %#v, want 2026-03-01", row["dt"])
		}
		if v, ok := row["num"].(string); !ok || v != "123.45" {
			t.Errorf("num = %#v, want 123.45", row["num"])
		}
		if v, ok := row["note"].(string); !ok || v != "coffee" {
			t.Errorf("note = %#v, want coffee", row["note"])
		}
		if row["empty"] != nil {
			t.Errorf("empty = %#v, want nil", row["empty"])
		}
	})

	t.Run("polls jobs.getQueryResults until jobComplete with location", func(t *testing.T) {
		var postCalls, getCalls atomic.Int32
		var gotLocation, gotMaxResults string
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer user-tok" {
				t.Errorf("unexpected auth header on %s: %q", r.Method, r.Header.Get("Authorization"))
			}
			if r.Method == http.MethodPost {
				postCalls.Add(1)
				_, _ = w.Write([]byte(`{"jobComplete": false, "jobReference": {"jobId": "job-123", "location": "US"}}`))
				return
			}
			n := getCalls.Add(1)
			gotLocation = r.URL.Query().Get("location")
			gotMaxResults = r.URL.Query().Get("maxResults")
			if r.URL.Path != "/projects/test-project/queries/job-123" {
				t.Errorf("unexpected poll path: %s", r.URL.Path)
			}
			if n == 1 {
				_, _ = w.Write([]byte(`{"jobComplete": false, "jobReference": {"jobId": "job-123", "location": "US"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"jobComplete": true, "schema": {"fields": [{"name": "x", "type": "INTEGER"}]}, "rows": [{"f": [{"v": "9"}]}]}`))
		})

		res, err := c.ExecuteUserQuery(t.Context(), "user-tok", UserQueryRequest{SQL: "SELECT 9 AS x", Limit: 5})
		if err != nil {
			t.Fatalf("ExecuteUserQuery polling: %v", err)
		}
		if postCalls.Load() != 1 || getCalls.Load() != 2 {
			t.Fatalf("calls post=%d get=%d, want 1 and 2", postCalls.Load(), getCalls.Load())
		}
		if gotLocation != "US" || gotMaxResults != "6" {
			t.Errorf("poll query location=%q maxResults=%q, want US and 6", gotLocation, gotMaxResults)
		}
		if len(res.Rows) != 1 || res.Rows[0]["x"] != int64(9) {
			t.Fatalf("unexpected polled rows: %+v", res.Rows)
		}
	})

	t.Run("stops polling when context expires", func(t *testing.T) {
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"jobComplete": false, "jobReference": {"jobId": "job-slow"}}`))
		})
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
		defer cancel()
		if _, err := c.ExecuteUserQuery(ctx, "user-tok", UserQueryRequest{SQL: "SELECT 1", Limit: 5}); err == nil {
			t.Fatal("expected timeout error while polling")
		}
	})

	t.Run("detects truncation when rows exceed limit and trims output", func(t *testing.T) {
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{
				"jobComplete": true,
				"schema": {"fields": [{"name": "id", "type": "STRING"}]},
				"rows": [{"f": [{"v": "1"}]}, {"f": [{"v": "2"}]}, {"f": [{"v": "3"}]}]
			}`))
		})
		res, err := c.ExecuteUserQuery(t.Context(), "user-tok", UserQueryRequest{SQL: "SELECT id", Limit: 2})
		if err != nil {
			t.Fatalf("ExecuteUserQuery: %v", err)
		}
		if !res.Truncated || len(res.Rows) != 2 {
			t.Fatalf("got truncated=%v len=%d, want true and 2", res.Truncated, len(res.Rows))
		}
	})

	t.Run("empty result returns non-nil slices that encode as []", func(t *testing.T) {
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"jobComplete": true}`))
		})
		res, err := c.ExecuteUserQuery(t.Context(), "user-tok", UserQueryRequest{SQL: "SELECT 1 WHERE FALSE"})
		if err != nil {
			t.Fatalf("ExecuteUserQuery: %v", err)
		}
		if res.Columns == nil || res.Rows == nil {
			t.Fatalf("expected non-nil Columns and Rows: %+v", res)
		}
		raw, _ := json.Marshal(res)
		if !strings.Contains(string(raw), `"columns":[]`) || !strings.Contains(string(raw), `"rows":[]`) {
			t.Errorf("expected [] in JSON, got %s", raw)
		}
	})

	t.Run("refuses redirects without forwarding bearer token", func(t *testing.T) {
		var redirected bool
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			redirected = true
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(target.Close)

		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		})
		_, err := c.ExecuteUserQuery(t.Context(), "secret-user-token", UserQueryRequest{SQL: "SELECT 1"})
		if err == nil || redirected {
			t.Fatalf("expected redirect refusal without hitting target: err=%v redirected=%v", err, redirected)
		}
		if strings.Contains(err.Error(), "secret-user-token") {
			t.Fatalf("error leaked bearer token: %v", err)
		}
	})

	t.Run("rejects empty bearer token, empty SQL, and out-of-range limits", func(t *testing.T) {
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		if _, err := c.ExecuteUserQuery(t.Context(), "   ", UserQueryRequest{SQL: "SELECT 1"}); err == nil {
			t.Error("expected error for blank bearer token")
		}
		if _, err := c.ExecuteUserQuery(t.Context(), "tok", UserQueryRequest{SQL: "   "}); err == nil {
			t.Error("expected error for blank SQL")
		}
		if _, err := c.ExecuteUserQuery(t.Context(), "tok", UserQueryRequest{SQL: "SELECT 1", Limit: -1}); err == nil {
			t.Error("expected error for negative limit")
		}
		if _, err := c.ExecuteUserQuery(t.Context(), "tok", UserQueryRequest{SQL: "SELECT 1", Limit: 501}); err == nil {
			t.Error("expected error for limit > 500")
		}
	})
}

func TestOBOClient_QueryUserTransactionsOBO(t *testing.T) {
	t.Run("applies optional date filters and returns decoded transactions", func(t *testing.T) {
		var gotPayload map[string]any
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&gotPayload)
			_, _ = w.Write([]byte(`{
				"jobComplete": true,
				"schema": {
					"fields": [
						{"name": "transaction_date", "type": "DATE"},
						{"name": "amount", "type": "FLOAT64"},
						{"name": "description", "type": "STRING"},
						{"name": "normalized_category", "type": "STRING"}
					]
				},
				"rows": [
					{"f": [{"v": "2026-02-15"}, {"v": "-55.25"}, {"v": "Bistro"}, {"v": "dining"}]}
				]
			}`))
		})

		txns, truncated, err := c.QueryUserTransactionsOBO(t.Context(), "user-tok", "user_123", "2026-02-01", "2026-02-28", 50)
		if err != nil {
			t.Fatalf("QueryUserTransactionsOBO: %v", err)
		}
		if truncated || len(txns) != 1 {
			t.Fatalf("got len=%d truncated=%v, want 1 and false", len(txns), truncated)
		}
		if txns[0].TransactionDate != "2026-02-15" || txns[0].Amount != -55.25 || txns[0].Description != "Bistro" || txns[0].NormalizedCategory != "dining" {
			t.Errorf("unexpected txn: %+v", txns[0])
		}
		sqlStr := gotPayload["query"].(string)
		if !strings.Contains(sqlStr, "WHERE user_id = @user_id") ||
			!strings.Contains(sqlStr, "AND transaction_date >= @start_date") ||
			!strings.Contains(sqlStr, "AND transaction_date <= @end_date") {
			t.Errorf("unexpected SQL: %s", sqlStr)
		}
		if gotPayload["parameterMode"] != "NAMED" {
			t.Errorf("parameterMode = %v, want NAMED", gotPayload["parameterMode"])
		}
		params := gotPayload["queryParameters"].([]any)
		if len(params) != 3 {
			t.Fatalf("len(queryParameters) = %d, want 3", len(params))
		}
	})

	t.Run("omits date predicates when empty and returns non-nil empty slice", func(t *testing.T) {
		var gotPayload map[string]any
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&gotPayload)
			_, _ = w.Write([]byte(`{"jobComplete": true}`))
		})
		txns, truncated, err := c.QueryUserTransactionsOBO(t.Context(), "user-tok", "user_123", "", "", 100)
		if err != nil {
			t.Fatalf("QueryUserTransactionsOBO: %v", err)
		}
		if txns == nil || len(txns) != 0 || truncated {
			t.Fatalf("got txns=%#v truncated=%v, want non-nil empty and false", txns, truncated)
		}
		sqlStr := gotPayload["query"].(string)
		if strings.Contains(sqlStr, "start_date") || strings.Contains(sqlStr, "end_date") {
			t.Errorf("unexpected date predicates in SQL: %s", sqlStr)
		}
	})

	t.Run("rejects invalid user_id, invalid dates, and inverted range", func(t *testing.T) {
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		cases := []struct {
			name  string
			uid   string
			start string
			end   string
		}{
			{"bad user_id", "../bad", "", ""},
			{"bad start_date format", "user_1", "02/01/2026", ""},
			{"bad start_date value", "user_1", "2026-02-30", ""},
			{"bad end_date format", "user_1", "", "2026-1-5"},
			{"start after end", "user_1", "2026-03-01", "2026-02-01"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, _, err := c.QueryUserTransactionsOBO(t.Context(), "user-tok", tc.uid, tc.start, tc.end, 10); err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
			})
		}
	})
}
