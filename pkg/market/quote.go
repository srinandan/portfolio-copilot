package market

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"portfolio-copilot/pkg/finance"
)

// DefaultAlpacaDataBaseURL is Alpaca's free market-data REST endpoint.
const DefaultAlpacaDataBaseURL = "https://data.alpaca.markets"

// QuoteProvider fetches the latest trade price for a ticker symbol.
type QuoteProvider interface {
	GetQuote(ctx context.Context, ticker string) (float64, error)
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
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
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
	symbol := strings.ToUpper(strings.TrimSpace(ticker))
	if symbol == "" {
		return 0, fmt.Errorf("ticker must not be empty")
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

func (c *AlpacaQuoteClient) fetchLiveQuote(ctx context.Context, symbol string) (float64, error) {
	if c.apiKeyID == "" || c.apiSecret == "" {
		return 0, fmt.Errorf("Alpaca credentials not set (ALPACA_API_KEY_ID / ALPACA_API_SECRET)")
	}
	endpoint := fmt.Sprintf("%s/v2/stocks/%s/trades/latest", c.baseURL, url.PathEscape(symbol))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("APCA-API-KEY-ID", c.apiKeyID)
	req.Header.Set("APCA-API-SECRET-KEY", c.apiSecret)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("Alpaca data API returned status %d", resp.StatusCode)
	}
	var payload struct {
		Trade struct {
			Price float64 `json:"p"`
		} `json:"trade"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return 0, fmt.Errorf("decode Alpaca quote JSON: %w", err)
	}
	if payload.Trade.Price <= 0 {
		return 0, fmt.Errorf("Alpaca returned non-positive price (%g) for %s", payload.Trade.Price, symbol)
	}
	return payload.Trade.Price, nil
}
