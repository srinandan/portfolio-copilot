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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const (
	defaultBigQueryBaseURL = "https://bigquery.googleapis.com/bigquery/v2"
	// bigQueryDryRunScope is requested only for the SA dryRun jobs.insert call.
	// The SA itself holds only minimal custom IAM roles (bigquery.jobs.create +
	// dataset metadata) and has no Row Access Policy on checking_transactions.
	bigQueryDryRunScope      = "https://www.googleapis.com/auth/bigquery"
	allowedTransactionsTable = "checking_transactions"

	maxOBOQueryLimit      = 500
	maxSQLBytes           = 4096    // 4 KiB
	maxQueryResponseBytes = 1 << 20 // 1 MiB
	maxErrorResponseBytes = 16 << 10

	defaultOBOHTTPTimeout  = 35 * time.Second
	defaultExecuteTimeout  = 40 * time.Second
	defaultQueryTimeoutMs  = 15000
	defaultJobTimeoutMs    = "30000"
	defaultPollDelay       = 250 * time.Millisecond
	maxPollDelay           = 2 * time.Second
	defaultMaxPollAttempts = 10
	isoDateLayout          = "2006-01-02"
)

type sqlDenyRule struct {
	pattern *regexp.Regexp
	label   string
}

var (
	// ErrSQLValidation marks errors returned when ad-hoc SQL fails precheck or
	// service-account dryRun validation before execution.
	ErrSQLValidation = errors.New("SQL validation failed")

	validJobIDRegex     = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	maxJobIDLength      = 1024
	blockCommentPattern = regexp.MustCompile(`(?s)/\*.*?\*/`)
	// disallowedSQLRules fail closed before calling BigQuery dryRun or jobs.query.
	// Wildcard projection blocks SELECT * / t.* while preserving COUNT(*) and arithmetic.
	disallowedSQLRules = []sqlDenyRule{
		{regexp.MustCompile(`(?i)\bINFORMATION_SCHEMA\b`), "INFORMATION_SCHEMA"},
		{regexp.MustCompile(`(?i)\bEXTERNAL_QUERY\b`), "EXTERNAL_QUERY"},
		{regexp.MustCompile(`(?i)\bEXTERNAL_OBJECT_TRANSFORM\b`), "EXTERNAL_OBJECT_TRANSFORM"},
		{regexp.MustCompile(`(?i)\bVECTOR_SEARCH\b`), "VECTOR_SEARCH"},
		{regexp.MustCompile(`(?i)\b(?:AI|ML)\s*\.`), "AI/ML functions"},
		{regexp.MustCompile(`(?i)\bWITH\s+RECURSIVE\b`), "WITH RECURSIVE"},
		{regexp.MustCompile(`(?i)\bGENERATE(?:_DATE|_TIMESTAMP)?_ARRAY\b`), "GENERATE_ARRAY"},
		{regexp.MustCompile(`(?i)\bREPEAT\s*\(`), "REPEAT"},
		{regexp.MustCompile(`(?i)\bCROSS\s+JOIN\b`), "CROSS JOIN"},
		{regexp.MustCompile(`(?i)\bSYSTEM_TIME\b`), "time-travel clauses"},
		{regexp.MustCompile(`(?i)\bAPPENDS\s*\(`), "APPENDS"},
		{regexp.MustCompile(`(?i)\bCHANGES\s*\(`), "CHANGES"},
		{regexp.MustCompile(`(?i)\b(?:user_id|user_email|raw_category)\b`), "restricted columns"},
		{regexp.MustCompile("(?i)(?:\\bSELECT\\s+(?:ALL\\s+|DISTINCT\\s+)?|,\\s*)(?:(?:`[^`]+`|[A-Za-z0-9_]+)\\s*\\.\\s*)*\\*"), "wildcard column selection"},
	}
)

// Transaction is a single row returned from checking_transactions for an end user.
type Transaction struct {
	TransactionDate    string  `json:"transaction_date"`
	Amount             float64 `json:"amount"`
	Description        string  `json:"description"`
	NormalizedCategory string  `json:"normalized_category"`
}

// DryRunResult summarizes a validated BigQuery dryRun job.
type DryRunResult struct {
	StatementType       string `json:"statement_type"`
	TotalBytesProcessed int64  `json:"total_bytes_processed"`
}

// QueryParam is a named scalar BigQuery query parameter.
type QueryParam struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

