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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"cloud.google.com/go/bigquery"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/api/iterator"
)

// tracer emits a child span for each analytics query so BigQuery reads nest
// under the incoming request's server span in Cloud Trace.
var tracer = otel.Tracer("portfolio-copilot/pkg/bigquery")

// TransactionRecord represents a single row in a transactions table (e.g. checking_transactions).
type TransactionRecord struct {
	UserID             string  `bigquery:"user_id" json:"user_id"`
	UserEmail          string  `bigquery:"user_email" json:"user_email,omitempty"`
	TransactionDate    string  `bigquery:"transaction_date" json:"transaction_date"` // YYYY-MM-DD
	Amount             float64 `bigquery:"amount" json:"amount"`
	Description        string  `bigquery:"description" json:"description"`
	RawCategory        string  `bigquery:"raw_category" json:"raw_category"`
	NormalizedCategory string  `bigquery:"normalized_category" json:"normalized_category"`
}

// Loader is an interface for writing transactions to BigQuery.
type Loader interface {
	InsertTransactions(ctx context.Context, datasetName, tableName string, rows []TransactionRecord) error
}

// Runner is an interface for BigQuery transaction queries and ingestion.
type Runner interface {
	QueryUserTransactions(ctx context.Context, userID string, limit int) ([]map[string]bigquery.Value, error)
	InsertTransactions(ctx context.Context, datasetName, tableName string, rows []TransactionRecord) error
}

// BigQueryRunner executes fixed, parameterized BigQuery transaction queries and streaming inserts.
type BigQueryRunner struct {
	client  *bigquery.Client
	dataset string
}

// NewBigQueryRunner creates a new BigQueryRunner using BIGQUERY_DATASET (defaulting to portfolio_copilot).
func NewBigQueryRunner(client *bigquery.Client) *BigQueryRunner {
	dataset := strings.TrimSpace(os.Getenv("BIGQUERY_DATASET"))
	if dataset == "" {
		dataset = DefaultDataset
	}
	return &BigQueryRunner{
		client:  client,
		dataset: dataset,
	}
}

// Close closes the underlying BigQuery client.
func (r *BigQueryRunner) Close() error {
	if r == nil || r.client == nil {
		return nil
	}
	return r.client.Close()
}

// InsertTransactions streams rows into a BigQuery dataset table using deterministic insertIDs for deduplication.
func (r *BigQueryRunner) InsertTransactions(ctx context.Context, datasetName, tableName string, rows []TransactionRecord) error {
	ctx, span := tracer.Start(ctx, "bigquery.InsertTransactions", trace.WithAttributes(
		attribute.String("dataset", datasetName),
		attribute.String("table", tableName),
		attribute.Int("rows_count", len(rows)),
	))
	defer span.End()

	if len(rows) == 0 {
		return nil
	}

	savers := make([]*bigquery.StructSaver, len(rows))
	for i, row := range rows {
		// Deterministic insertID based on row content hash provides BigQuery streaming deduplication
		hash := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%.4f:%s:%s:%s", row.UserID, row.TransactionDate, row.Amount, row.Description, row.RawCategory, row.NormalizedCategory)))
		savers[i] = &bigquery.StructSaver{
			Struct:   row,
			InsertID: hex.EncodeToString(hash[:16]),
		}
	}

	inserter := r.client.Dataset(datasetName).Table(tableName).Inserter()
	if err := inserter.Put(ctx, savers); err != nil {
		span.RecordError(err)
		return fmt.Errorf("failed to insert transactions into BigQuery table %s.%s: %w", datasetName, tableName, err)
	}
	return nil
}

const userTransactionsSQLTemplate = `SELECT transaction_date, amount, description, normalized_category
FROM %s.checking_transactions
WHERE user_id = @user_id
ORDER BY transaction_date DESC
LIMIT @limit`

func (r *BigQueryRunner) userTransactionsSQL() (string, error) {
	dataset := strings.TrimSpace(r.dataset)
	if dataset == "" {
		dataset = DefaultDataset
	}
	if err := ValidateDataset(dataset); err != nil {
		return "", err
	}
	return fmt.Sprintf(userTransactionsSQLTemplate, dataset), nil
}

// QueryUserTransactions runs a fixed, parameterized query scoped strictly to userID
// with a MaxBytesBilled ceiling.
func (r *BigQueryRunner) QueryUserTransactions(ctx context.Context, userID string, limit int) ([]map[string]bigquery.Value, error) {
	ctx, span := tracer.Start(ctx, "bigquery.QueryUserTransactions", trace.WithAttributes(attribute.String("user_id", userID)))
	defer span.End()

	if err := ValidateUserID(userID); err != nil {
		span.RecordError(err)
		return nil, err
	}
	querySQL, err := r.userTransactionsSQL()
	if err != nil {
		span.RecordError(err)
		return nil, err
	}
	if r.client == nil {
		return nil, fmt.Errorf("bigquery client is not initialized")
	}

	q := r.client.Query(querySQL)
	q.Parameters = []bigquery.QueryParameter{
		{Name: "user_id", Value: userID},
		{Name: "limit", Value: normalizeQueryLimit(limit)},
	}
	q.MaxBytesBilled = MaxBytesBilled

	it, err := q.Read(ctx)
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("error executing query: %w", err)
	}

	var results []map[string]bigquery.Value
	for {
		var row map[string]bigquery.Value
		err := it.Next(&row)
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("error reading row: %w", err)
		}
		results = append(results, row)
	}

	return results, nil
}
