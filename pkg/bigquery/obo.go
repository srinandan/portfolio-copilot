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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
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
	maxQueryResponseBytes = 4 << 20  // 4 MiB
	maxErrorResponseBytes = 16 << 10 // 16 KiB
	maxErrorMessageChars  = 512

	defaultOBOHTTPTimeout = 35 * time.Second
	defaultQueryTimeoutMs = 15000
	defaultJobTimeoutMs   = "30000"
	defaultPollDelay      = 10 * time.Millisecond
	isoDateLayout         = "2006-01-02"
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
	if proj == "" {
		return nil, fmt.Errorf("BigQuery projectID is required")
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
	}, nil
}

// DryRunValidateSQL executes a BigQuery dryRun jobs.insert call using the service
// account credential and fails closed unless the query is a single SELECT referencing
// only checking_transactions in the configured project/dataset, calls zero routines,
// and stays within MaxBytesBilled.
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
		span.RecordError(err)
		return DryRunResult{}, err
	}

	tok, err := c.dryRunTokenSource.Token()
	if err != nil {
		span.RecordError(err)
		return DryRunResult{}, fmt.Errorf("fetch service account token for dryRun: %w", err)
	}
	saToken := strings.TrimSpace(tok.AccessToken)
	if saToken == "" {
		return DryRunResult{}, fmt.Errorf("service account token for dryRun is empty")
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
		span.RecordError(err)
		return DryRunResult{}, err
	}

	qStats := parsed.Statistics.Query
	if qStats == nil {
		return DryRunResult{}, fmt.Errorf("dryRun response missing statistics.query")
	}
	if qStats.StatementType != "SELECT" {
		return DryRunResult{}, fmt.Errorf("disallowed SQL statementType %q: only SELECT is permitted", qStats.StatementType)
	}
	if len(qStats.ReferencedRoutines) > 0 {
		return DryRunResult{}, fmt.Errorf("disallowed SQL: routines/UDFs are not permitted (%d referenced)", len(qStats.ReferencedRoutines))
	}
	for _, ref := range qStats.ReferencedTables {
		if ref.ProjectID != c.projectID || ref.DatasetID != c.dataset || ref.TableID != allowedTransactionsTable {
			return DryRunResult{}, fmt.Errorf("disallowed table reference %s.%s.%s: only %s.%s.%s is permitted",
				ref.ProjectID, ref.DatasetID, ref.TableID, c.projectID, c.dataset, allowedTransactionsTable)
		}
	}

	bytesProcessed, err := strconv.ParseInt(strings.TrimSpace(qStats.TotalBytesProcessed), 10, 64)
	if err != nil {
		return DryRunResult{}, fmt.Errorf("invalid dryRun totalBytesProcessed %q", qStats.TotalBytesProcessed)
	}
	if bytesProcessed < 0 || bytesProcessed > MaxBytesBilled {
		return DryRunResult{}, fmt.Errorf("query bytes processed (%d) outside allowed ceiling (0..%d)", bytesProcessed, MaxBytesBilled)
	}

	span.SetAttributes(attribute.Int64("bytes_processed", bytesProcessed))
	return DryRunResult{
		StatementType:       qStats.StatementType,
		TotalBytesProcessed: bytesProcessed,
	}, nil
}

