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
	"fmt"
	"regexp"
	"strings"
)

// MaxBytesBilled is the maximum number of bytes allowed to be billed for a BigQuery job.
// This prevents accidental full table scans on large tables (10 MB).
const MaxBytesBilled = 10 * 1024 * 1024

// DefaultDataset is the BigQuery dataset used when BIGQUERY_DATASET is unset.
const DefaultDataset = "portfolio_copilot"

// DefaultQueryLimit and MaxQueryLimit bound fixed transaction queries.
const (
	DefaultQueryLimit = 500
	MaxQueryLimit     = 1000
)

var (
	validUserIDRegex    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	validDatasetRegex   = regexp.MustCompile(`^[a-zA-Z0-9_]{1,128}$`)
	validProjectIDRegex = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
)

// ValidateProjectID verifies that a GCP project ID conforms to the 6-30 character
// lowercase alphanumeric/hyphen format ^[a-z][a-z0-9-]{4,28}[a-z0-9]$.
func ValidateProjectID(projectID string) error {
	trimmed := strings.TrimSpace(projectID)
	if trimmed == "" || !validProjectIDRegex.MatchString(trimmed) {
		return fmt.Errorf("invalid BigQuery projectID format: %q", projectID)
	}
	return nil
}

// ValidateUserID verifies that a user_id conforms to the safe identifier format ^[a-zA-Z0-9_-]{1,64}$.
func ValidateUserID(userID string) error {
	trimmed := strings.TrimSpace(userID)
	if trimmed == "" || !validUserIDRegex.MatchString(trimmed) {
		return fmt.Errorf("invalid user_id format: %q", userID)
	}
	return nil
}

// ValidateDataset verifies that a BigQuery dataset name conforms to ^[a-zA-Z0-9_]{1,128}$.
func ValidateDataset(dataset string) error {
	trimmed := strings.TrimSpace(dataset)
	if trimmed == "" || !validDatasetRegex.MatchString(trimmed) {
		return fmt.Errorf("invalid BigQuery dataset name: %q", dataset)
	}
	return nil
}

func normalizeQueryLimit(limit int) int64 {
	if limit <= 0 {
		return DefaultQueryLimit
	}
	if limit > MaxQueryLimit {
		return MaxQueryLimit
	}
	return int64(limit)
}
