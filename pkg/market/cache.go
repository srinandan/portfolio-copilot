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

package market

import (
	"context"
	"strings"
	"sync"
	"time"

	"portfolio-copilot/pkg/contracts"
)

const (
	// DefaultCacheTTL is 24 hours because company fundamentals change at most quarterly.
	DefaultCacheTTL = 24 * time.Hour
	// DefaultMaxCacheEntries bounds in-memory fundamentals cache size.
	DefaultMaxCacheEntries = 1024
)

// FundamentalsCache is a ticker-keyed TTL cache for FundamentalsSnapshot.
type FundamentalsCache interface {
	Get(ticker string) (*contracts.FundamentalsSnapshot, bool)
	Set(ticker string, snapshot *contracts.FundamentalsSnapshot)
}

type cacheEntry struct {
	snapshot  *contracts.FundamentalsSnapshot
	expiresAt time.Time
}

// InMemoryTTLCache is a bounded, thread-safe process-local TTL cache for FundamentalsSnapshot.
type InMemoryTTLCache struct {
	ttl        time.Duration
	maxEntries int
	clock      func() time.Time

	mu    sync.RWMutex
	store map[string]cacheEntry
}

// NewInMemoryTTLCache creates an InMemoryTTLCache. If ttl <= 0, DefaultCacheTTL is used.
func NewInMemoryTTLCache(ttl time.Duration, clock func() time.Time) *InMemoryTTLCache {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	if clock == nil {
		clock = time.Now
	}
	return &InMemoryTTLCache{
		ttl:        ttl,
		maxEntries: DefaultMaxCacheEntries,
		clock:      clock,
		store:      make(map[string]cacheEntry),
	}
}

// Get returns the cached snapshot if present and not expired.
func (c *InMemoryTTLCache) Get(ticker string) (*contracts.FundamentalsSnapshot, bool) {
	key := strings.ToUpper(strings.TrimSpace(ticker))
	c.mu.RLock()
	entry, ok := c.store[key]
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if c.clock().After(entry.expiresAt) {
		c.mu.Lock()
		if current, exists := c.store[key]; exists && c.clock().After(current.expiresAt) {
			delete(c.store, key)
		}
		c.mu.Unlock()
		return nil, false
	}
	return entry.snapshot, true
}

// Set stores a snapshot in the cache timestamped by the cache clock.
// When inserting a new key at capacity, expired entries are pruned first;
// if still full, the entry with the earliest expiresAt is evicted.
func (c *InMemoryTTLCache) Set(ticker string, snapshot *contracts.FundamentalsSnapshot) {
	if snapshot == nil {
		return
	}
	key := strings.ToUpper(strings.TrimSpace(ticker))
	now := c.clock()

	c.mu.Lock()
	defer c.mu.Unlock()

	maxEntries := c.maxEntries
	if maxEntries <= 0 {
		maxEntries = DefaultMaxCacheEntries
	}
	if _, exists := c.store[key]; !exists && len(c.store) >= maxEntries {
		for k, entry := range c.store {
			if now.After(entry.expiresAt) {
				delete(c.store, k)
			}
		}
		for len(c.store) >= maxEntries {
			var oldestKey string
			var oldestExp time.Time
			first := true
			for k, entry := range c.store {
				if first || entry.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = entry.expiresAt
					first = false
				}
			}
			delete(c.store, oldestKey)
		}
	}

	c.store[key] = cacheEntry{snapshot: snapshot, expiresAt: now.Add(c.ttl)}
}

// CachedFundamentalsProvider decorates a FundamentalsProvider with a read-through TTL cache.
type CachedFundamentalsProvider struct {
	provider FundamentalsProvider
	cache    FundamentalsCache
}

// NewCachedFundamentalsProvider wraps provider with cache.
func NewCachedFundamentalsProvider(provider FundamentalsProvider, cache FundamentalsCache) *CachedFundamentalsProvider {
	return &CachedFundamentalsProvider{provider: provider, cache: cache}
}

// GetFundamentals returns a cached snapshot on hit, or fetches and populates the cache on miss.
func (p *CachedFundamentalsProvider) GetFundamentals(ctx context.Context, ticker string) (*contracts.FundamentalsSnapshot, error) {
	key := strings.ToUpper(strings.TrimSpace(ticker))
	if cached, ok := p.cache.Get(key); ok {
		return cached, nil
	}
	snap, err := p.provider.GetFundamentals(ctx, key)
	if err != nil {
		return nil, err
	}
	p.cache.Set(key, snap)
	return snap, nil
}
