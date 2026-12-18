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
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"portfolio-copilot/pkg/market"
)

const (
	defaultQuoteCacheTTL       = 30 * time.Second
	defaultQuoteCacheMaxSize   = 512
	defaultQuoteRateLimit      = 60
	defaultQuoteRateWindow     = time.Minute
	defaultQuoteRateMaxCallers = 1024
)

type quoteCacheEntry struct {
	price     float64
	expiresAt time.Time
}

// perCallerQuoteCache stores short-lived numeric quotes keyed by (caller, ticker)
// so repeated lookups in a turn avoid redundant KMS decrypt and Alpaca calls without
// sharing one user's Alpaca quota across tenants.
type perCallerQuoteCache struct {
	ttl        time.Duration
	maxEntries int

	mu      sync.Mutex
	entries map[string]quoteCacheEntry
}

func newPerCallerQuoteCache(ttl time.Duration, maxEntries int) *perCallerQuoteCache {
	return &perCallerQuoteCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[string]quoteCacheEntry),
	}
}

func quoteCacheKey(callerSub, symbol string) string {
	return callerSub + "\x00" + symbol
}

func (c *perCallerQuoteCache) Get(key string, now time.Time) (float64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return 0, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		return 0, false
	}
	return entry.price, true
}

func (c *perCallerQuoteCache) Set(key string, price float64, now time.Time) {
	if c.ttl <= 0 || price <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		for k, entry := range c.entries {
			if !now.Before(entry.expiresAt) {
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= c.maxEntries {
			var oldestKey string
			var oldestExp time.Time
			first := true
			for k, entry := range c.entries {
				if first || entry.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = entry.expiresAt
					first = false
				}
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = quoteCacheEntry{price: price, expiresAt: now.Add(c.ttl)}
}

// callerRateLimiter enforces a bounded sliding-window limit per caller subject.
type callerRateLimiter struct {
	limit      int
	window     time.Duration
	maxCallers int

	mu      sync.Mutex
	buckets map[string][]time.Time
}

func newCallerRateLimiter(limit int, window time.Duration, maxCallers int) *callerRateLimiter {
	return &callerRateLimiter{
		limit:      limit,
		window:     window,
		maxCallers: maxCallers,
		buckets:    make(map[string][]time.Time),
	}
}

func (l *callerRateLimiter) Allow(callerSub string, now time.Time) bool {
	if l.limit <= 0 || l.window <= 0 {
		return true
	}
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	defer l.mu.Unlock()

	stamps := pruneStamps(l.buckets[callerSub], cutoff)
	if len(stamps) == 0 && len(l.buckets) >= l.maxCallers {
		l.evict(cutoff)
	}
	if len(stamps) >= l.limit {
		l.buckets[callerSub] = stamps
		return false
	}
	l.buckets[callerSub] = append(stamps, now)
	return true
}

func (l *callerRateLimiter) evict(cutoff time.Time) {
	for k, stamps := range l.buckets {
		kept := pruneStamps(stamps, cutoff)
		if len(kept) == 0 {
			delete(l.buckets, k)
		} else {
			l.buckets[k] = kept
		}
	}
	for len(l.buckets) >= l.maxCallers {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, stamps := range l.buckets {
			last := stamps[len(stamps)-1]
			if first || last.Before(oldestTime) {
				oldestKey = k
				oldestTime = last
				first = false
			}
		}
		delete(l.buckets, oldestKey)
	}
}

func pruneStamps(stamps []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(stamps) && !stamps[i].After(cutoff) {
		i++
	}
	if i == 0 {
		return stamps
	}
	return append(stamps[:0], stamps[i:]...)
}

func sanitizeQuoteError(ctx context.Context, callerHash, symbol string, err error) error {
	if errors.Is(err, market.ErrQuoteCredentialsRequired) {
		return market.ErrQuoteCredentialsRequired
	}
	slog.WarnContext(ctx, "live quote lookup failed", "caller_hash", callerHash, "ticker", symbol, "error", err)
	var statusErr *market.QuoteStatusError
	if errors.As(err, &statusErr) {
		switch statusErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("stored Alpaca paper credentials were rejected (status %d); please verify or reconnect your key in Profile (/profile?tab=brokerage)", statusErr.StatusCode)
		case http.StatusTooManyRequests:
			return fmt.Errorf("alpaca market-data rate limit reached for your API key; please retry shortly")
		case http.StatusNotFound:
			return fmt.Errorf("no live market quote found for %s", symbol)
		default:
			return fmt.Errorf("live market quote unavailable (upstream status %d)", statusErr.StatusCode)
		}
	}
	return fmt.Errorf("live market quote is temporarily unavailable")
}
