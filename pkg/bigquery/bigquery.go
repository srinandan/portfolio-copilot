package bigquery

import (
	"fmt"
	"regexp"
	"strings"
)

// MaxBytesBilled is the maximum number of bytes allowed to be billed for a BigQuery job.
// This prevents accidental full table scans on large tables (10 MB).
const MaxBytesBilled = 10 * 1024 * 1024

// DefaultQueryLimit and MaxQueryLimit bound fixed transaction queries.
const (
	DefaultQueryLimit = 500
	MaxQueryLimit     = 1000
)

var validUserIDRegex = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// ValidateUserID verifies that a user_id conforms to the safe identifier format ^[a-zA-Z0-9_-]{1,64}$.
func ValidateUserID(userID string) error {
	trimmed := strings.TrimSpace(userID)
	if trimmed == "" || !validUserIDRegex.MatchString(trimmed) {
		return fmt.Errorf("invalid user_id format: %q", userID)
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
