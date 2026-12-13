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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/market"
)

type fakeReadStore struct {
	ips      map[string]*contracts.InvestmentPolicyStatement
	holdings map[string]*contracts.HoldingsSnapshot
	liabs    map[string]*contracts.LiabilitiesSnapshot
	profiles map[string]*contracts.UserProfile
	failAll  bool
}

func newFakeReadStore() *fakeReadStore {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	total := 100000.0
	cash := 5000.0
	thresh := 5.0
	aboveUSD := 1000.0
	return &fakeReadStore{
		ips: map[string]*contracts.InvestmentPolicyStatement{
			"demo_user": {
				IPSID:            "ips-1",
				UserID:           "demo_user",
				Version:          1,
				Status:           contracts.IPSStatusActive,
				EffectiveDate:    "2026-01-01",
				RiskTolerance:    contracts.RiskToleranceModerate,
				TimeHorizonYears: 10,
				TargetAllocation: []contracts.AllocationBand{
					{AssetClass: "US Equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 70},
					{AssetClass: "Fixed Income", TargetPercent: 30, MinPercent: 20, MaxPercent: 40},
					{AssetClass: "Cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
				},
				Constraints: contracts.Constraints{
					ConcentrationLimitPercent: 25.0,
					ExcludedTickers:           []string{"GME"},
					ExcludedSectors:           []string{"Energy"},
				},
				RebalancingRules:         &contracts.RebalancingRules{DriftThresholdPercent: &thresh},
				ApprovalRequiredAboveUSD: &aboveUSD,
				CreatedAt:                now,
			},
		},
		holdings: map[string]*contracts.HoldingsSnapshot{
			"demo_user": {
				UserID: "demo_user",
				AsOf:   now,
				Positions: []contracts.Position{
					{Ticker: "AAPL", Quantity: 400, AssetClass: "US Equity", MarketValueUSD: 60000},
					{Ticker: "MSFT", Quantity: 200, AssetClass: "US Equity", MarketValueUSD: 20000},
					{Ticker: "BND", Quantity: 150, AssetClass: "Fixed Income", MarketValueUSD: 15000},
				},
				CashUSD:       &cash,
				TotalValueUSD: &total,
			},
		},
		liabs: map[string]*contracts.LiabilitiesSnapshot{
			"demo_user": {UserID: "demo_user", AsOf: now, Liabilities: []contracts.Liability{}},
		},
		profiles: map[string]*contracts.UserProfile{
			"demo_user": {UserID: "demo_user", FullName: "Demo Investor"},
		},
	}
}

func (f *fakeReadStore) GetActiveIPS(_ context.Context, uid string) (*contracts.InvestmentPolicyStatement, error) {
	if f.failAll {
		return nil, errors.New("store error")
	}
	v, ok := f.ips[uid]
	if !ok {
		return nil, status.Error(codes.NotFound, "not found")
	}
	return v, nil
}

func (f *fakeReadStore) GetHoldings(_ context.Context, uid string) (*contracts.HoldingsSnapshot, error) {
	if f.failAll {
		return nil, errors.New("store error")
	}
	v, ok := f.holdings[uid]
	if !ok {
		return nil, status.Error(codes.NotFound, "not found")
	}
	return v, nil
}

func (f *fakeReadStore) GetLiabilities(_ context.Context, uid string) (*contracts.LiabilitiesSnapshot, error) {
	if f.failAll {
		return nil, errors.New("store error")
	}
	v, ok := f.liabs[uid]
	if !ok {
		return nil, status.Error(codes.NotFound, "not found")
	}
	return v, nil
}

func (f *fakeReadStore) GetUserProfile(_ context.Context, uid string) (*contracts.UserProfile, error) {
	if f.failAll {
		return nil, errors.New("store error")
	}
	v, ok := f.profiles[uid]
	if !ok {
		return nil, status.Error(codes.NotFound, "not found")
	}
	return v, nil
}

func postRPC(t *testing.T, handler http.Handler, payload any) (int, rpcResponse) {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal rpc payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	var resp rpcResponse
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode rpc response %q: %v", w.Body.String(), err)
		}
	}
	return w.Code, resp
}