// UserQueryRequest configures an on-behalf-of BigQuery jobs.query request.
type UserQueryRequest struct {
	SQL    string       `json:"sql"`
	Params []QueryParam `json:"params,omitempty"`
	Limit  int          `json:"limit,omitempty"`
}

// UserQueryResult holds decoded rows from a user-scoped BigQuery query.
type UserQueryResult struct {
	Columns        []string         `json:"columns"`
	Rows           []map[string]any `json:"rows"`
	Truncated      bool             `json:"truncated"`
	BytesProcessed int64            `json:"bytes_processed"`
}

// OBOClient implements the two-step BigQuery REST v2 flow for the spending MCP server:
//  1. Service-account dryRun validation via jobs.insert (to inspect statementType,
//     referencedTables, referencedRoutines, and totalBytesProcessed before execution).
//  2. User 3LO execution via jobs.query (which accepts bigquery.readonly and enforces
//     BigQuery Row Access Policies against SESSION_USER()), polling jobs.getQueryResults
//     when jobComplete is false.
type OBOClient struct {
	projectID         string
	dataset           string
	baseURL           string
	httpClient        *http.Client
	dryRunTokenSource oauth2.TokenSource
	pollDelay         time.Duration
	maxPollAttempts   int
}

// NewOBOClient creates an OBOClient backed by Application Default Credentials
// for SA dryRun calls and the standard BigQuery REST v2 endpoint.
func NewOBOClient(ctx context.Context, projectID, dataset string) (*OBOClient, error) {
	ts, err := google.DefaultTokenSource(ctx, bigQueryDryRunScope)
	if err != nil {
		return nil, fmt.Errorf("obtain ADC token source for BigQuery dryRun: %w", err)
	}
	return newOBOClient(projectID, dataset, defaultBigQueryBaseURL, nil, ts)
}

func newOBOClient(projectID, dataset, baseURL string, httpClient *http.Client, dryRunTS oauth2.TokenSource) (*OBOClient, error) {
	proj := strings.TrimSpace(projectID)
	if err := ValidateProjectID(proj); err != nil {
		return nil, err
	}
	ds := strings.TrimSpace(dataset)
	if ds == "" {
		ds = DefaultDataset
	}
	if err := ValidateDataset(ds); err != nil {
		return nil, err
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultBigQueryBaseURL
	}

	var client http.Client
	if httpClient != nil {
		client = *httpClient
	}
	if client.Timeout <= 0 {
		client.Timeout = defaultOBOHTTPTimeout
	}
	if client.Transport == nil {
		client.Transport = otelhttp.NewTransport(http.DefaultTransport)
	}
	// Never follow redirects so SA and user 3LO bearer tokens cannot leak to another host.
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	return &OBOClient{
		projectID:         proj,
		dataset:           ds,
		baseURL:           base,
		httpClient:        &client,
		dryRunTokenSource: dryRunTS,
		pollDelay:         defaultPollDelay,
		maxPollAttempts:   defaultMaxPollAttempts,
	}, nil
}

