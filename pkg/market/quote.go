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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"portfolio-copilot/pkg/finance"
)

const (
	// DefaultAlpacaDataBaseURL is Alpaca's free market-data REST endpoint.
	DefaultAlpacaDataBaseURL = "https://data.alpaca.markets"
	defaultQuoteTimeout      = 10 * time.Second
	maxQuoteTickerLen        = 16
	maxSafeTickerLogBytes    = 24
)

// ErrQuoteCredentialsRequired indicates that no Alpaca market-data credentials are
// available for the caller. Callers may surface this message directly to users.
var ErrQuoteCredentialsRequired = errors.New("live market quote unavailable: connect your Alpaca paper API key in Profile (/profile?tab=brokerage) or specify a limit order with limit_price_usd")

// QuoteStatusError reports a non-2xx HTTP status from Alpaca's Market Data API.
type QuoteStatusError struct {
	StatusCode int
}

func (e *QuoteStatusError) Error() string {
	return fmt.Sprintf("alpaca data API returned status %d", e.StatusCode)
}

// QuoteProvider fetches the latest trade price for a ticker symbol.
type QuoteProvider interface {
	GetQuote(ctx context.Context, ticker string) (float64, error)
}

// CredentialedQuoteProvider fetches a live trade price using caller-supplied
// per-user brokerage credentials, never falling back to synthetic mock quotes.
type CredentialedQuoteProvider interface {
	GetQuoteWithCredentials(ctx context.Context, ticker, apiKeyID, apiSecret string) (float64, error)
}

// AlpacaQuoteConfig configures an AlpacaQuoteClient.
type AlpacaQuoteConfig struct {
	APIKeyID          string
	APISecret         string
	BaseURL           string
	AllowMockFallback bool
	HTTPClient        *http.Client
}

// AlpacaQuoteClient retrieves latest trade quotes from Alpaca's Market Data API.
type AlpacaQuoteClient struct {
	apiKeyID          string
	apiSecret         string
	baseURL           string
	allowMockFallback bool
	httpClient        *http.Client
}

func rejectQuoteRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func formatSafeTicker(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) <= maxSafeTickerLogBytes {
		return trimmed
	}
	end := maxSafeTickerLogBytes
	for end > 0 && !utf8.RuneStart(trimmed[end]) {
		end--
	}
	return trimmed[:end] + "..."
}

// ValidateQuoteTicker normalizes and validates a ticker symbol against ^[A-Z0-9._-]{1,16}$
// (rejecting "." and ".."). Error messages truncate reflected input.
func ValidateQuoteTicker(raw string) (string, error) {
	symbol := strings.ToUpper(strings.TrimSpace(raw))
	if symbol == "" {
		return "", fmt.Errorf("ticker must not be empty")
	}
	if symbol == "." || symbol == ".." || len(symbol) > maxQuoteTickerLen {
		return "", fmt.Errorf("invalid ticker %q", formatSafeTicker(raw))
	}
	for i := 0; i < len(symbol); i++ {
		c := symbol[i]
		isValid := (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !isValid {
			return "", fmt.Errorf("invalid ticker %q", formatSafeTicker(raw))
		}
	}
	return symbol, nil
}

// NewAlpacaQuoteClient builds a quote client from config or ALPACA_API_KEY_ID / ALPACA_API_SECRET env vars.
func NewAlpacaQuoteClient(cfg AlpacaQuoteConfig) *AlpacaQuoteClient {
	key := strings.TrimSpace(cfg.APIKeyID)
	if key == "" {
		key = strings.TrimSpace(os.Getenv("ALPACA_API_KEY_ID"))
	}
	secret := strings.TrimSpace(cfg.APISecret)
	if secret == "" {
		secret = strings.TrimSpace(os.Getenv("ALPACA_API_SECRET"))
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultAlpacaDataBaseURL
	}
	var hc *http.Client
	if cfg.HTTPClient == nil {
		hc = &http.Client{Timeout: defaultQuoteTimeout, CheckRedirect: rejectQuoteRedirects}
	} else {
		cp := *cfg.HTTPClient
		if cp.Timeout <= 0 {
			cp.Timeout = defaultQuoteTimeout
		}
		cp.CheckRedirect = rejectQuoteRedirects
		hc = &cp
	}
	return &AlpacaQuoteClient{
		apiKeyID:          key,
		apiSecret:         secret,
		baseURL:           base,
		allowMockFallback: cfg.AllowMockFallback,
		httpClient:        hc,
	}
}

// GetQuote returns the latest trade price for ticker. When AllowMockFallback is true,
// missing credentials or upstream errors fall back to finance.MockQuote.
func (c *AlpacaQuoteClient) GetQuote(ctx context.Context, ticker string) (float64, error) {
	symbol, err := ValidateQuoteTicker(ticker)
	if err != nil {
		return 0, err
	}
	price, err := c.fetchLiveQuote(ctx, symbol)
	if err == nil {
		return price, nil
	}
	if c.allowMockFallback {
		slog.Warn("live quote unavailable; using mock price", "ticker", symbol, "error", err)
		return finance.MockQuote(symbol), nil
	}
	return 0, fmt.Errorf("fetch live quote for %s: %w", symbol, err)
}

// GetQuoteWithCredentials fetches a strictly live trade price using explicit per-user
// credentials. Unlike GetQuote, it never falls back to finance.MockQuote.
func (c *AlpacaQuoteClient) GetQuoteWithCredentials(ctx context.Context, ticker, apiKeyID, apiSecret string) (float64, error) {
	symbol, err := ValidateQuoteTicker(ticker)
	if err != nil {
		return 0, err
	}
	price, err := c.fetchLiveQuoteWithCredentials(ctx, symbol, strings.TrimSpace(apiKeyID), strings.TrimSpace(apiSecret))
	if err != nil {
		return 0, fmt.Errorf("fetch live quote for %s: %w", symbol, err)
	}
	return price, nil
}

func (c *AlpacaQuoteClient) fetchLiveQuote(ctx context.Context, symbol string) (float64, error) {
	return c.fetchLiveQuoteWithCredentials(ctx, symbol, c.apiKeyID, c.apiSecret)
}

func (c *AlpacaQuoteClient) fetchLiveQuoteWithCredentials(ctx context.Context, symbol, key, secret string) (float64, error) {
	if key == "" || secret == "" {
		return 0, ErrQuoteCredentialsRequired
	}
	endpoint := fmt.Sprintf("%s/v2/stocks/%s/trades/latest", c.baseURL, url.PathEscape(symbol))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("APCA-API-KEY-ID", key)
	req.Header.Set("APCA-API-SECRET-KEY", secret)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, &QuoteStatusError{StatusCode: resp.StatusCode}
	}
	var payload struct {
		Trade struct {
			Price float64 `json:"p"`
		} `json:"trade"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&payload); err != nil {
		return 0, fmt.Errorf("decode Alpaca quote JSON: %w", err)
	}
	if payload.Trade.Price <= 0 {
		return 0, fmt.Errorf("alpaca returned non-positive price (%g) for %s", payload.Trade.Price, symbol)
	}
	return payload.Trade.Price, nil
}
