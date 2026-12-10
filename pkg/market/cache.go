package market

import (
	"context"
	"strings"
	"sync"
	"time"

	"portfolio-copilot/pkg/contracts"
)

// DefaultCacheTTL is 24 hours because company fundamentals change at most quarterly.
const DefaultCacheTTL = 24 * time.Hour

// FundamentalsCache is a ticker-keyed TTL cache for FundamentalsSnapshot.
type FundamentalsCache interface {
	Get(ticker string) (*contracts.FundamentalsSnapshot, bool)
	Set(ticker string, snapshot *contracts.FundamentalsSnapshot)
}

type cacheEntry struct {
	snapshot *contracts.FundamentalsSnapshot
	storedAt time.Time
}

// InMemoryTTLCache is a thread-safe process-local TTL cache for FundamentalsSnapshot.
type InMemoryTTLCache struct {
	ttl   time.Duration
	clock func() time.Time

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
		ttl:   ttl,
		clock: clock,
		store: make(map[string]cacheEntry),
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
	if c.clock().Sub(entry.storedAt) > c.ttl {
		c.mu.Lock()
		delete(c.store, key)
		c.mu.Unlock()
		return nil, false
	}
	return entry.snapshot, true
}

// Set stores a snapshot in the cache timestamped by the cache clock.
func (c *InMemoryTTLCache) Set(ticker string, snapshot *contracts.FundamentalsSnapshot) {
	if snapshot == nil {
		return
	}
	key := strings.ToUpper(strings.TrimSpace(ticker))
	c.mu.Lock()
	c.store[key] = cacheEntry{snapshot: snapshot, storedAt: c.clock()}
	c.mu.Unlock()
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