// DryRunValidateSQL executes a BigQuery dryRun jobs.insert call using the service
// account credential and fails closed unless the query is a single SELECT referencing
// only checking_transactions in the configured project/dataset, calls zero routines,
// has row-level security applied, and (when reported) stays within MaxBytesBilled.
// BigQuery omits totalBytesProcessed on RLS-protected dryRun jobs to avoid leaking
// row-count side channels; execution still enforces maximumBytesBilled.
func (c *OBOClient) DryRunValidateSQL(ctx context.Context, rawSQL string) (DryRunResult, error) {
	ctx, span := tracer.Start(ctx, "bigquery.DryRunValidateSQL", trace.WithAttributes(
		attribute.String("dataset", c.datasetName()),
	))
	defer span.End()

	if c == nil || c.dryRunTokenSource == nil {
		return DryRunResult{}, fmt.Errorf("BigQuery OBO client is not configured for dryRun")
	}
	sqlText := strings.TrimSpace(rawSQL)
	if err := precheckSQL(sqlText); err != nil {
		recordSpanError(span, "precheck_rejected", 0)
		return DryRunResult{}, err
	}

	tok, err := c.dryRunTokenSource.Token()
	if err != nil {
		slog.WarnContext(ctx, "failed to obtain service account token for BigQuery dryRun", "error", err)
		recordSpanError(span, "sa_token_error", 0)
		return DryRunResult{}, fmt.Errorf("service account credentials unavailable for dryRun")
	}
	saToken := strings.TrimSpace(tok.AccessToken)
	if saToken == "" {
		recordSpanError(span, "sa_token_empty", 0)
		return DryRunResult{}, fmt.Errorf("service account credentials unavailable for dryRun")
	}

	payload := map[string]any{
		"configuration": map[string]any{
			"dryRun": true,
			"query": map[string]any{
				"query":        sqlText,
				"useLegacySql": false,
				"defaultDataset": map[string]string{
					"projectId": c.projectID,
					"datasetId": c.dataset,
				},
				"createSession": false,
			},
		},
	}

	endpoint := fmt.Sprintf("%s/projects/%s/jobs", c.baseURL, url.PathEscape(c.projectID))
	var parsed dryRunJobResponse
	if err := c.doJSON(ctx, "dryRun", http.MethodPost, endpoint, saToken, payload, &parsed); err != nil {
		return DryRunResult{}, classifyDryRunError(span, err)
	}

	qStats := parsed.Statistics.Query
	if qStats == nil {
		recordSpanError(span, "missing_query_stats", 0)
		return DryRunResult{}, fmt.Errorf("dryRun response missing statistics.query")
	}
	if qStats.StatementType != "SELECT" {
		recordSpanError(span, "disallowed_statement_type", 0)
		return DryRunResult{}, fmt.Errorf("disallowed SQL statementType %q: only SELECT is permitted", qStats.StatementType)
	}
	if len(qStats.ReferencedRoutines) > 0 {
		recordSpanError(span, "disallowed_routine", 0)
		return DryRunResult{}, fmt.Errorf("disallowed SQL: routines/UDFs are not permitted (%d referenced)", len(qStats.ReferencedRoutines))
	}
	if len(qStats.ReferencedLogicalViews) > 0 {
		recordSpanError(span, "disallowed_view", 0)
		return DryRunResult{}, fmt.Errorf("disallowed SQL: views are not permitted")
	}
	if len(qStats.ReferencedPropertyGraphs) > 0 {
		recordSpanError(span, "disallowed_property_graph", 0)
		return DryRunResult{}, fmt.Errorf("disallowed SQL: property graphs are not permitted")
	}
	if hasJSONValue(qStats.MlStatistics) || hasJSONValue(qStats.GenAiStats) || len(qStats.ExternalServiceCosts) > 0 {
		recordSpanError(span, "disallowed_external_service", 0)
		return DryRunResult{}, fmt.Errorf("disallowed SQL: external or ML/AI services are not permitted")
	}
	if len(qStats.ReferencedTables) != 1 {
		recordSpanError(span, "disallowed_table_count", 0)
		return DryRunResult{}, fmt.Errorf("disallowed SQL: query must reference only %s", allowedTransactionsTable)
	}
	ref := qStats.ReferencedTables[0]
	if ref.ProjectID != c.projectID || ref.DatasetID != c.dataset || ref.TableID != allowedTransactionsTable {
		recordSpanError(span, "disallowed_table_reference", 0)
		return DryRunResult{}, fmt.Errorf("disallowed table reference: only %s is permitted", allowedTransactionsTable)
	}

	if parsed.Statistics.RowLevelSecurityStatistics == nil || !parsed.Statistics.RowLevelSecurityStatistics.RowLevelSecurityApplied {
		recordSpanError(span, "rls_not_applied", 0)
		return DryRunResult{}, fmt.Errorf("disallowed SQL: row-level security is not applied")
	}

	var bytesProcessed int64
	if rawBytes := strings.TrimSpace(qStats.TotalBytesProcessed); rawBytes != "" {
		n, parseErr := strconv.ParseInt(rawBytes, 10, 64)
		if parseErr != nil {
			recordSpanError(span, "invalid_bytes_processed", 0)
			return DryRunResult{}, fmt.Errorf("invalid dryRun totalBytesProcessed")
		}
		if n < 0 || n > MaxBytesBilled {
			recordSpanError(span, "bytes_limit_exceeded", 0)
			return DryRunResult{}, fmt.Errorf("query bytes processed (%d) outside allowed ceiling (0..%d)", n, MaxBytesBilled)
		}
		bytesProcessed = n
	}

	span.SetAttributes(attribute.Int64("bytes_processed", bytesProcessed))
	return DryRunResult{
		StatementType:       qStats.StatementType,
		TotalBytesProcessed: bytesProcessed,
	}, nil
}

