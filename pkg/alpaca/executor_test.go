package alpaca

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
)

func sampleOrderAction(orderType contracts.OrderType, limitPrice *float64) *contracts.ProposedAction {
	return &contracts.ProposedAction{
		ActionID:      "act-123",
		SessionID:     "sess-1",
		Type:          contracts.ActionTypeTrade,
		Ticker:        "aapl",
		Side:          contracts.ActionSideBuy,
		Quantity:      10.5,
		OrderType:     orderType,
		LimitPriceUSD: limitPrice,
		Rationale:     "rebalance",
		Status:        contracts.ActionStatusApproved,
		CreatedAt:     time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestNewPaperExecutor_RejectsLiveEndpoint(t *testing.T) {
	if _, err := NewPaperExecutor(Config{BaseURL: "https://api.alpaca.markets"}); err == nil {
		t.Fatal("expected live Alpaca endpoint to be rejected")
	}
	if _, err := NewPaperExecutor(Config{BaseURL: PaperBaseURL}); err != nil {
		t.Fatalf("expected paper endpoint to succeed, got %v", err)
	}
}

func TestPaperExecutor_SubmitOrder(t *testing.T) {
	t.Run("market order succeeds with idempotent client_order_id", func(t *testing.T) {
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v2/orders" || r.Method != http.MethodPost {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("APCA-API-KEY-ID") != "pk" || r.Header.Get("APCA-API-SECRET-KEY") != "ps" {
				t.Errorf("missing auth headers")
			}
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = w.Write([]byte(`{"id":"ord-999","status":"accepted","client_order_id":"act-123"}`))
		}))
		defer srv.Close()

		exec, err := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: srv.URL, HTTPClient: srv.Client()})
		if err != nil {
			t.Fatalf("NewPaperExecutor failed: %v", err)
		}
		res, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil))
		if err != nil {
			t.Fatalf("SubmitOrder failed: %v", err)
		}
		if res.BrokerOrderID != "ord-999" || res.ClientOrderID != "act-123" || res.RawStatus != "accepted" {
			t.Fatalf("unexpected ExecutionResult: %+v", res)
		}
		if got["symbol"] != "AAPL" || got["qty"] != "10.5" || got["client_order_id"] != "act-123" || got["time_in_force"] != "day" {
			t.Errorf("unexpected payload sent to Alpaca: %+v", got)
		}
	})

	t.Run("limit order includes limit_price", func(t *testing.T) {
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = w.Write([]byte(`{"id":"ord-1000","status":"new","client_order_id":"act-123"}`))
		}))
		defer srv.Close()

		exec, _ := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: srv.URL, HTTPClient: srv.Client()})
		lp := 155.25
		if _, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeLimit, &lp)); err != nil {
			t.Fatalf("limit order failed: %v", err)
		}
		if got["limit_price"] != "155.25" || got["type"] != "limit" {
			t.Errorf("expected limit_price=155.25, got %+v", got)
		}
	})

	t.Run("limit order without limit_price_usd fails", func(t *testing.T) {
		exec, _ := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: "http://127.0.0.1"})
		if _, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeLimit, nil)); err == nil || !strings.Contains(err.Error(), "limit_price_usd") {
			t.Fatalf("expected missing limit_price_usd error, got %v", err)
		}
	})

	t.Run("missing credentials fails", func(t *testing.T) {
		t.Setenv("ALPACA_API_KEY_ID", "")
		t.Setenv("ALPACA_API_SECRET", "")
		exec, _ := NewPaperExecutor(Config{BaseURL: "http://127.0.0.1"})
		if _, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil)); err == nil {
			t.Fatal("expected missing credentials error")
		}
	})

	t.Run("upstream HTTP 422 returns wrapped error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"insufficient buying power"}`))
		}))
		defer srv.Close()

		exec, _ := NewPaperExecutor(Config{APIKeyID: "pk", APISecret: "ps", BaseURL: srv.URL, HTTPClient: srv.Client()})
		_, err := exec.SubmitOrder(context.Background(), sampleOrderAction(contracts.OrderTypeMarket, nil))
		if err == nil || !strings.Contains(err.Error(), "insufficient buying power") {
			t.Fatalf("expected buying power error, got %v", err)
		}
	})
}
