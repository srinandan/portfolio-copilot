package alpaca

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"portfolio-copilot/pkg/contracts"
)

// PaperBaseURL is Alpaca's paper-trading API endpoint. Live trading is never supported.
const PaperBaseURL = "https://paper-api.alpaca.markets"

// ExecutionResult captures the broker confirmation returned after order submission.
type ExecutionResult struct {
	BrokerOrderID string    `json:"broker_order_id"`
	SubmittedAt   time.Time `json:"submitted_at"`
	ClientOrderID string    `json:"client_order_id"`
	RawStatus     string    `json:"raw_status"`
}

// Executor submits approved trades to a paper brokerage.
type Executor interface {
	SubmitOrder(ctx context.Context, action *contracts.ProposedAction) (*ExecutionResult, error)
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

// NewPaperExecutor constructs a PaperExecutor using config or ALPACA_API_KEY_ID / ALPACA_API_SECRET env vars.
func NewPaperExecutor(cfg Config) (*PaperExecutor, error) {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = PaperBaseURL
	}
	// Guard against accidental live-trading endpoint configuration.
	if strings.Contains(strings.ToLower(base), "api.alpaca.markets") && !strings.Contains(strings.ToLower(base), "paper-api.alpaca.markets") {
		return nil, fmt.Errorf("refusing non-paper Alpaca endpoint %q: paper trading only", base)
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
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
		return "", "", fmt.Errorf("Alpaca credentials not configured: set ALPACA_API_KEY_ID and ALPACA_API_SECRET")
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
// client_order_id = action.ActionID for idempotency.
func (e *PaperExecutor) SubmitOrder(ctx context.Context, action *contracts.ProposedAction) (*ExecutionResult, error) {
	key, secret, err := e.credentials()
	if err != nil {
		return nil, err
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
		return nil, fmt.Errorf("Alpaca submit order failed for %s: %w", action.ActionID, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read Alpaca order response for %s: %w", action.ActionID, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Alpaca API rejected order %s (status %d): %s", action.ActionID, resp.StatusCode, strings.TrimSpace(string(respBody)))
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
		return nil, fmt.Errorf("Alpaca order response missing id for %s", action.ActionID)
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