// ValidateAndExecuteUserQuery runs service-account dryRun validation before
// executing req via BigQuery REST v2 jobs.query with the end user's 3LO bearer
// token. External callers must use this entry point (or QueryUserTransactionsOBO
// for fixed queries) so ad-hoc SQL cannot bypass DryRunValidateSQL.
func (c *OBOClient) ValidateAndExecuteUserQuery(ctx context.Context, userBearerToken string, req UserQueryRequest) (UserQueryResult, error) {
	if len(req.Params) > 0 {
		return UserQueryResult{}, fmt.Errorf("%w: query parameters are not permitted for ad-hoc SQL", ErrSQLValidation)
	}
	if _, err := c.DryRunValidateSQL(ctx, req.SQL); err != nil {
		return UserQueryResult{}, fmt.Errorf("%w: %w", ErrSQLValidation, err)
	}
	return c.executeUserQuery(ctx, userBearerToken, req)
}

func (c *OBOClient) executeUserQuery(ctx context.Context, userBearerToken string, req UserQueryRequest) (UserQueryResult, error) {
	ctx, span := tracer.Start(ctx, "bigquery.ExecuteUserQuery", trace.WithAttributes(
		attribute.String("dataset", c.datasetName()),
	))
	defer span.End()

	if c == nil || c.httpClient == nil {
		return UserQueryResult{}, fmt.Errorf("BigQuery OBO client is not initialized")
	}
	token := strings.TrimSpace(userBearerToken)
	if token == "" {
		return UserQueryResult{}, fmt.Errorf("user bearer token is required")
	}
	sqlText := strings.TrimSpace(req.SQL)
	if sqlText == "" {
		return UserQueryResult{}, fmt.Errorf("SQL query is required")
	}

	limit := req.Limit
	if limit == 0 {
		limit = DefaultQueryLimit
	}
	if limit < 1 || limit > maxOBOQueryLimit {
		return UserQueryResult{}, fmt.Errorf("query limit must be between 1 and %d", maxOBOQueryLimit)
	}
	maxResults := limit + 1

	queryParams, err := encodeQueryParameters(req.Params)
	if err != nil {
		return UserQueryResult{}, err
	}

	payload := map[string]any{
		"query":        sqlText,
		"useLegacySql": false,
		"defaultDataset": map[string]string{
			"projectId": c.projectID,
			"datasetId": c.dataset,
		},
		"maximumBytesBilled": strconv.FormatInt(MaxBytesBilled, 10),
		"maxResults":         maxResults,
		"timeoutMs":          defaultQueryTimeoutMs,
		"jobTimeoutMs":       defaultJobTimeoutMs,
		"createSession":      false,
		"labels": map[string]string{
			"app":   "portfolio-copilot",
			"appid": "portfolio-copilot",
		},
	}
	if len(queryParams) > 0 {
		payload["parameterMode"] = "NAMED"
		payload["queryParameters"] = queryParams
	}

	ctx, cancel := context.WithTimeout(ctx, defaultExecuteTimeout)
	defer cancel()

	endpoint := fmt.Sprintf("%s/projects/%s/queries", c.baseURL, url.PathEscape(c.projectID))
	var parsed queryAPIResponse
	if err := c.doJSON(ctx, "jobs.query", http.MethodPost, endpoint, token, payload, &parsed); err != nil {
		return UserQueryResult{}, classifyQueryError(span, err)
	}

	if !parsed.JobComplete {
		jobID := strings.TrimSpace(parsed.JobReference.JobID)
		if len(jobID) > maxJobIDLength || !validJobIDRegex.MatchString(jobID) {
			recordSpanError(span, "missing_job_id", 0)
			return UserQueryResult{}, fmt.Errorf("BigQuery query incomplete and missing valid jobReference.jobId")
		}
		location := strings.TrimSpace(parsed.JobReference.Location)
		delay := c.pollDelay
		maxAttempts := c.maxPollAttempts
		if maxAttempts <= 0 {
			maxAttempts = defaultMaxPollAttempts
		}
		for attempt := 0; !parsed.JobComplete; attempt++ {
			if attempt >= maxAttempts {
				recordSpanError(span, "poll_limit_exceeded", 0)
				return UserQueryResult{}, fmt.Errorf("BigQuery query did not complete within %d poll attempts", maxAttempts)
			}
			if err := sleepWithContext(ctx, delay); err != nil {
				recordSpanError(span, "poll_timeout", 0)
				return UserQueryResult{}, fmt.Errorf("BigQuery query timed out waiting for results")
			}
			if delay > 0 {
				delay = min(delay*2, maxPollDelay)
			}
			parsed, err = c.getQueryResults(ctx, token, jobID, location, maxResults)
			if err != nil {
				return UserQueryResult{}, classifyQueryError(span, err)
			}
		}
	}

	result, err := decodeUserQueryResult(parsed, limit)
	if err != nil {
		slog.WarnContext(ctx, "failed to decode BigQuery query response", "error", err)
		recordSpanError(span, "decode_error", 0)
		return UserQueryResult{}, fmt.Errorf("BigQuery query response could not be decoded")
	}
	span.SetAttributes(
		attribute.Int("row_count", len(result.Rows)),
		attribute.Bool("truncated", result.Truncated),
		attribute.Int64("bytes_processed", result.BytesProcessed),
	)
	return result, nil
}

