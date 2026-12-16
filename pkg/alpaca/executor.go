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

package alpaca

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"portfolio-copilot/pkg/contracts"
)

// PaperBaseURL is Alpaca's paper-trading API endpoint. Live trading is never supported.
const PaperBaseURL = "https://paper-api.alpaca.markets"

const maxErrorBodyBytes = 1024

// truncateUTF8 bounds s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const suffix = "..."
	if maxBytes <= len(suffix) {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut]
	}
	cut := maxBytes - len(suffix)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

// ExecutionResult captures the broker confirmation returned after order submission.
type ExecutionResult struct {
	BrokerOrderID string    `json:"broker_order_id"`
	SubmittedAt   time.Time `json:"submitted_at"`
	ClientOrderID string    `json:"client_order_id"`
	RawStatus     string    `json:"raw_status"`
}

// Credentials carries per-user Alpaca paper API credentials for a single call.
type Credentials struct {
	APIKeyID  string `json:"api_key_id"`
	APISecret string `json:"api_secret"`
}

// AccountInfo summarizes the verified Alpaca paper account returned by GET /v2/account.
type AccountInfo struct {
	ID            string `json:"id"`
	AccountNumber string `json:"account_number"`
	Status        string `json:"status"`
	Currency      string `json:"currency"`
}

// MaskAPIKeyID returns a non-sensitive display hint (e.g. "PK••••1234") for an API key ID.
func MaskAPIKeyID(keyID string) string {
	trimmed := strings.TrimSpace(keyID)
	if len(trimmed) <= 6 {
		return "••••"
	}
	return trimmed[:2] + "••••" + trimmed[len(trimmed)-4:]
}

// Executor submits approved trades to a paper brokerage and verifies user credentials.
type Executor interface {
	SubmitOrder(ctx context.Context, action *contracts.ProposedAction) (*ExecutionResult, error)
	SubmitOrderWithCredentials(ctx context.Context, action *contracts.ProposedAction, creds Credentials) (*ExecutionResult, error)
	VerifyCredentials(ctx context.Context, creds Credentials) (*AccountInfo, error)
}

// Config configures a PaperExecutor.
type Config struct {
	APIKeyID   string
	APISecret  string
	BaseURL    string // Defaults to PaperBaseURL; override only for tests (httptest.Server).
	HTTPClient *http.Client
}