func callToolAndDecode(t *testing.T, handler http.Handler, name string, args map[string]any) (toolCallResult, map[string]any) {
	t.Helper()
	code, resp := postRPC(t, handler, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	})
	if code != http.StatusOK || resp.Error != nil {
		t.Fatalf("tools/call %s failed: code=%d err=%+v", name, code, resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var tc toolCallResult
	if err := json.Unmarshal(raw, &tc); err != nil {
		t.Fatalf("unmarshal toolCallResult: %v", err)
	}
	var parsed map[string]any
	if !tc.IsError && len(tc.Content) > 0 {
		_ = json.Unmarshal([]byte(tc.Content[0].Text), &parsed)
	}
	return tc, parsed
}

func TestToolSpec_CompactAndFlatForAgentRegistry(t *testing.T) {
	srv := New(Dependencies{Store: newFakeReadStore()})
	spec := srv.ToolSpec()
	if len(spec.Tools) != 7 {
		t.Fatalf("expected 7 read-only tools, got %d", len(spec.Tools))
	}
	b, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal ToolSpec: %v", err)
	}
	if len(b) >= MaxAgentRegistrySpecBytes {
		t.Fatalf("ToolSpec size %d bytes exceeds Agent Registry 10KB limit (%d)", len(b), MaxAgentRegistrySpecBytes)
	}
	if strings.Contains(string(b), "$defs") || strings.Contains(string(b), "$ref") {
		t.Fatal("ToolSpec must use flat schemas without $defs/$ref")
	}
}