// QueryUserTransactionsOBO runs the fixed parameterized checking_transactions query
// under the caller's 3LO bearer token with optional inclusive YYYY-MM-DD date bounds.
func (c *OBOClient) QueryUserTransactionsOBO(ctx context.Context, userBearerToken, userID, startDate, endDate string, limit int) ([]Transaction, bool, error) {
	if err := ValidateUserID(userID); err != nil {
		return nil, false, err
	}
	start, err := parseOptionalISODate("start_date", startDate)
	if err != nil {
		return nil, false, err
	}
	end, err := parseOptionalISODate("end_date", endDate)
	if err != nil {
		return nil, false, err
	}
	if start != "" && end != "" && start > end {
		return nil, false, fmt.Errorf("start_date (%s) must not be after end_date (%s)", start, end)
	}

	var sb strings.Builder
	sb.WriteString("SELECT transaction_date, amount, description, normalized_category FROM checking_transactions WHERE user_id = @user_id")
	params := []QueryParam{{Name: "user_id", Type: "STRING", Value: strings.TrimSpace(userID)}}
	if start != "" {
		sb.WriteString(" AND transaction_date >= @start_date")
		params = append(params, QueryParam{Name: "start_date", Type: "DATE", Value: start})
	}
	if end != "" {
		sb.WriteString(" AND transaction_date <= @end_date")
		params = append(params, QueryParam{Name: "end_date", Type: "DATE", Value: end})
	}
	sb.WriteString(" ORDER BY transaction_date DESC")

	res, err := c.executeUserQuery(ctx, userBearerToken, UserQueryRequest{
		SQL:    sb.String(),
		Params: params,
		Limit:  limit,
	})
	if err != nil {
		return nil, false, err
	}

	txns := make([]Transaction, 0, len(res.Rows))
	for _, row := range res.Rows {
		amt, err := cellToFloat64(row["amount"])
		if err != nil {
			return nil, false, fmt.Errorf("decode transaction amount: %w", err)
		}
		txns = append(txns, Transaction{
			TransactionDate:    cellToString(row["transaction_date"]),
			Amount:             amt,
			Description:        cellToString(row["description"]),
			NormalizedCategory: cellToString(row["normalized_category"]),
		})
	}
	return txns, res.Truncated, nil
}

func (c *OBOClient) datasetName() string {
	if c == nil {
		return ""
	}
	return c.dataset
}

func (c *OBOClient) getQueryResults(ctx context.Context, token, jobID, location string, maxResults int) (queryAPIResponse, error) {
	q := url.Values{}
	q.Set("maxResults", strconv.Itoa(maxResults))
	q.Set("timeoutMs", strconv.Itoa(defaultQueryTimeoutMs))
	if location != "" {
		q.Set("location", location)
	}
	endpoint := fmt.Sprintf("%s/projects/%s/queries/%s?%s",
		c.baseURL, url.PathEscape(c.projectID), url.PathEscape(jobID), q.Encode())
	var parsed queryAPIResponse
	if err := c.doJSON(ctx, "jobs.getQueryResults", http.MethodGet, endpoint, token, nil, &parsed); err != nil {
		return queryAPIResponse{}, err
	}
	return parsed, nil
}

