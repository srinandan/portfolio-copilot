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
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
)

const sampleCompanyFactsJSON = `{
  "entityName": "Apple Inc.",
  "facts": {
    "us-gaap": {
      "RevenueFromContractWithCustomerExcludingAssessedTax": {
        "units": {
          "USD": [
            {"fp": "FY", "form": "10-K", "fy": 2024, "val": 391035000000, "end": "2024-09-28"},
            {"fp": "Q1", "form": "10-Q", "fy": 2025, "val": 124300000000, "end": "2024-12-28"},
            {"fp": "FY", "form": "10-K", "fy": 2023, "val": 383285000000, "end": "2023-09-30"}
          ]
        }
      },
      "NetIncomeLoss": {
        "units": {
          "USD": [
            {"fp": "FY", "form": "10-K", "fy": 2024, "val": 93736000000, "end": "2024-09-28"}
          ]
        }
      },
      "NetCashProvidedByUsedInOperatingActivities": {
        "units": {
          "USD": [
            {"fp": "FY", "form": "10-K", "fy": 2024, "val": 118254000000, "end": "2024-09-28"}
          ]
        }
      },
      "PaymentsToAcquirePropertyPlantAndEquipment": {
        "units": {
          "USD": [
            {"fp": "FY", "form": "10-K", "fy": 2024, "val": 9447000000, "end": "2024-09-28"}
          ]
        }
      },
      "LongTermDebtNoncurrent": {
        "units": {
          "USD": [
            {"fp": "FY", "form": "10-K", "fy": 2024, "val": 85000000000, "end": "2024-09-28"}
          ]
        }
      },
      "LongTermDebtCurrent": {
        "units": {
          "USD": [
            {"fp": "FY", "form": "10-K", "fy": 2024, "val": 10000000000, "end": "2024-09-28"}
          ]
        }
      },
      "WeightedAverageNumberOfDilutedSharesOutstanding": {
        "units": {
          "shares": [
            {"fp": "FY", "form": "10-K", "fy": 2024, "val": 15408095000, "end": "2024-09-28"}
          ]
        }
      }
    }
  }
}`