// ExecuteUserQuery runs req via BigQuery REST v2 jobs.query authenticated with the
// end user's 3LO bearer token, polling jobs.getQueryResults until jobComplete.
func (c *OBOClient) ExecuteUserQuery(ctx context.Context, userBearerToken string, req UserQueryRequest) (UserQueryResult, error) {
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

	endpoint := fmt.Sprintf("%s/projects/%s/queries", c.baseURL, url.PathEscape(c.projectID))
	var parsed queryAPIResponse
	if err := c.doJSON(ctx, "jobs.query", http.MethodPost, endpoint, token, payload, &parsed); err != nil {
		span.RecordError(err)
		return UserQueryResult{}, err
	}

	for !parsed.JobComplete {
		jobID := strings.TrimSpace(parsed.JobReference.JobID)
		if jobID == "" {
			return UserQueryResult{}, fmt.Errorf("BigQuery query incomplete and missing jobReference.jobId")
		}
		if err := sleepWithContext(ctx, c.pollDelay); err != nil {
			span.RecordError(err)
			return UserQueryResult{}, fmt.Errorf("waiting for BigQuery job completion: %w", err)
		}
		parsed, err = c.getQueryResults(ctx, token, jobID, strings.TrimSpace(parsed.JobReference.Location), maxResults)
		if err != nil {
			span.RecordError(err)
			return UserQueryResult{}, err
		}
	}

	result, err := decodeUserQueryResult(parsed, limit)
	if err != nil {
		span.RecordError(err)
		return UserQueryResult{}, err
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

	res, err := c.ExecuteUserQuery(ctx, userBearerToken, UserQueryRequest{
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
		return fmt.Errorf("BigQuery %s request failed: %w", op, sanitizeToken(err.Error(), bearerToken))
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return formatBigQueryHTTPError(op, resp.StatusCode, resp.Body, bearerToken)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxQueryResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read BigQuery %s response: %w", op, err)
	}
	if len(raw) > maxQueryResponseBytes {
		return fmt.Errorf("BigQuery %s response exceeded %d-byte limit", op, maxQueryResponseBytes)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode BigQuery %s response: %w", op, err)
	}
	return nil
}

func precheckSQL(sqlText string) error {
	if sqlText == "" {
		return fmt.Errorf("SQL query must not be empty")
	}
	if strings.Contains(sqlText, ";") {
		return fmt.Errorf("disallowed SQL: semicolons and multi-statement queries are not permitted")
	}
	if strings.Contains(strings.ToUpper(sqlText), "EXTERNAL_QUERY") {
		return fmt.Errorf("disallowed SQL: EXTERNAL_QUERY is not permitted")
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
		return strconv.ParseFloat(strVal, 64)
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
		return n, nil
	case int64:
		return float64(n), nil
	case string:
		if strings.TrimSpace(n) == "" {
			return 0, nil
		}
		return strconv.ParseFloat(strings.TrimSpace(n), 64)
	default:
		return 0, fmt.Errorf("unexpected amount type %T", v)
	}
}

func formatBigQueryHTTPError(op string, statusCode int, body io.Reader, bearerToken string) error {
	if statusCode >= http.StatusMultipleChoices && statusCode < http.StatusBadRequest {
		return fmt.Errorf("BigQuery %s refused redirect (HTTP %d)", op, statusCode)
	}
	data, _ := io.ReadAll(io.LimitReader(body, maxErrorResponseBytes))
	var apiErr struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &apiErr) == nil {
		msg := strings.TrimSpace(apiErr.Error.Message)
		status := strings.TrimSpace(apiErr.Error.Status)
		if bearerToken != "" && (strings.Contains(msg, bearerToken) || strings.Contains(status, bearerToken)) {
			return fmt.Errorf("BigQuery %s returned HTTP %d", op, statusCode)
		}
		if len(msg) > maxErrorMessageChars {
			msg = msg[:maxErrorMessageChars] + "..."
		}
		if status != "" && msg != "" {
			return fmt.Errorf("BigQuery %s returned HTTP %d (%s): %s", op, statusCode, status, msg)
		}
		if msg != "" {
			return fmt.Errorf("BigQuery %s returned HTTP %d: %s", op, statusCode, msg)
		}
	}
	return fmt.Errorf("BigQuery %s returned HTTP %d", op, statusCode)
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
			ReferencedRoutines  []json.RawMessage `json:"referencedRoutines"`
			TotalBytesProcessed string            `json:"totalBytesProcessed"`
		} `json:"query"`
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