func (c *OBOClient) doJSON(ctx context.Context, op, method, endpoint, bearerToken string, body any, out any) error {
	var reqBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal BigQuery %s request: %w", op, err)
		}
		reqBody = bytes.NewReader(encoded)
	}

	//nolint:gosec // G704: endpoint is constructed from the server-configured BigQuery baseURL and path-escaped IDs.
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reqBody)
	if err != nil {
		return fmt.Errorf("build BigQuery %s request: %w", op, err)
	}
	req.Header.Set("Authorization", "Bearer "+bearerToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	//nolint:gosec // G704: request targets the server-configured BigQuery REST endpoint; redirects are disabled.
	resp, err := c.httpClient.Do(req)
	if err != nil {
		slog.WarnContext(ctx, "BigQuery HTTP request failed", "op", op, "error", sanitizeToken(err.Error(), bearerToken))
		return &bqRequestError{op: op, kind: "transport"}
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return readBigQueryHTTPError(ctx, op, resp.StatusCode, resp.Body)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxQueryResponseBytes+1))
	if err != nil {
		slog.WarnContext(ctx, "failed to read BigQuery response", "op", op, "error", sanitizeToken(err.Error(), bearerToken))
		return &bqRequestError{op: op, kind: "read"}
	}
	if len(raw) > maxQueryResponseBytes {
		return &bqRequestError{op: op, kind: "response_too_large"}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		slog.WarnContext(ctx, "failed to decode BigQuery JSON", "op", op, "error", sanitizeToken(err.Error(), bearerToken))
		return &bqRequestError{op: op, kind: "decode"}
	}
	return nil
}

func precheckSQL(sqlText string) error {
	if sqlText == "" {
		return fmt.Errorf("SQL query must not be empty")
	}
	if len(sqlText) > maxSQLBytes {
		return fmt.Errorf("SQL query exceeds %d-byte limit", maxSQLBytes)
	}
	if strings.Contains(sqlText, ";") {
		return fmt.Errorf("disallowed SQL: semicolons and multi-statement queries are not permitted")
	}
	normalized := blockCommentPattern.ReplaceAllString(sqlText, " ")
	for _, rule := range disallowedSQLRules {
		if rule.pattern.MatchString(normalized) {
			return fmt.Errorf("disallowed SQL: %s are not permitted", rule.label)
		}
	}
	return nil
}

func encodeQueryParameters(params []QueryParam) ([]map[string]any, error) {
	if len(params) == 0 {
		return nil, nil
	}
	out := make([]map[string]any, 0, len(params))
	for _, p := range params {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			return nil, fmt.Errorf("query parameter name must not be empty")
		}
		typ := strings.ToUpper(strings.TrimSpace(p.Type))
		if typ == "" {
			typ = "STRING"
		}
		switch typ {
		case "STRING", "DATE", "INT64", "FLOAT64", "BOOL":
		default:
			return nil, fmt.Errorf("unsupported scalar query parameter type %q", p.Type)
		}
		out = append(out, map[string]any{
			"name":           name,
			"parameterType":  map[string]string{"type": typ},
			"parameterValue": map[string]string{"value": p.Value},
		})
	}
	return out, nil
}