// PaperExecutor submits idempotent paper orders to Alpaca's paper-trading REST API.
type PaperExecutor struct {
	apiKeyID   string
	apiSecret  string
	baseURL    string
	httpClient *http.Client
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func rejectRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func isValidTicker(ticker string) bool {
	if ticker == "" || ticker == "." || ticker == ".." || len(ticker) > 32 {
		return false
	}
	for _, r := range ticker {
		if unicode.IsSpace(r) || r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// NewPaperExecutor constructs a PaperExecutor using config or ALPACA_API_KEY_ID / ALPACA_API_SECRET env vars.
func NewPaperExecutor(cfg Config) (*PaperExecutor, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = PaperBaseURL
	}
	// Guard against accidental live-trading or non-paper endpoint configuration.
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, fmt.Errorf("invalid Alpaca endpoint %q", base)
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	isPaper := scheme == "https" && host == "paper-api.alpaca.markets"
	isLoopback := (scheme == "http" || scheme == "https") && isLoopbackHost(host)
	if !isPaper && !isLoopback {
		return nil, fmt.Errorf("refusing non-paper Alpaca endpoint %q: paper trading only", base)
	}
	var hc *http.Client
	if cfg.HTTPClient == nil {
		hc = &http.Client{Timeout: 15 * time.Second, CheckRedirect: rejectRedirects}
	} else {
		cp := *cfg.HTTPClient
		cp.CheckRedirect = rejectRedirects
		hc = &cp
	}
	return &PaperExecutor{
		apiKeyID:   strings.TrimSpace(cfg.APIKeyID),
		apiSecret:  strings.TrimSpace(cfg.APISecret),
		baseURL:    base,
		httpClient: hc,
	}, nil
}

type orderRequestPayload struct {
	Symbol        string `json:"symbol"`
	Qty           string `json:"qty"`
	Side          string `json:"side"`
	Type          string `json:"type"`
	TimeInForce   string `json:"time_in_force"`
	ClientOrderID string `json:"client_order_id"`
	LimitPrice    string `json:"limit_price,omitempty"`
}

func (e *PaperExecutor) credentials() (string, string, error) {
	key := e.apiKeyID
	if key == "" {
		key = strings.TrimSpace(os.Getenv("ALPACA_API_KEY_ID"))
	}
	secret := e.apiSecret
	if secret == "" {
		secret = strings.TrimSpace(os.Getenv("ALPACA_API_SECRET"))
	}
	if key == "" || secret == "" {
		return "", "", fmt.Errorf("alpaca credentials not configured: set ALPACA_API_KEY_ID and ALPACA_API_SECRET")
	}
	return key, secret, nil
}

func buildOrderPayload(action *contracts.ProposedAction) (*orderRequestPayload, error) {
	if action == nil {
		return nil, fmt.Errorf("proposed action is nil")
	}
	if action.ActionID == "" || action.Ticker == "" || action.Quantity <= 0 {
		return nil, fmt.Errorf("malformed proposed action %q: ticker and positive quantity are required", action.ActionID)
	}
	if !isValidTicker(action.Ticker) {
		return nil, fmt.Errorf("invalid ticker %q", action.Ticker)
	}
	if action.Side != contracts.ActionSideBuy && action.Side != contracts.ActionSideSell {
		return nil, fmt.Errorf("unsupported trade side %q", action.Side)
	}

	payload := &orderRequestPayload{
		Symbol:        strings.ToUpper(action.Ticker),
		Qty:           strconv.FormatFloat(action.Quantity, 'f', -1, 64),
		Side:          string(action.Side),
		Type:          string(action.OrderType),
		TimeInForce:   "day",
		ClientOrderID: action.ActionID,
	}

	switch action.OrderType {
	case contracts.OrderTypeMarket:
	case contracts.OrderTypeLimit:
		if action.LimitPriceUSD == nil || *action.LimitPriceUSD <= 0 {
			return nil, fmt.Errorf("proposed action %s is a limit order without a positive limit_price_usd", action.ActionID)
		}
		payload.LimitPrice = strconv.FormatFloat(*action.LimitPriceUSD, 'f', -1, 64)
	default:
		return nil, fmt.Errorf("unsupported order_type %q", action.OrderType)
	}
	return payload, nil
}

// SubmitOrder submits an approved ProposedAction to Alpaca's paper-trading endpoint using
// configured credentials (or env vars in standalone tests) and client_order_id = action.ActionID.
func (e *PaperExecutor) SubmitOrder(ctx context.Context, action *contracts.ProposedAction) (*ExecutionResult, error) {
	key, secret, err := e.credentials()
	if err != nil {
		return nil, err
	}
	return e.SubmitOrderWithCredentials(ctx, action, Credentials{APIKeyID: key, APISecret: secret})
}

// SubmitOrderWithCredentials submits an approved ProposedAction using explicit per-user
// paper credentials. It never falls back to process environment variables.
func (e *PaperExecutor) SubmitOrderWithCredentials(ctx context.Context, action *contracts.ProposedAction, creds Credentials) (*ExecutionResult, error) {
	key := strings.TrimSpace(creds.APIKeyID)
	secret := strings.TrimSpace(creds.APISecret)
	if key == "" || secret == "" {
		return nil, fmt.Errorf("alpaca paper credentials are required")
	}
	payload, err := buildOrderPayload(action)
	if err != nil {
		return nil, err
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal Alpaca order request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/v2/orders", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("build Alpaca order request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("APCA-API-KEY-ID", key)
	req.Header.Set("APCA-API-SECRET-KEY", secret)

	slog.InfoContext(ctx, "submitting Alpaca paper order",
		"side", payload.Side, "qty", payload.Qty, "symbol", payload.Symbol, "client_order_id", payload.ClientOrderID)

	resp, err := e.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("alpaca submit order failed for %s: %w", action.ActionID, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read Alpaca order response for %s: %w", action.ActionID, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("alpaca API rejected order %s (status %d): %s", action.ActionID, resp.StatusCode, truncateUTF8(strings.TrimSpace(string(respBody)), maxErrorBodyBytes))
	}

	var parsed struct {
		ID            string `json:"id"`
		Status        string `json:"status"`
		ClientOrderID string `json:"client_order_id"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("decode Alpaca order response for %s: %w", action.ActionID, err)
	}
	if parsed.ID == "" {
		return nil, fmt.Errorf("alpaca order response missing id for %s", action.ActionID)
	}
	rawStatus := parsed.Status
	if rawStatus == "" {
		rawStatus = "unknown"
	}

	return &ExecutionResult{
		BrokerOrderID: parsed.ID,
		SubmittedAt:   time.Now().UTC(),
		ClientOrderID: action.ActionID,
		RawStatus:     rawStatus,
	}, nil
}

// VerifyCredentials validates user-supplied credentials against Alpaca's paper-trading
// GET /v2/account endpoint. Live-trading keys are rejected by the paper endpoint.
func (e *PaperExecutor) VerifyCredentials(ctx context.Context, creds Credentials) (*AccountInfo, error) {
	key := strings.TrimSpace(creds.APIKeyID)
	secret := strings.TrimSpace(creds.APISecret)
	if key == "" || secret == "" {
		return nil, fmt.Errorf("API key ID and API secret are required")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.baseURL+"/v2/account", nil)
	if err != nil {
		return nil, fmt.Errorf("build Alpaca account verification request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("APCA-API-KEY-ID", key)
	req.Header.Set("APCA-API-SECRET-KEY", secret)

	resp, err := e.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("verify Alpaca paper account: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("read Alpaca account response: %w", err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("alpaca paper API rejected these credentials (status %d) — make sure you are using a Paper Trading key, not a Live key", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("alpaca account check failed (status %d): %s", resp.StatusCode, truncateUTF8(strings.TrimSpace(string(respBody)), maxErrorBodyBytes))
	}

	var acct AccountInfo
	if err := json.Unmarshal(respBody, &acct); err != nil {
		return nil, fmt.Errorf("decode Alpaca account response: %w", err)
	}
	if strings.TrimSpace(acct.Status) == "" {
		return nil, fmt.Errorf("alpaca account response missing status")
	}
	upperStatus := strings.ToUpper(strings.TrimSpace(acct.Status))
	if upperStatus == "REJECTED" || upperStatus == "ACCOUNT_CLOSED" || upperStatus == "DISABLED" {
		return nil, fmt.Errorf("alpaca paper account is not active (status: %s)", acct.Status)
	}
	return &acct, nil
}