func TestMCPProtocolLifecycleAndHealth(t *testing.T) {
	srv := New(Dependencies{Store: newFakeReadStore()})
	h := srv.Handler()

	// Health
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"read_only":true`) {
		t.Fatalf("unexpected /health: %d %s", w.Code, w.Body.String())
	}

	// initialize
	code, resp := postRPC(t, h, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if code != http.StatusOK || resp.Error != nil {
		t.Fatalf("initialize failed: %d %+v", code, resp)
	}

	// notifications/initialized
	code, _ = postRPC(t, h, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if code != http.StatusAccepted {
		t.Fatalf("expected 202 for notification, got %d", code)
	}

	// ping
	code, resp = postRPC(t, h, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"})
	if code != http.StatusOK || resp.Error != nil {
		t.Fatalf("ping failed: %d %+v", code, resp)
	}

	// tools/list
	code, resp = postRPC(t, h, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"})
	if code != http.StatusOK || resp.Error != nil {
		t.Fatalf("tools/list failed: %d %+v", code, resp)
	}

	// unknown method
	_, resp = postRPC(t, h, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "resources/write"})
	if resp.Error == nil || resp.Error.Code != -32601 {
		t.Fatalf("expected -32601 method not found, got %+v", resp)
	}
}

func TestMCPReadOnlyTools(t *testing.T) {
	srv := New(Dependencies{
		Store:        newFakeReadStore(),
		Fundamentals: market.NewMockFundamentalsProvider(nil),
	})
	h := srv.Handler()

	t.Run("get_portfolio_snapshot", func(t *testing.T) {
		tc, out := callToolAndDecode(t, h, "get_portfolio_snapshot", map[string]any{"user_id": "demo_user"})
		if tc.IsError || out["active_ips"] == nil || out["holdings"] == nil {
			t.Fatalf("unexpected snapshot result: %+v", tc)
		}
	})

	t.Run("calculate_portfolio_drift", func(t *testing.T) {
		tc, out := callToolAndDecode(t, h, "calculate_portfolio_drift", map[string]any{"user_id": "demo_user"})
		if tc.IsError || out["rebalance_recommended"] != true {
			t.Fatalf("expected rebalance_recommended=true, got %+v", tc)
		}
	})

	t.Run("draft_rebalance_action", func(t *testing.T) {
		tc, out := callToolAndDecode(t, h, "draft_rebalance_action", map[string]any{"user_id": "demo_user", "session_id": "s1"})
		if tc.IsError || out["action_warranted"] != true {
			t.Fatalf("expected drafted action, got %+v", tc)
		}
		pa := out["proposed_action"].(map[string]any)
		if pa["status"] != "drafted" || pa["ticker"] != "AAPL" || pa["side"] != "sell" {
			t.Fatalf("unexpected proposed_action: %+v", pa)
		}
	})

	t.Run("analyze_equity", func(t *testing.T) {
		tc, out := callToolAndDecode(t, h, "analyze_equity", map[string]any{"ticker": "AAPL"})
		if tc.IsError || out["ticker"] != "AAPL" || out["valuation_verdict"] == nil {
			t.Fatalf("unexpected analyze_equity result: %+v", tc)
		}
	})

	t.Run("assess_suitability", func(t *testing.T) {
		tc, out := callToolAndDecode(t, h, "assess_suitability", map[string]any{"ticker": "AAPL", "user_id": "demo_user"})
		if tc.IsError || out["recommendation"] == nil {
			t.Fatalf("unexpected assess_suitability result: %+v", tc)
		}
	})

	t.Run("calculate_spending_metrics", func(t *testing.T) {
		tc, out := callToolAndDecode(t, h, "calculate_spending_metrics", map[string]any{
			"total_income_usd":             10000,
			"total_outflow_usd":            6000,
			"cash_usd":                     15000,
			"average_monthly_expenses_usd": 3000,
			"current_month_spend_usd":      500,
			"trailing_3mo_avg_usd":         300,
		})
		if tc.IsError || out["is_anomalous"] != true || out["savings_rate"] != 0.4 || out["reserve_months"] != 5.0 {
			t.Fatalf("unexpected spending metrics: %+v", tc)
		}
	})

	t.Run("evaluate_ips_rules blocks excluded ticker and approves compliant sell", func(t *testing.T) {
		tcFail, outFail := callToolAndDecode(t, h, "evaluate_ips_rules", map[string]any{
			"user_id": "demo_user", "ticker": "GME", "side": "buy", "estimated_value_usd": 500,
		})
		if tcFail.IsError || outFail["overall_pass"] != false || outFail["requires_human_approval"] != true {
			t.Fatalf("expected GME rejected, got %+v", tcFail)
		}

		tcPass, outPass := callToolAndDecode(t, h, "evaluate_ips_rules", map[string]any{
			"user_id": "demo_user", "ticker": "AAPL", "side": "sell", "estimated_value_usd": 2000,
		})
		if tcPass.IsError || outPass["overall_pass"] != true || outPass["requires_human_approval"] != true {
			t.Fatalf("expected AAPL trim pass + require approval >$1000, got %+v", tcPass)
		}
	})

	t.Run("invalid user_id and unknown tool return isError", func(t *testing.T) {
		tc, _ := callToolAndDecode(t, h, "get_portfolio_snapshot", map[string]any{"user_id": "../bad"})
		if !tc.IsError {
			t.Fatal("expected error for invalid user_id")
		}
		tc2, _ := callToolAndDecode(t, h, "execute_trade", nil)
		if !tc2.IsError {
			t.Fatal("expected error for nonexistent write tool")
		}
	})

	t.Run("direct trade draft and error paths", func(t *testing.T) {
		// Direct valid trade draft
		tc, out := callToolAndDecode(t, h, "draft_rebalance_action", map[string]any{
			"user_id": "demo_user", "ticker": "NVDA", "side": "buy", "quantity": 10,
		})
		if tc.IsError || out["action_warranted"] != true {
			t.Fatalf("expected direct NVDA buy draft, got %+v", tc)
		}

		// Excluded ticker draft fails
		tcEx, _ := callToolAndDecode(t, h, "draft_rebalance_action", map[string]any{
			"user_id": "demo_user", "ticker": "GME", "side": "buy", "quantity": 1,
		})
		if !tcEx.IsError {
			t.Fatal("expected excluded ticker draft error")
		}

		// analyze_equity missing ticker
		tcEq, _ := callToolAndDecode(t, h, "analyze_equity", map[string]any{"ticker": ""})
		if !tcEq.IsError {
			t.Fatal("expected error for empty ticker")
		}

		// evaluate_ips_rules invalid side
		tcSide, _ := callToolAndDecode(t, h, "evaluate_ips_rules", map[string]any{
			"ticker": "AAPL", "side": "short", "estimated_value_usd": 100,
		})
		if !tcSide.IsError {
			t.Fatal("expected error for invalid side")
		}

		// zero expenses spending metrics (avoids +Inf JSON marshal failure)
		tcInf, outInf := callToolAndDecode(t, h, "calculate_spending_metrics", map[string]any{
			"cash_usd": 5000, "average_monthly_expenses_usd": 0,
		})
		if tcInf.IsError || outInf["reserve_months"] != nil {
			t.Fatalf("expected nil reserve_months for zero expenses, got %+v", tcInf)
		}

		// invalid JSON body and invalid tools/call params
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader("{bad"))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if !strings.Contains(w.Body.String(), "-32700") {
			t.Fatalf("expected -32700 parse error, got %s", w.Body.String())
		}
		_, resp := postRPC(t, h, map[string]any{"jsonrpc": "2.0", "id": 9, "method": "tools/call", "params": map[string]any{}})
		if resp.Error == nil || resp.Error.Code != -32602 {
			t.Fatalf("expected -32602 invalid params, got %+v", resp)
		}
	})

	t.Run("missing store and failing store return isError", func(t *testing.T) {
		noStoreH := New(Dependencies{}).Handler()
		tc, _ := callToolAndDecode(t, noStoreH, "get_portfolio_snapshot", map[string]any{"user_id": "demo_user"})
		if !tc.IsError {
			t.Fatal("expected error when store is nil")
		}

		failStore := newFakeReadStore()
		failStore.failAll = true
		failH := New(Dependencies{Store: failStore}).Handler()
		tc2, _ := callToolAndDecode(t, failH, "calculate_portfolio_drift", map[string]any{"user_id": "demo_user"})
		if !tc2.IsError {
			t.Fatal("expected error when store fails")
		}
		tc3, _ := callToolAndDecode(t, failH, "get_portfolio_snapshot", map[string]any{"user_id": "demo_user"})
		if !tc3.IsError {
			t.Fatal("expected error when snapshot store fails")
		}
	})
}