func parseOptionalISODate(field, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := time.Parse(isoDateLayout, trimmed)
	if err != nil || parsed.Format(isoDateLayout) != trimmed {
		return "", fmt.Errorf("invalid %s %q: expected YYYY-MM-DD", field, raw)
	}
	return trimmed, nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func decodeUserQueryResult(resp queryAPIResponse, limit int) (UserQueryResult, error) {
	fields := resp.Schema.Fields
	cols := make([]string, len(fields))
	for i, f := range fields {
		cols[i] = f.Name
	}

	rawRows := resp.Rows
	truncated := strings.TrimSpace(resp.PageToken) != ""
	if len(rawRows) > limit {
		truncated = true
		rawRows = rawRows[:limit]
	}

	rows := make([]map[string]any, 0, len(rawRows))
	for rowIdx, rawRow := range rawRows {
		if len(rawRow.F) != len(fields) {
			return UserQueryResult{}, fmt.Errorf("BigQuery row %d has %d columns, want %d", rowIdx, len(rawRow.F), len(fields))
		}
		record := make(map[string]any, len(fields))
		for colIdx, field := range fields {
			val, err := decodeBQCell(field.Type, rawRow.F[colIdx].V)
			if err != nil {
				return UserQueryResult{}, fmt.Errorf("decode column %q (%s) in row %d: %w", field.Name, field.Type, rowIdx, err)
			}
			record[field.Name] = val
		}
		rows = append(rows, record)
	}

	var bytesProcessed int64
	if rawBytes := strings.TrimSpace(resp.TotalBytesProcessed); rawBytes != "" {
		n, err := strconv.ParseInt(rawBytes, 10, 64)
		if err != nil {
			return UserQueryResult{}, fmt.Errorf("invalid totalBytesProcessed %q", resp.TotalBytesProcessed)
		}
		bytesProcessed = n
	}

	return UserQueryResult{
		Columns:        cols,
		Rows:           rows,
		Truncated:      truncated,
		BytesProcessed: bytesProcessed,
	}, nil
}

func decodeBQCell(fieldType string, raw json.RawMessage) (any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}

	var strVal string
	if err := json.Unmarshal(trimmed, &strVal); err != nil {
		// BigQuery REST v2 encodes scalars as JSON strings; fall back to raw JSON value
		// for nested structures or unquoted primitives.
		var generic any
		if uErr := json.Unmarshal(trimmed, &generic); uErr != nil {
			return nil, uErr
		}
		return generic, nil
	}

	switch strings.ToUpper(strings.TrimSpace(fieldType)) {
	case "INTEGER", "INT64":
		return strconv.ParseInt(strVal, 10, 64)
	case "FLOAT", "FLOAT64":
		return parseFiniteFloat64(strVal)
	case "BOOLEAN", "BOOL":
		return strconv.ParseBool(strings.ToLower(strVal))
	default:
		return strVal, nil
	}
}

func cellToString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func cellToFloat64(v any) (float64, error) {
	switch n := v.(type) {
	case nil:
		return 0, nil
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, fmt.Errorf("non-finite float64 value")
		}
		return n, nil
	case int64:
		return float64(n), nil
	case string:
		if strings.TrimSpace(n) == "" {
			return 0, nil
		}
		return parseFiniteFloat64(strings.TrimSpace(n))
	default:
		return 0, fmt.Errorf("unexpected amount type %T", v)
	}
}

func parseFiniteFloat64(raw string) (float64, error) {
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("non-finite float64 value %q", raw)
	}
	return f, nil
}

type bqRequestError struct {
	op         string
	statusCode int
	apiStatus  string
	kind       string
}

func (e *bqRequestError) Error() string {
	return fmt.Sprintf("BigQuery %s failed (%s)", e.op, e.kind)
}

