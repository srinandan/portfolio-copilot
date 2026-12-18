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
	"math"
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
	for _, badProject := range []string{
		"",
		"   ",
		"proj",
		"Test-Project",
		"1test-project",
		"test-project-",
		"test_project",
		"../evil-proj",
		"a" + strings.Repeat("b", 30),
	} {
		if _, err := newOBOClient(badProject, "portfolio_copilot", "https://example.invalid", nil, ts); err == nil {
			t.Errorf("expected error for invalid projectID %q", badProject)
		}
	}
	if _, err := newOBOClient("test-project", "bad-dataset;drop", "https://example.invalid", nil, ts); err == nil {
		t.Fatal("expected error for invalid dataset")
	}
	c, err := newOBOClient("test-project", "", "https://example.invalid", nil, ts)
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
					},
					"rowLevelSecurityStatistics": {"rowLevelSecurityApplied": true}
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
			_, _ = w.Write([]byte(`{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"checking_transactions"}],"totalBytesProcessed":"` + strconv.Itoa(MaxBytesBilled) + `"},"rowLevelSecurityStatistics":{"rowLevelSecurityApplied":true}}}`))
		})
		res, err := c.DryRunValidateSQL(t.Context(), "SELECT COUNT(*), SUM(amount * -1) FROM checking_transactions")
		if err != nil || res.TotalBytesProcessed != MaxBytesBilled {
			t.Fatalf("got res=%+v err=%v, want MaxBytesBilled", res, err)
		}
	})

	t.Run("accepts omitted totalBytesProcessed when row-level security is applied", func(t *testing.T) {
		for _, body := range []string{
			`{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"checking_transactions"}]},"rowLevelSecurityStatistics":{"rowLevelSecurityApplied":true}}}`,
			`{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"checking_transactions"}],"totalBytesProcessed":""},"rowLevelSecurityStatistics":{"rowLevelSecurityApplied":true}}}`,
		} {
			c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			})
			res, err := c.DryRunValidateSQL(t.Context(), "SELECT amount FROM checking_transactions")
			if err != nil || res.StatementType != "SELECT" || res.TotalBytesProcessed != 0 {
				t.Fatalf("got res=%+v err=%v, want SELECT with 0 bytes", res, err)
			}
		}
	})

	t.Run("precheck rejects empty, oversized, and disallowed SQL without network call", func(t *testing.T) {
		var calls atomic.Int32
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusOK)
		})
		oversized := "SELECT amount FROM checking_transactions WHERE description = '" + strings.Repeat("a", maxSQLBytes) + "'"
		for _, sql := range []string{
			"",
			"   ",
			oversized,
			"SELECT amount FROM checking_transactions; DROP TABLE checking_transactions",
			"SELECT amount FROM checking_transactions;",
			"SELECT amount FROM EXTERNAL_QUERY('conn', 'SELECT 1')",
			"select amount from external_query('conn', 'SELECT 1')",
			"SELECT amount FROM EXTERNAL_OBJECT_TRANSFORM(TABLE checking_transactions, ['RESIZE'])",
			"SELECT * FROM VECTOR_SEARCH(TABLE checking_transactions, 'emb', (SELECT 1))",
			"SELECT table_name FROM INFORMATION_SCHEMA.TABLES",
			"SELECT AI.GENERATE('hello')",
			"SELECT ml . PREDICT(MODEL m, TABLE checking_transactions)",
			"WITH RECURSIVE r AS (SELECT 1 AS n UNION ALL SELECT n+1 FROM r) SELECT n FROM r",
			"WITH /* split */ RECURSIVE r AS (SELECT 1) SELECT 1 FROM r",
			"SELECT x FROM UNNEST(GENERATE_ARRAY(1, 1000)) AS x",
			"SELECT x FROM UNNEST(GENERATE_DATE_ARRAY('2026-01-01', '2026-12-31')) AS x",
			"SELECT x FROM UNNEST(GENERATE_TIMESTAMP_ARRAY('2026-01-01', '2026-01-02', INTERVAL 1 SECOND)) AS x",
			"SELECT REPEAT('a', 100000) FROM checking_transactions",
			"SELECT a.amount FROM checking_transactions a CROSS JOIN checking_transactions b",
			"SELECT amount FROM checking_transactions FOR SYSTEM_TIME AS OF TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL 1 HOUR)",
			"SELECT amount FROM checking_transactions FOR /* split */ SYSTEM_TIME AS OF CURRENT_TIMESTAMP()",
			"SELECT * FROM APPENDS(TABLE checking_transactions, NULL, NULL)",
			"SELECT amount FROM APPENDS (TABLE checking_transactions, NULL, NULL)",
			"SELECT amount FROM CHANGES(TABLE checking_transactions, NULL, NULL)",
			"SELECT amount FROM CHANGES /* split */ (TABLE checking_transactions, NULL, NULL)",
			"SELECT user_id FROM checking_transactions",
			"SELECT USER_EMAIL FROM checking_transactions",
			"SELECT raw_category FROM checking_transactions",
			"SELECT * FROM checking_transactions",
			"SELECT /* split */ * FROM checking_transactions",
			"SELECT DISTINCT * FROM checking_transactions",
			"SELECT t.* FROM checking_transactions t",
			"SELECT amount, t . * FROM checking_transactions t",
			"SELECT `checking_transactions`.* FROM checking_transactions",
		} {
			if _, err := c.DryRunValidateSQL(t.Context(), sql); err == nil {
				t.Errorf("expected precheck rejection for %q", sql)
			}
		}
		if calls.Load() != 0 {
			t.Errorf("expected 0 HTTP calls on precheck rejection, got %d", calls.Load())
		}
		if err := precheckSQL("SELECT description AS changes FROM checking_transactions WHERE description = 'changes'"); err != nil {
			t.Errorf("unexpected precheck rejection for benign 'changes' identifier: %v", err)
		}
	})

	t.Run("rejects disallowed statement types, tables, views, graphs, routines, and byte counts", func(t *testing.T) {
		overCeiling := strconv.Itoa(MaxBytesBilled + 1)
		validTable := `[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"checking_transactions"}]`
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
			{"empty referencedTables", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[],"totalBytesProcessed":"0"}}}`},
			{"omitted referencedTables", `{"statistics":{"query":{"statementType":"SELECT","totalBytesProcessed":"0"}}}`},
			{"multiple referencedTables", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"checking_transactions"},{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"other"}],"totalBytesProcessed":"10"}}}`},
			{"cross-project table", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"other-proj","datasetId":"portfolio_copilot","tableId":"checking_transactions"}],"totalBytesProcessed":"10"}}}`},
			{"cross-dataset table", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"other_ds","tableId":"checking_transactions"}],"totalBytesProcessed":"10"}}}`},
			{"bigquery-public-data", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"bigquery-public-data","datasetId":"samples","tableId":"shakespeare"}],"totalBytesProcessed":"10"}}}`},
			{"INFORMATION_SCHEMA", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"INFORMATION_SCHEMA.TABLES"}],"totalBytesProcessed":"10"}}}`},
			{"wrong table in same dataset", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"other_table"}],"totalBytesProcessed":"10"}}}`},
			{"referenced routine", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"referencedRoutines":[{"projectId":"test-project","datasetId":"portfolio_copilot","routineId":"my_udf"}],"totalBytesProcessed":"10"}}}`},
			{"referenced logical view", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"referencedLogicalViews":[{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"v_txns"}],"totalBytesProcessed":"10"}}}`},
			{"referenced property graph", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"referencedPropertyGraphs":[{"projectId":"test-project","datasetId":"portfolio_copilot","propertyGraphId":"g"}],"totalBytesProcessed":"10"}}}`},
			{"mlStatistics populated", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"mlStatistics":{"modelType":"LINEAR_REGRESSION"},"totalBytesProcessed":"10"}}}`},
			{"genAiStats populated", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"genAiStats":{"numRows":1},"totalBytesProcessed":"10"}}}`},
			{"externalServiceCosts populated", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"externalServiceCosts":[{"externalService":"vertex"}],"totalBytesProcessed":"10"}}}`},
			{"missing rowLevelSecurityStatistics", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"totalBytesProcessed":"10"}}}`},
			{"rowLevelSecurityApplied false", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"totalBytesProcessed":"10"},"rowLevelSecurityStatistics":{"rowLevelSecurityApplied":false}}}`},
			{"exceeds MaxBytesBilled", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"totalBytesProcessed":"` + overCeiling + `"},"rowLevelSecurityStatistics":{"rowLevelSecurityApplied":true}}}`},
			{"negative bytes", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"totalBytesProcessed":"-1"},"rowLevelSecurityStatistics":{"rowLevelSecurityApplied":true}}}`},
			{"non-numeric bytes", `{"statistics":{"query":{"statementType":"SELECT","referencedTables":` + validTable + `,"totalBytesProcessed":"abc"},"rowLevelSecurityStatistics":{"rowLevelSecurityApplied":true}}}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(tc.body))
				})
				_, err := c.DryRunValidateSQL(t.Context(), "SELECT amount FROM checking_transactions")
				if err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
				if strings.Contains(err.Error(), "test-project") || strings.Contains(err.Error(), "portfolio_copilot") {
					t.Errorf("error leaked project or dataset identifier: %v", err)
				}
			})
		}
	})

	t.Run("sanitizes HTTP errors and collapses 4xx statuses during dryRun", func(t *testing.T) {
		var msgs []string
		for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound} {
			c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"status":"PERMISSION_DENIED","message":"echo sa-dryrun-token test-project.secret_ds"}}`))
			})
			_, err := c.DryRunValidateSQL(t.Context(), "SELECT amount FROM checking_transactions")
			if err == nil {
				t.Fatalf("status %d: expected error", status)
			}
			for _, secret := range []string{"sa-dryrun-token", "test-project", "secret_ds"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("status %d: error leaked %q: %v", status, secret, err)
				}
			}
			msgs = append(msgs, err.Error())
		}
		if msgs[0] != msgs[1] || msgs[1] != msgs[2] {
			t.Fatalf("expected uniform 4xx dryRun error message, got %v", msgs)
		}

		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		c.dryRunTokenSource = staticTokenSource{err: errors.New("adc failed detail")}
		_, err := c.DryRunValidateSQL(t.Context(), "SELECT amount FROM checking_transactions")
		if err == nil || strings.Contains(err.Error(), "adc failed detail") {
			t.Fatalf("expected sanitized token source error, got %v", err)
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

		res, err := c.executeUserQuery(t.Context(), "user-3lo-tok", UserQueryRequest{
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

		res, err := c.executeUserQuery(t.Context(), "user-tok", UserQueryRequest{SQL: "SELECT 9 AS x", Limit: 5})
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
		if _, err := c.executeUserQuery(ctx, "user-tok", UserQueryRequest{SQL: "SELECT 1", Limit: 5}); err == nil {
			t.Fatal("expected timeout error while polling")
		}
	})

	t.Run("stops polling at maxPollAttempts and pins initial jobID and location", func(t *testing.T) {
		var getCalls atomic.Int32
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				_, _ = w.Write([]byte(`{"jobComplete": false, "jobReference": {"jobId": "job-initial", "location": "US"}}`))
				return
			}
			getCalls.Add(1)
			if r.URL.Path != "/projects/test-project/queries/job-initial" || r.URL.Query().Get("location") != "US" {
				t.Errorf("poll drifted from pinned job ref: path=%s loc=%s", r.URL.Path, r.URL.Query().Get("location"))
			}
			_, _ = w.Write([]byte(`{"jobComplete": false, "jobReference": {"jobId": "job-other", "location": "EU"}}`))
		})
		c.maxPollAttempts = 3
		c.pollDelay = 0
		if _, err := c.executeUserQuery(t.Context(), "user-tok", UserQueryRequest{SQL: "SELECT 1", Limit: 5}); err == nil {
			t.Fatal("expected error after exceeding poll attempts")
		}
		if getCalls.Load() != 3 {
			t.Fatalf("getCalls = %d, want 3", getCalls.Load())
		}
	})

	t.Run("sanitizes raw BigQuery HTTP error messages on query execution", func(t *testing.T) {
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"status":"PERMISSION_DENIED","message":"Access Denied: Table test-project:portfolio_copilot.checking_transactions for alice@example.com"}}`))
		})
		_, err := c.executeUserQuery(t.Context(), "user-tok", UserQueryRequest{SQL: "SELECT 1", Limit: 5})
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("expected generic permission denied category, got %v", err)
		}
		for _, leaked := range []string{"test-project", "portfolio_copilot", "alice@example.com"} {
			if strings.Contains(err.Error(), leaked) {
				t.Errorf("query error leaked %q: %v", leaked, err)
			}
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
		res, err := c.executeUserQuery(t.Context(), "user-tok", UserQueryRequest{SQL: "SELECT id", Limit: 2})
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
		res, err := c.executeUserQuery(t.Context(), "user-tok", UserQueryRequest{SQL: "SELECT 1 WHERE FALSE"})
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
		_, err := c.executeUserQuery(t.Context(), "secret-user-token", UserQueryRequest{SQL: "SELECT 1"})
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
		if _, err := c.executeUserQuery(t.Context(), "   ", UserQueryRequest{SQL: "SELECT 1"}); err == nil {
			t.Error("expected error for blank bearer token")
		}
		if _, err := c.executeUserQuery(t.Context(), "tok", UserQueryRequest{SQL: "   "}); err == nil {
			t.Error("expected error for blank SQL")
		}
		if _, err := c.executeUserQuery(t.Context(), "tok", UserQueryRequest{SQL: "SELECT 1", Limit: -1}); err == nil {
			t.Error("expected error for negative limit")
		}
		if _, err := c.executeUserQuery(t.Context(), "tok", UserQueryRequest{SQL: "SELECT 1", Limit: 501}); err == nil {
			t.Error("expected error for limit > 500")
		}
	})

	t.Run("rejects invalid jobId formats during async polling", func(t *testing.T) {
		for _, badJobID := range []string{
			"",
			".",
			"..",
			"a/b",
			"job with space",
			"job.dot",
			"job;drop",
			strings.Repeat("j", 1025),
		} {
			var getCalls atomic.Int32
			c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					getCalls.Add(1)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jobComplete":  false,
					"jobReference": map[string]string{"jobId": badJobID, "location": "US"},
				})
			})
			if _, err := c.executeUserQuery(t.Context(), "user-tok", UserQueryRequest{SQL: "SELECT 1", Limit: 5}); err == nil {
				t.Errorf("expected error for invalid jobId %q", badJobID)
			}
			if getCalls.Load() != 0 {
				t.Errorf("expected 0 poll requests for invalid jobId %q, got %d", badJobID, getCalls.Load())
			}
		}
	})

	t.Run("rejects non-finite float64 cells and values", func(t *testing.T) {
		for _, raw := range []string{"NaN", "Infinity", "-Infinity", "1e309"} {
			if _, err := decodeBQCell("FLOAT64", json.RawMessage(`"`+raw+`"`)); err == nil {
				t.Errorf("expected decodeBQCell error for FLOAT64 %q", raw)
			}
			if _, err := decodeBQCell("FLOAT", json.RawMessage(`"`+raw+`"`)); err == nil {
				t.Errorf("expected decodeBQCell error for FLOAT %q", raw)
			}
		}
		for _, v := range []any{math.NaN(), math.Inf(1), math.Inf(-1), "NaN", "Infinity"} {
			if _, err := cellToFloat64(v); err == nil {
				t.Errorf("expected cellToFloat64 error for %v", v)
			}
		}
	})
}