func TestNormalizeCompanyFacts(t *testing.T) {
	snap, err := NormalizeCompanyFacts([]byte(sampleCompanyFactsJSON), "aapl", "0000320193")
	if err != nil {
		t.Fatalf("NormalizeCompanyFacts failed: %v", err)
	}
	if snap.Ticker != "AAPL" || snap.CompanyName == nil || *snap.CompanyName != "Apple Inc." {
		t.Fatalf("unexpected header fields: %+v", snap)
	}
	if len(snap.Periods) != 2 || snap.Periods[0].FiscalYear != 2024 || snap.Periods[1].FiscalYear != 2023 {
		t.Fatalf("expected 2 annual periods sorted desc, got %+v", snap.Periods)
	}
	p := snap.Periods[0]
	if p.FreeCashFlowUSD == nil || *p.FreeCashFlowUSD != 108807000000 {
		t.Errorf("expected FCF=108807000000, got %v", p.FreeCashFlowUSD)
	}
	if p.TotalDebtUSD == nil || *p.TotalDebtUSD != 95000000000 {
		t.Errorf("expected TotalDebt=95000000000, got %v", p.TotalDebtUSD)
	}

	if _, err := NormalizeCompanyFacts([]byte(`{invalid`), "AAPL", "0000320193"); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestSECEdgarClient(t *testing.T) {
	var tickerHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "test-agent (test@example.com)" {
			t.Errorf("unexpected User-Agent: %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/files/company_tickers.json":
			atomic.AddInt32(&tickerHits, 1)
			_, _ = w.Write([]byte(`{"0":{"cik_str":320193,"ticker":"AAPL","title":"Apple Inc."}}`))
		case "/api/xbrl/companyfacts/CIK0000320193.json":
			_, _ = w.Write([]byte(sampleCompanyFactsJSON))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewSECEdgarClient(SECEdgarConfig{
		UserAgent:   "test-agent (test@example.com)",
		DataBaseURL: srv.URL,
		WWWBaseURL:  srv.URL,
		HTTPClient:  srv.Client(),
	})
	prov := NewEdgarFundamentalsProvider(client)

	snap, err := prov.GetFundamentals(context.Background(), "aapl")
	if err != nil {
		t.Fatalf("GetFundamentals failed: %v", err)
	}
	if snap.CIK == nil || *snap.CIK != "0000320193" {
		t.Fatalf("unexpected CIK: %v", snap.CIK)
	}

	// Second call should reuse cached ticker map.
	if _, _, err := client.ResolveCIK(context.Background(), "AAPL"); err != nil {
		t.Fatalf("second ResolveCIK failed: %v", err)
	}
	if hits := atomic.LoadInt32(&tickerHits); hits != 1 {
		t.Errorf("expected ticker map cached after 1 fetch, got %d", hits)
	}

	if _, err := prov.GetFundamentals(context.Background(), "UNKNOWN"); err == nil {
		t.Fatal("expected error for unknown ticker")
	}
}

func TestMockAndCachedFundamentalsProvider(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	var calls int
	inner := &countingProvider{
		fn: func(ctx context.Context, ticker string) (*contracts.FundamentalsSnapshot, error) {
			calls++
			return NewMockFundamentalsProvider(nil).GetFundamentals(ctx, ticker)
		},
	}

	cache := NewInMemoryTTLCache(time.Hour, clock)
	cached := NewCachedFundamentalsProvider(inner, cache)

	s1, err := cached.GetFundamentals(context.Background(), "msft")
	if err != nil || s1.Ticker != "MSFT" || calls != 1 {
		t.Fatalf("first fetch failed: snap=%+v err=%v calls=%d", s1, err, calls)
	}
	s2, err := cached.GetFundamentals(context.Background(), "MSFT")
	if err != nil || s2.Ticker != "MSFT" || calls != 1 {
		t.Fatalf("expected cache hit: err=%v calls=%d", err, calls)
	}

	// Advance clock past TTL -> cache miss and re-fetch.
	now = now.Add(2 * time.Hour)
	if _, err := cached.GetFundamentals(context.Background(), "MSFT"); err != nil || calls != 2 {
		t.Fatalf("expected re-fetch after TTL expiry: err=%v calls=%d", err, calls)
	}
}

func TestInMemoryTTLCache_CapacityAndExpiryPruning(t *testing.T) {
	t.Run("evicts earliest expiresAt when full with live entries", func(t *testing.T) {
		now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
		cache := NewInMemoryTTLCache(time.Hour, func() time.Time { return now })
		cache.maxEntries = 3

		cache.Set("AAPL", &contracts.FundamentalsSnapshot{Ticker: "AAPL"})
		now = now.Add(1 * time.Minute)
		cache.Set("MSFT", &contracts.FundamentalsSnapshot{Ticker: "MSFT"})
		now = now.Add(1 * time.Minute)
		cache.Set("GOOG", &contracts.FundamentalsSnapshot{Ticker: "GOOG"})

		// Updating an existing key must not evict any entry.
		now = now.Add(1 * time.Minute)
		cache.Set("MSFT", &contracts.FundamentalsSnapshot{Ticker: "MSFT"})
		if len(cache.store) != 3 {
			t.Fatalf("expected 3 entries after in-place update, got %d", len(cache.store))
		}

		// Adding a 4th distinct key must evict AAPL (earliest expiresAt).
		now = now.Add(1 * time.Minute)
		cache.Set("NVDA", &contracts.FundamentalsSnapshot{Ticker: "NVDA"})

		if len(cache.store) != 3 {
			t.Fatalf("expected cache size capped at 3, got %d", len(cache.store))
		}
		if _, ok := cache.Get("AAPL"); ok {
			t.Error("expected oldest entry AAPL to be evicted")
		}
		for _, ticker := range []string{"MSFT", "GOOG", "NVDA"} {
			if _, ok := cache.Get(ticker); !ok {
				t.Errorf("expected %s to remain cached", ticker)
			}
		}
	})

	t.Run("prunes expired entries before evicting live entries", func(t *testing.T) {
		now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
		cache := NewInMemoryTTLCache(10*time.Minute, func() time.Time { return now })
		cache.maxEntries = 2

		cache.Set("OLD", &contracts.FundamentalsSnapshot{Ticker: "OLD"})
		now = now.Add(8 * time.Minute)
		cache.Set("FRESH", &contracts.FundamentalsSnapshot{Ticker: "FRESH"})

		// Advance past OLD's TTL (t=11m) while FRESH is still valid (expires at t=18m).
		now = now.Add(3 * time.Minute)
		cache.Set("NEW", &contracts.FundamentalsSnapshot{Ticker: "NEW"})

		if len(cache.store) != 2 {
			t.Fatalf("expected 2 entries after pruning expired entry, got %d", len(cache.store))
		}
		if _, ok := cache.Get("OLD"); ok {
			t.Error("expected expired entry OLD to be pruned")
		}
		if _, ok := cache.Get("FRESH"); !ok {
			t.Error("expected live entry FRESH to be preserved")
		}
		if _, ok := cache.Get("NEW"); !ok {
			t.Error("expected NEW to be cached")
		}
	})
}

type countingProvider struct {
	fn func(ctx context.Context, ticker string) (*contracts.FundamentalsSnapshot, error)
}

func (p *countingProvider) GetFundamentals(ctx context.Context, ticker string) (*contracts.FundamentalsSnapshot, error) {
	return p.fn(ctx, ticker)
}

func TestAlpacaQuoteClient(t *testing.T) {
	t.Run("live quote succeeds", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v2/stocks/AAPL/trades/latest" {
				t.Errorf("unexpected path %q", r.URL.Path)
			}
			if r.Header.Get("APCA-API-KEY-ID") != "k" || r.Header.Get("APCA-API-SECRET-KEY") != "s" {
				t.Errorf("missing Alpaca headers")
			}
			_, _ = w.Write([]byte(`{"symbol":"AAPL","trade":{"p":211.5}}`))
		}))
		defer srv.Close()

		c := NewAlpacaQuoteClient(AlpacaQuoteConfig{
			APIKeyID:   "k",
			APISecret:  "s",
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		price, err := c.GetQuote(context.Background(), "aapl")
		if err != nil || price != 211.5 {
			t.Fatalf("expected 211.5, got %v (err=%v)", price, err)
		}
	})

	t.Run("fallback returns mock price when creds missing", func(t *testing.T) {
		t.Setenv("ALPACA_API_KEY_ID", "")
		t.Setenv("ALPACA_API_SECRET", "")
		c := NewAlpacaQuoteClient(AlpacaQuoteConfig{AllowMockFallback: true})
		price, err := c.GetQuote(context.Background(), "AAPL")
		if err != nil || price != 150.0 {
			t.Fatalf("expected mock price 150.0, got %v (err=%v)", price, err)
		}
	})

	t.Run("no fallback returns error when upstream fails", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		c := NewAlpacaQuoteClient(AlpacaQuoteConfig{
			APIKeyID:          "k",
			APISecret:         "s",
			BaseURL:           srv.URL,
			AllowMockFallback: false,
			HTTPClient:        srv.Client(),
		})
		if _, err := c.GetQuote(context.Background(), "AAPL"); err == nil {
			t.Fatal("expected error when fallback disabled")
		}
	})

	t.Run("GetQuoteWithCredentials uses explicit creds and never falls back to mock", func(t *testing.T) {
		var gotKey, gotSecret string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotKey = r.Header.Get("APCA-API-KEY-ID")
			gotSecret = r.Header.Get("APCA-API-SECRET-KEY")
			if gotKey == "bad-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"symbol":"SPY","trade":{"p":590.25}}`))
		}))
		defer srv.Close()

		c := NewAlpacaQuoteClient(AlpacaQuoteConfig{
			BaseURL:           srv.URL,
			AllowMockFallback: true, // even if true, GetQuoteWithCredentials must never mock
			HTTPClient:        srv.Client(),
		})
		price, err := c.GetQuoteWithCredentials(context.Background(), "spy", "user-pk", "user-sec")
		if err != nil || price != 590.25 {
			t.Fatalf("expected 590.25, got %v (err=%v)", price, err)
		}
		if gotKey != "user-pk" || gotSecret != "user-sec" {
			t.Fatalf("unexpected headers: key=%q secret=%q", gotKey, gotSecret)
		}
		if _, err := c.GetQuoteWithCredentials(context.Background(), "SPY", "bad-key", "sec"); err == nil {
			t.Fatal("expected GetQuoteWithCredentials to fail closed on upstream 401")
		}
		if _, err := c.GetQuoteWithCredentials(context.Background(), "SPY", "", ""); err == nil {
			t.Fatal("expected GetQuoteWithCredentials to fail closed on empty creds")
		}
	})

	t.Run("rejects invalid tickers even when mock fallback enabled", func(t *testing.T) {
		c := NewAlpacaQuoteClient(AlpacaQuoteConfig{AllowMockFallback: true})
		for _, bad := range []string{".", "..", "AAPL/FOO", `AAPL\FOO`, "AA PL", "AAPL?x=1", "AAPL#frag", "AAPL%20", strings.Repeat("A", 17)} {
			if _, err := c.GetQuote(context.Background(), bad); err == nil {
				t.Errorf("GetQuote(%q) = nil error, want rejection", bad)
			}
			if _, err := c.GetQuoteWithCredentials(context.Background(), bad, "k", "s"); err == nil {
				t.Errorf("GetQuoteWithCredentials(%q) = nil error, want rejection", bad)
			}
		}
	})

	t.Run("does not follow HTTP redirects and limits response body size", func(t *testing.T) {
		targetHit := false
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHit = true
			_, _ = w.Write([]byte(`{"trade":{"p":123.0}}`))
		}))
		defer target.Close()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v2/stocks/REDIR/trades/latest":
				http.Redirect(w, r, target.URL, http.StatusFound)
			case "/v2/stocks/HUGE/trades/latest":
				_, _ = w.Write([]byte(`{"pad":"` + strings.Repeat("a", 128<<10) + `","trade":{"p":123.0}}`))
			}
		}))
		defer srv.Close()

		c := NewAlpacaQuoteClient(AlpacaQuoteConfig{
			APIKeyID:   "k",
			APISecret:  "s",
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		if _, err := c.GetQuote(context.Background(), "REDIR"); err == nil {
			t.Fatal("expected redirect response to fail")
		}
		if targetHit {
			t.Fatal("quote client must not follow HTTP redirects")
		}
		if _, err := c.GetQuote(context.Background(), "HUGE"); err == nil {
			t.Fatal("expected oversized (>64KiB) response to fail decoding")
		}
	})
}