func readBigQueryHTTPError(ctx context.Context, op string, statusCode int, body io.Reader) error {
	if statusCode >= http.StatusMultipleChoices && statusCode < http.StatusBadRequest {
		slog.WarnContext(ctx, "BigQuery HTTP redirect refused", "op", op, "status_code", statusCode)
		return &bqRequestError{op: op, statusCode: statusCode, kind: "redirect"}
	}
	data, _ := io.ReadAll(io.LimitReader(body, maxErrorResponseBytes))
	var apiErr struct {
		Error struct {
			Status string `json:"status"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &apiErr)
	apiStatus := strings.TrimSpace(apiErr.Error.Status)
	// Omit raw BigQuery error messages from logs and callers so bearer tokens,
	// caller emails, SQL literals, and SA-probed metadata are never echoed.
	slog.WarnContext(ctx, "BigQuery HTTP error", "op", op, "status_code", statusCode, "api_status", apiStatus)
	return &bqRequestError{op: op, statusCode: statusCode, apiStatus: apiStatus, kind: "http"}
}

func classifyDryRunError(span trace.Span, err error) error {
	var reqErr *bqRequestError
	if !errors.As(err, &reqErr) {
		recordSpanError(span, "dryrun_error", 0)
		return fmt.Errorf("BigQuery dryRun validation failed")
	}
	recordSpanError(span, "dryrun_"+reqErr.kind, reqErr.statusCode)
	switch reqErr.kind {
	case "redirect":
		return fmt.Errorf("BigQuery dryRun refused redirect")
	case "response_too_large":
		return fmt.Errorf("BigQuery dryRun response exceeded %d-byte limit", maxQueryResponseBytes)
	case "http":
		// Collapse 4xx statuses so callers cannot probe table or column existence
		// under the service account's dryRun identity.
		if reqErr.statusCode >= http.StatusBadRequest && reqErr.statusCode < http.StatusInternalServerError && reqErr.statusCode != http.StatusTooManyRequests {
			return fmt.Errorf("BigQuery dryRun validation failed: invalid or disallowed query")
		}
		return fmt.Errorf("BigQuery dryRun validation failed: service error")
	default:
		return fmt.Errorf("BigQuery dryRun validation failed: service error")
	}
}

func classifyQueryError(span trace.Span, err error) error {
	var reqErr *bqRequestError
	if !errors.As(err, &reqErr) {
		recordSpanError(span, "query_error", 0)
		return fmt.Errorf("BigQuery query failed")
	}
	recordSpanError(span, "query_"+reqErr.kind, reqErr.statusCode)
	switch reqErr.kind {
	case "redirect":
		return fmt.Errorf("BigQuery query refused redirect")
	case "response_too_large":
		return fmt.Errorf("BigQuery query response exceeded %d-byte limit", maxQueryResponseBytes)
	case "http":
		switch reqErr.statusCode {
		case http.StatusBadRequest:
			return fmt.Errorf("BigQuery query failed: invalid or limit-exceeded query")
		case http.StatusUnauthorized:
			return fmt.Errorf("BigQuery query failed: authentication required")
		case http.StatusForbidden:
			return fmt.Errorf("BigQuery query failed: permission denied")
		case http.StatusNotFound:
			return fmt.Errorf("BigQuery query failed: resource not found")
		case http.StatusRequestTimeout, http.StatusGatewayTimeout:
			return fmt.Errorf("BigQuery query failed: timed out")
		case http.StatusTooManyRequests:
			return fmt.Errorf("BigQuery query failed: rate limit exceeded")
		default:
			return fmt.Errorf("BigQuery query failed: service error")
		}
	default:
		return fmt.Errorf("BigQuery query failed: service error")
	}
}

func recordSpanError(span trace.Span, category string, statusCode int) {
	span.SetStatus(codes.Error, category)
	span.SetAttributes(attribute.String("error.type", category))
	if statusCode > 0 {
		span.SetAttributes(attribute.Int("http.response.status_code", statusCode))
	}
}

func hasJSONValue(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte("{}")) && !bytes.Equal(trimmed, []byte("[]"))
}

func sanitizeToken(msg, token string) error {
	if token != "" && strings.Contains(msg, token) {
		return fmt.Errorf("%s", strings.ReplaceAll(msg, token, "[REDACTED]"))
	}
	return fmt.Errorf("%s", msg)
}

type dryRunJobResponse struct {
	Statistics struct {
		Query *struct {
			StatementType    string `json:"statementType"`
			ReferencedTables []struct {
				ProjectID string `json:"projectId"`
				DatasetID string `json:"datasetId"`
				TableID   string `json:"tableId"`
			} `json:"referencedTables"`
			ReferencedRoutines       []json.RawMessage `json:"referencedRoutines"`
			ReferencedLogicalViews   []json.RawMessage `json:"referencedLogicalViews"`
			ReferencedPropertyGraphs []json.RawMessage `json:"referencedPropertyGraphs"`
			MlStatistics             json.RawMessage   `json:"mlStatistics"`
			GenAiStats               json.RawMessage   `json:"genAiStats"`
			ExternalServiceCosts     []json.RawMessage `json:"externalServiceCosts"`
			TotalBytesProcessed      string            `json:"totalBytesProcessed"`
		} `json:"query"`
		RowLevelSecurityStatistics *struct {
			RowLevelSecurityApplied bool `json:"rowLevelSecurityApplied"`
		} `json:"rowLevelSecurityStatistics"`
	} `json:"statistics"`
}

type queryAPIResponse struct {
	JobComplete  bool `json:"jobComplete"`
	JobReference struct {
		JobID    string `json:"jobId"`
		Location string `json:"location"`
	} `json:"jobReference"`
	Schema struct {
		Fields []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"fields"`
	} `json:"schema"`
	Rows []struct {
		F []struct {
			V json.RawMessage `json:"v"`
		} `json:"f"`
	} `json:"rows"`
	TotalBytesProcessed string `json:"totalBytesProcessed"`
	PageToken           string `json:"pageToken"`
}
