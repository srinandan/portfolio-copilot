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
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"portfolio-copilot/pkg/bigquery"
	"portfolio-copilot/pkg/finance"
)

const (
	defaultSpendingSummaryLimit = 500
	defaultTransactionsLimit    = 100
	defaultSQLQueryLimit        = 100
	maxSpendingQueryLimit       = 500
	spendingDateLayout          = "2006-01-02"
)

func (s *Server) callSpendingTool(ctx context.Context, name string, rawArgs json.RawMessage) toolCallResult {
	switch name {
	case "get_spending_summary":
		return s.toolGetSpendingSummary(ctx, rawArgs)
	case "get_checking_transactions":
		return s.toolGetCheckingTransactions(ctx, rawArgs)
	case "calculate_spending_metrics":
		return s.toolCalculateSpendingMetrics(rawArgs)
	case "query_spending_sql":
		return s.toolQuerySpendingSQL(ctx, rawArgs)
	default:
		return errToolResult(fmt.Errorf("unknown tool %q", name))
	}
}

func (s *Server) requireSpendingService() error {
	if s.spendingService == nil {
		return fmt.Errorf("read-only BigQuery OBO spending service is not configured")
	}
	return nil
}

func requireVerifiedUserToken(ctx context.Context) (string, error) {
	if _, isHeadless := scopeClaimsFromContext(ctx); isHeadless {
		return "", fmt.Errorf("access denied: spending tools require an interactive 3LO user token")
	}
	token, ok := callerAccessTokenFromContext(ctx)
	if !ok {
		return "", fmt.Errorf("unauthorized: verified 3LO bearer token is required")
	}
	return token, nil
}

func parseLimit(raw *int, defaultVal int) (int, error) {
	if raw == nil {
		return defaultVal, nil
	}
	if *raw < 1 || *raw > maxSpendingQueryLimit {
		return 0, fmt.Errorf("limit must be between 1 and %d", maxSpendingQueryLimit)
	}
	return *raw, nil
}

func parseDateRange(rawStart, rawEnd string) (string, string, error) {
	start, err := parseISODate("start_date", rawStart)
	if err != nil {
		return "", "", err
	}
	end, err := parseISODate("end_date", rawEnd)
	if err != nil {
		return "", "", err
	}
	if start != "" && end != "" && start > end {
		return "", "", fmt.Errorf("start_date (%s) must not be after end_date (%s)", start, end)
	}
	return start, end, nil
}

func parseISODate(field, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := time.Parse(spendingDateLayout, trimmed)
	if err != nil || parsed.Format(spendingDateLayout) != trimmed {
		return "", fmt.Errorf("invalid %s %q: expected YYYY-MM-DD", field, raw)
	}
	return trimmed, nil
}

func (s *Server) toolGetSpendingSummary(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args struct {
		UserID    string   `json:"user_id"`
		CashUSD   *float64 `json:"cash_usd"`
		StartDate string   `json:"start_date"`
		EndDate   string   `json:"end_date"`
		Limit     *int     `json:"limit"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errToolResult(fmt.Errorf("invalid arguments: %w", err))
		}
	}
	if args.CashUSD != nil && (math.IsNaN(*args.CashUSD) || math.IsInf(*args.CashUSD, 0) || *args.CashUSD < 0) {
		return errToolResult(fmt.Errorf("cash_usd must be a finite non-negative number"))
	}
	startDate, endDate, err := parseDateRange(args.StartDate, args.EndDate)
	if err != nil {
		return errToolResult(err)
	}
	limit, err := parseLimit(args.Limit, defaultSpendingSummaryLimit)
	if err != nil {
		return errToolResult(err)
	}
	uid, err := resolveToolUserID(ctx, args.UserID)
	if err != nil {
		return errToolResult(err)
	}
	token, err := requireVerifiedUserToken(ctx)
	if err != nil {
		return errToolResult(err)
	}
	if err := s.requireSpendingService(); err != nil {
		return errToolResult(err)
	}

	txns, truncated, err := s.spendingService.QueryUserTransactionsOBO(ctx, token, uid, startDate, endDate, limit)
	if err != nil {
		return errToolResult(err)
	}

	rows := make([]finance.SpendingTransaction, 0, len(txns))
	for _, t := range txns {
		rows = append(rows, finance.SpendingTransaction{
			TransactionDate:    t.TransactionDate,
			Amount:             t.Amount,
			NormalizedCategory: t.NormalizedCategory,
		})
	}
	summary := finance.SummarizeSpending(rows, args.CashUSD)
	return okJSONResult(struct {
		UserID string `json:"user_id"`
		finance.SpendingSummary
		Truncated bool `json:"truncated"`
	}{
		UserID:          uid,
		SpendingSummary: summary,
		Truncated:       truncated,
	})
}

func (s *Server) toolGetCheckingTransactions(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args struct {
		UserID    string `json:"user_id"`
		StartDate string `json:"start_date"`
		EndDate   string `json:"end_date"`
		Limit     *int   `json:"limit"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errToolResult(fmt.Errorf("invalid arguments: %w", err))
		}
	}
	startDate, endDate, err := parseDateRange(args.StartDate, args.EndDate)
	if err != nil {
		return errToolResult(err)
	}
	limit, err := parseLimit(args.Limit, defaultTransactionsLimit)
	if err != nil {
		return errToolResult(err)
	}
	uid, err := resolveToolUserID(ctx, args.UserID)
	if err != nil {
		return errToolResult(err)
	}
	token, err := requireVerifiedUserToken(ctx)
	if err != nil {
		return errToolResult(err)
	}
	if err := s.requireSpendingService(); err != nil {
		return errToolResult(err)
	}

	txns, truncated, err := s.spendingService.QueryUserTransactionsOBO(ctx, token, uid, startDate, endDate, limit)
	if err != nil {
		return errToolResult(err)
	}
	if txns == nil {
		txns = []bigquery.Transaction{}
	}
	return okJSONResult(map[string]any{
		"user_id":      uid,
		"transactions": txns,
		"count":        len(txns),
		"truncated":    truncated,
	})
}

