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
	DefaultMaxCacheEntries     = 1024
	defaultSingleflightTimeout = 30 * time.Second
)

type flightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

// flightGroup coalesces concurrent in-flight fetches for the same key so parallel
// cache misses do not trigger duplicate upstream downloads.
type flightGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[T]
}

func (g *flightGroup[T]) Do(ctx context.Context, key string, fn func(context.Context) (T, error)) (T, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*flightCall[T])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-c.done:
			return c.val, c.err
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	}
	c := &flightCall[T]{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	go func() {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultSingleflightTimeout)
		defer cancel()
		defer func() {
			g.mu.Lock()
			delete(g.calls, key)
			g.mu.Unlock()
			close(c.done)
		}()
		c.val, c.err = fn(fetchCtx)
	}()

	select {
	case <-c.done:
		return c.val, c.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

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
	group    flightGroup[*contracts.FundamentalsSnapshot]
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
	return p.group.Do(ctx, key, func(fetchCtx context.Context) (*contracts.FundamentalsSnapshot, error) {
		if cached, ok := p.cache.Get(key); ok {
			return cached, nil
		}
		snap, err := p.provider.GetFundamentals(fetchCtx, key)
		if err != nil {
			return nil, err
		}
		p.cache.Set(key, snap)
		return snap, nil
	})
}