type slowFundamentalsProvider struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	snap    *contracts.FundamentalsSnapshot
}

func (p *slowFundamentalsProvider) GetFundamentals(_ context.Context, _ string) (*contracts.FundamentalsSnapshot, error) {
	if p.calls.Add(1) == 1 {
		close(p.started)
	}
	<-p.release
	return p.snap, nil
}

func TestMarketHardening(t *testing.T) {
	t.Run("ValidateSECUserAgent rejects control chars, non-ASCII, and >256 bytes", func(t *testing.T) {
		for _, bad := range []string{"App\nEvil", "App\rEvil", "App\tEvil", "App\x00", "App\x7f", "App \u00e9", strings.Repeat("x", 257)} {
			if err := ValidateSECUserAgent(bad); err == nil {
				t.Errorf("ValidateSECUserAgent(%q) = nil, want error", bad)
			}
		}
		if err := ValidateSECUserAgent("PortfolioCopilot, Inc. ops@example.com"); err != nil {
			t.Errorf("unexpected error for valid user agent: %v", err)
		}
	})

	t.Run("SECEdgarClient refuses redirects, skips non-positive CIKs, and sanitizes entity names", func(t *testing.T) {
		targetHit := false
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHit = true
			_, _ = w.Write([]byte(`{}`))
		}))
		defer target.Close()

		redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}))
		defer redir.Close()

		rc := NewSECEdgarClient(SECEdgarConfig{UserAgent: "Test ops@example.com", WWWBaseURL: redir.URL, DataBaseURL: redir.URL, HTTPClient: redir.Client()})
		if _, _, err := rc.ResolveCIK(context.Background(), "AAPL"); err == nil {
			t.Fatal("expected SEC redirect to fail")
		}
		if targetHit {
			t.Fatal("SECEdgarClient must not follow HTTP redirects")
		}

		tickerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"0":{"cik_str":0,"ticker":"ZERO","title":"Zero"},"1":{"cik_str":-5,"ticker":"NEG","title":"Neg"},"2":{"cik_str":320193,"ticker":"AAPL","title":"Apple"}}`))
		}))
		defer tickerSrv.Close()

		tc := NewSECEdgarClient(SECEdgarConfig{UserAgent: "Test ops@example.com", WWWBaseURL: tickerSrv.URL, DataBaseURL: tickerSrv.URL, HTTPClient: tickerSrv.Client()})
		for _, bad := range []string{"ZERO", "NEG"} {
			if _, _, err := tc.ResolveCIK(context.Background(), bad); err == nil {
				t.Errorf("expected non-positive CIK ticker %s to be skipped", bad)
			}
		}
		if _, _, err := tc.ResolveCIK(context.Background(), strings.Repeat("Z", 300)); err == nil || len(err.Error()) > 100 {
			t.Fatalf("expected truncated ResolveCIK error, got %v", err)
		}

		dirtyJSON := `{"entityName":"Acme\n\t\u202eCorp\u0000 ` + strings.Repeat("X", 260) + `","facts":{"us-gaap":{}}}`
		snap, err := NormalizeCompanyFacts([]byte(dirtyJSON), "ACME", "0000000001")
		if err != nil {
			t.Fatalf("NormalizeCompanyFacts: %v", err)
		}
		if snap.CompanyName == nil || strings.ContainsAny(*snap.CompanyName, "\n\t\x00\u202e") || len(*snap.CompanyName) > maxSECEntityNameBytes {
			t.Fatalf("CompanyName was not sanitized/truncated: %q", *snap.CompanyName)
		}
	})

	t.Run("CachedFundamentalsProvider coalesces concurrent cache misses", func(t *testing.T) {
		slow := &slowFundamentalsProvider{
			started: make(chan struct{}),
			release: make(chan struct{}),
			snap:    &contracts.FundamentalsSnapshot{Ticker: "NVDA"},
		}
		cached := NewCachedFundamentalsProvider(slow, NewInMemoryTTLCache(time.Minute, nil))
		var wg sync.WaitGroup
		const workers = 5
		errs := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := cached.GetFundamentals(context.Background(), "NVDA")
				errs <- err
			}()
		}
		<-slow.started
		time.Sleep(15 * time.Millisecond)
		close(slow.release)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent GetFundamentals failed: %v", err)
			}
		}
		if got := slow.calls.Load(); got != 1 {
			t.Fatalf("underlying provider calls = %d, want 1", got)
		}
	})
}