func (s *Server) toolCalculateSpendingMetrics(rawArgs json.RawMessage) toolCallResult {
	var args struct {
		TotalIncomeUSD         float64 `json:"total_income_usd"`
		TotalOutflowUSD        float64 `json:"total_outflow_usd"`
		CashUSD                float64 `json:"cash_usd"`
		AverageMonthlyExpenses float64 `json:"average_monthly_expenses_usd"`
		CurrentMonthSpend      float64 `json:"current_month_spend_usd"`
		Trailing3MoAvg         float64 `json:"trailing_3mo_avg_usd"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errToolResult(fmt.Errorf("invalid arguments: %w", err))
	}
	reserveMonths := finance.CalculateReserveMonths(args.CashUSD, args.AverageMonthlyExpenses)
	var reserveOut any = reserveMonths
	if args.AverageMonthlyExpenses <= 0 && args.CashUSD > 0 {
		reserveOut = nil // JSON does not encode +Inf
	}
	return okJSONResult(map[string]any{
		"savings_rate":   finance.CalculateSavingsRate(args.TotalIncomeUSD, args.TotalOutflowUSD),
		"reserve_months": reserveOut,
		"is_anomalous":   finance.IsAnomalous(args.CurrentMonthSpend, args.Trailing3MoAvg),
	})
}

func (s *Server) toolQuerySpendingSQL(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args struct {
		SQL   string `json:"sql"`
		Limit *int   `json:"limit"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errToolResult(fmt.Errorf("invalid arguments: %w", err))
	}
	sqlText := strings.TrimSpace(args.SQL)
	if sqlText == "" {
		return errToolResult(fmt.Errorf("sql is required"))
	}
	limit, err := parseLimit(args.Limit, defaultSQLQueryLimit)
	if err != nil {
		return errToolResult(err)
	}
	token, err := requireVerifiedUserToken(ctx)
	if err != nil {
		return errToolResult(err)
	}
	if err := s.requireSpendingService(); err != nil {
		return errToolResult(err)
	}

	if _, err := s.spendingService.DryRunValidateSQL(ctx, sqlText); err != nil {
		return errToolResult(fmt.Errorf("SQL validation failed: %w", err))
	}
	res, err := s.spendingService.ExecuteUserQuery(ctx, token, bigquery.UserQueryRequest{
		SQL:   sqlText,
		Limit: limit,
	})
	if err != nil {
		return errToolResult(err)
	}
	cols := res.Columns
	if cols == nil {
		cols = []string{}
	}
	rows := res.Rows
	if rows == nil {
		rows = []map[string]any{}
	}
	return okJSONResult(map[string]any{
		"columns":         cols,
		"rows":            rows,
		"row_count":       len(rows),
		"truncated":       res.Truncated,
		"bytes_processed": res.BytesProcessed,
	})
}

func buildSpendingToolDefinitions() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "get_spending_summary",
			Description: "Aggregate income, outflow, average monthly expenses, savings rate, category breakdown, and optional cash reserve months from the caller's checking_transactions (3LO OBO).",
			InputSchema: objSchema(map[string]any{
				"user_id":    strProp("Optional user identifier (must match verified caller)."),
				"cash_usd":   numProp("Optional available cash balance in USD to compute reserve_months."),
				"start_date": strProp("Optional inclusive start date (YYYY-MM-DD)."),
				"end_date":   strProp("Optional inclusive end date (YYYY-MM-DD)."),
				"limit":      intProp("Optional maximum transactions to inspect (1-500, default 500)."),
			}, nil),
		},
		{
			Name:        "get_checking_transactions",
			Description: "List raw checking_transactions rows for the authenticated caller ordered newest first (3LO OBO).",
			InputSchema: objSchema(map[string]any{
				"user_id":    strProp("Optional user identifier (must match verified caller)."),
				"start_date": strProp("Optional inclusive start date (YYYY-MM-DD)."),
				"end_date":   strProp("Optional inclusive end date (YYYY-MM-DD)."),
				"limit":      intProp("Optional maximum rows to return (1-500, default 100)."),
			}, nil),
		},
		{
			Name:        "calculate_spending_metrics",
			Description: "Compute deterministic savings rate, cash reserve months, and category spend anomaly check.",
			InputSchema: objSchema(map[string]any{
				"total_income_usd":             numProp("Total income over the period."),
				"total_outflow_usd":            numProp("Total spending outflow over the period."),
				"cash_usd":                     numProp("Available cash balance in USD."),
				"average_monthly_expenses_usd": numProp("Average monthly expenses in USD."),
				"current_month_spend_usd":      numProp("Current month category spend in USD."),
				"trailing_3mo_avg_usd":         numProp("Trailing 3-month average spend for that category."),
			}, nil),
		},
		{
			Name:        "query_spending_sql",
			Description: "Run a validated read-only GoogleSQL SELECT query against checking_transactions as the authenticated caller (3LO OBO, RLS-enforced, 10 MB scan cap, no DDL/DML or routines).",
			InputSchema: objSchema(map[string]any{
				"sql":   strProp("Single GoogleSQL SELECT statement referencing checking_transactions (no semicolons)."),
				"limit": intProp("Optional maximum rows to return (1-500, default 100)."),
			}, []string{"sql"}),
		},
	}
}