func TestOBOClient_ValidateAndExecuteUserQuery(t *testing.T) {
	t.Run("runs dryRun before jobs.query and returns decoded result", func(t *testing.T) {
		var paths []string
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			if strings.HasSuffix(r.URL.Path, "/jobs") {
				_, _ = w.Write([]byte(`{
					"statistics": {
						"query": {
							"statementType": "SELECT",
							"referencedTables": [{"projectId":"test-project","datasetId":"portfolio_copilot","tableId":"checking_transactions"}]
						},
						"rowLevelSecurityStatistics": {"rowLevelSecurityApplied": true}
					}
				}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"jobComplete": true,
				"totalBytesProcessed": "256",
				"schema": {"fields": [{"name": "amount", "type": "FLOAT64"}]},
				"rows": [{"f": [{"v": "-12.5"}]}]
			}`))
		})
		res, err := c.ValidateAndExecuteUserQuery(t.Context(), "user-tok", UserQueryRequest{
			SQL:   "SELECT amount FROM checking_transactions LIMIT 1",
			Limit: 5,
		})
		if err != nil {
			t.Fatalf("ValidateAndExecuteUserQuery: %v", err)
		}
		if len(paths) != 2 || paths[0] != "/projects/test-project/jobs" || paths[1] != "/projects/test-project/queries" {
			t.Fatalf("request paths = %v, want [/projects/test-project/jobs /projects/test-project/queries]", paths)
		}
		if len(res.Rows) != 1 || res.Rows[0]["amount"] != -12.5 || res.BytesProcessed != 256 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("wraps dryRun errors in ErrSQLValidation without calling jobs.query", func(t *testing.T) {
		var queryCalls atomic.Int32
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/queries") {
				queryCalls.Add(1)
			}
			w.WriteHeader(http.StatusBadRequest)
		})
		_, err := c.ValidateAndExecuteUserQuery(t.Context(), "user-tok", UserQueryRequest{
			SQL: "SELECT amount FROM checking_transactions",
		})
		if !errors.Is(err, ErrSQLValidation) {
			t.Fatalf("expected ErrSQLValidation, got %v", err)
		}
		if queryCalls.Load() != 0 {
			t.Fatalf("expected 0 jobs.query calls, got %d", queryCalls.Load())
		}
	})

	t.Run("rejects query parameters on ad-hoc SQL without HTTP calls", func(t *testing.T) {
		var calls atomic.Int32
		c, _ := newTestOBOClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
		})
		_, err := c.ValidateAndExecuteUserQuery(t.Context(), "user-tok", UserQueryRequest{
			SQL:    "SELECT amount FROM checking_transactions",
			Params: []QueryParam{{Name: "x", Type: "STRING", Value: "v"}},
		})
		if !errors.Is(err, ErrSQLValidation) || calls.Load() != 0 {
			t.Fatalf("expected ErrSQLValidation with 0 calls, got err=%v calls=%d", err, calls.Load())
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
