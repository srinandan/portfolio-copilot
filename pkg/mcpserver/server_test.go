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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"portfolio-copilot/pkg/brokercrypto"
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
	if len(spec.Tools) != 6 {
		t.Fatalf("expected 6 read-only advisory tools, got %d", len(spec.Tools))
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
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"read_only":true`) || !strings.Contains(w.Body.String(), `"mode":"advisory"`) {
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

	t.Run("calculate_spending_metrics is not exposed in advisory mode", func(t *testing.T) {
		tc, _ := callToolAndDecode(t, h, "calculate_spending_metrics", map[string]any{
			"total_income_usd": 10000, "total_outflow_usd": 6000,
		})
		if !tc.IsError || !strings.Contains(tc.Content[0].Text, "unknown tool") {
			t.Fatalf("expected unknown tool error in advisory mode, got %+v", tc)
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

type stubFundamentals struct {
	snap *contracts.FundamentalsSnapshot
	err  error
}

func (s stubFundamentals) GetFundamentals(_ context.Context, _ string) (*contracts.FundamentalsSnapshot, error) {
	return s.snap, s.err
}

type stubQuotes struct {
	price float64
	err   error
}

func (s stubQuotes) GetQuote(_ context.Context, _ string) (float64, error) {
	return s.price, s.err
}

func TestServer_AdvisoryFailClosedMarketData(t *testing.T) {
	t.Setenv("ALPACA_API_KEY_ID", "")
	t.Setenv("ALPACA_API_SECRET", "")

	t.Run("EnforceOBOAuth does not install default mock providers", func(t *testing.T) {
		srv := New(Dependencies{
			Store:          newFakeReadStore(),
			EnforceOBOAuth: true,
			TokenVerifier: stubVerifier{tokens: map[string]CallerPrincipal{
				"tok": {Sub: "demo_user", Email: "demo@example.com"},
			}},
		})
		if srv.fundamentals != nil {
			t.Fatalf("expected nil fundamentals when EnforceOBOAuth=true, got %T", srv.fundamentals)
		}
		if _, err := srv.computeAssessment(context.Background(), "NVDA"); err == nil {
			t.Fatal("expected computeAssessment error when fundamentals provider is nil")
		}
	})

	t.Run("draft_rebalance_action returns sanitized quote error instead of mock fallback", func(t *testing.T) {
		srv := New(Dependencies{
			Store:        newFakeReadStore(),
			Fundamentals: market.NewMockFundamentalsProvider(nil),
			Quotes:       stubQuotes{err: errors.New("internal upstream detail")},
		})
		tc, _ := callToolAndDecode(t, srv.Handler(), "draft_rebalance_action", map[string]any{
			"user_id": "demo_user", "ticker": "NVDA", "side": "buy", "quantity": 5,
		})
		if !tc.IsError || !strings.Contains(tc.Content[0].Text, "live market quote is temporarily unavailable") || strings.Contains(tc.Content[0].Text, "internal upstream detail") {
			t.Fatalf("expected sanitized quote error without mock fallback, got %+v", tc)
		}
	})

	t.Run("computeAssessment applies live quote and omits price on quote error", func(t *testing.T) {
		mockSnap, err := market.NewMockFundamentalsProvider(nil).GetFundamentals(context.Background(), "NVDA")
		if err != nil {
			t.Fatalf("build base snapshot: %v", err)
		}
		baseSnap := *mockSnap
		baseSnap.LatestPriceUSD = nil
		baseSnap.Source = contracts.FundamentalsSourceSECEdgar

		withQuote := New(Dependencies{
			Fundamentals: stubFundamentals{snap: &baseSnap},
			Quotes:       stubQuotes{price: 142.5},
		})
		got, err := withQuote.computeAssessment(context.Background(), "NVDA")
		if err != nil {
			t.Fatalf("computeAssessment with live quote failed: %v", err)
		}
		if got.DCF == nil || got.DCF.CurrentPriceUSD == nil || *got.DCF.CurrentPriceUSD != 142.5 {
			t.Fatalf("DCF.CurrentPriceUSD = %+v, want 142.5", got.DCF)
		}
		if got.DataSource != string(contracts.FundamentalsSourceSECEdgar) {
			t.Fatalf("DataSource = %q, want sec_edgar", got.DataSource)
		}

		noQuote := New(Dependencies{
			Fundamentals: stubFundamentals{snap: &baseSnap},
			Quotes:       stubQuotes{err: errors.New("upstream 503")},
		})
		gotNoQuote, err := noQuote.computeAssessment(context.Background(), "NVDA")
		if err != nil {
			t.Fatalf("computeAssessment without quote failed: %v", err)
		}
		if gotNoQuote.DCF != nil && gotNoQuote.DCF.CurrentPriceUSD != nil {
			t.Fatalf("expected nil DCF.CurrentPriceUSD when quote fails, got %v", *gotNoQuote.DCF.CurrentPriceUSD)
		}
	})
}

type stubBrokerCreds struct {
	mu             sync.Mutex
	records        map[string]*contracts.BrokerCredentialRecord
	err            error
	requestedUsers []string
}

func (s *stubBrokerCreds) GetBrokerCredentials(_ context.Context, userID string) (*contracts.BrokerCredentialRecord, error) {
	s.mu.Lock()
	s.requestedUsers = append(s.requestedUsers, userID)
	s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	rec, ok := s.records[userID]
	if !ok {
		return nil, status.Error(codes.NotFound, "not found")
	}
	return rec, nil
}

func (s *stubBrokerCreds) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requestedUsers)
}

type stubBrokerDecrypter struct {
	mu    sync.Mutex
	creds map[string]brokercrypto.Credentials
	err   error
	calls int
}

func (s *stubBrokerDecrypter) Decrypt(_ context.Context, userID, ciphertextB64 string) (brokercrypto.Credentials, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if s.err != nil {
		return brokercrypto.Credentials{}, s.err
	}
	c, ok := s.creds[userID+":"+ciphertextB64]
	if !ok {
		return brokercrypto.Credentials{}, errors.New("aad mismatch")
	}
	return c, nil
}

type stubCredentialedQuotes struct {
	fallbackPrice float64
	fallbackErr   error
	fallbackCalls int
	gotKey        string
	gotSecret     string
	byoPrice      float64
	byoErr        error
	byoCalls      int
}

func (s *stubCredentialedQuotes) GetQuote(_ context.Context, _ string) (float64, error) {
	s.fallbackCalls++
	return s.fallbackPrice, s.fallbackErr
}

func (s *stubCredentialedQuotes) GetQuoteWithCredentials(_ context.Context, _, key, secret string) (float64, error) {
	s.byoCalls++
	s.gotKey = key
	s.gotSecret = secret
	return s.byoPrice, s.byoErr
}

type funcTokenVerifier func(context.Context, string) (CallerPrincipal, error)

func (f funcTokenVerifier) VerifyAccessToken(ctx context.Context, token string) (CallerPrincipal, error) {
	return f(ctx, token)
}

func newTestSECSnapshot(t *testing.T, ticker string) *contracts.FundamentalsSnapshot {
	t.Helper()
	mockSnap, err := market.NewMockFundamentalsProvider(nil).GetFundamentals(context.Background(), ticker)
	if err != nil {
		t.Fatalf("build snapshot: %v", err)
	}
	baseSnap := *mockSnap
	baseSnap.LatestPriceUSD = nil
	baseSnap.Source = contracts.FundamentalsSourceSECEdgar
	return &baseSnap
}

func TestServer_PerUserAlpacaQuoteCredentials(t *testing.T) {
	newCredsStore := func() *stubBrokerCreds {
		return &stubBrokerCreds{
			records: map[string]*contracts.BrokerCredentialRecord{
				"user_alice": {UserID: "user_alice", EncryptedPayload: "ct-alice"},
				"user_bob":   {UserID: "user_bob", EncryptedPayload: "ct-bob"},
			},
		}
	}
	newDecrypter := func() *stubBrokerDecrypter {
		return &stubBrokerDecrypter{
			creds: map[string]brokercrypto.Credentials{
				"user_alice:ct-alice": {APIKeyID: "PKALICE", APISecret: "SECALICE"},
				"user_bob:ct-bob":     {APIKeyID: "PKBOB", APISecret: "SECBOB"},
			},
		}
	}

	t.Run("uses verified caller BYO Alpaca key for quotes", func(t *testing.T) {
		q := &stubCredentialedQuotes{byoPrice: 188.25, fallbackErr: errors.New("must not use fallback")}
		srv := New(Dependencies{
			Fundamentals:    stubFundamentals{snap: newTestSECSnapshot(t, "NVDA")},
			Quotes:          q,
			BrokerCreds:     newCredsStore(),
			BrokerDecrypter: newDecrypter(),
		})
		ctx := withCallerPrincipal(context.Background(), CallerPrincipal{Sub: "user_alice", Email: "alice@example.com"})
		got, err := srv.computeAssessment(ctx, "NVDA")
		if err != nil {
			t.Fatalf("computeAssessment failed: %v", err)
		}
		if q.gotKey != "PKALICE" || q.gotSecret != "SECALICE" {
			t.Fatalf("used credentials (%q, %q), want Alice's key", q.gotKey, q.gotSecret)
		}
		if got.DCF == nil || got.DCF.CurrentPriceUSD == nil || *got.DCF.CurrentPriceUSD != 188.25 {
			t.Fatalf("DCF.CurrentPriceUSD = %+v, want 188.25", got.DCF)
		}
	})

	t.Run("falls back to default quote client when caller has no stored key", func(t *testing.T) {
		q := &stubCredentialedQuotes{fallbackErr: market.ErrQuoteCredentialsRequired}
		srv := New(Dependencies{
			Quotes:          q,
			BrokerCreds:     newCredsStore(),
			BrokerDecrypter: newDecrypter(),
		})
		ctx := withCallerPrincipal(context.Background(), CallerPrincipal{Sub: "user_unconnected"})
		if _, err := srv.fetchQuoteForCaller(ctx, "NVDA"); err == nil || !strings.Contains(err.Error(), "live market quote unavailable") {
			t.Fatalf("expected fallback error for unconnected user, got %v", err)
		}
	})

	t.Run("fails closed without fallback or raw error leakage when KMS decrypt or store read fails", func(t *testing.T) {
		ctx := withCallerPrincipal(context.Background(), CallerPrincipal{Sub: "user_alice"})

		qDec := &stubCredentialedQuotes{fallbackPrice: 999.0}
		badDecrypt := New(Dependencies{
			Quotes:          qDec,
			BrokerCreds:     newCredsStore(),
			BrokerDecrypter: &stubBrokerDecrypter{err: errors.New("kms denied internal-project-123")},
		})
		if _, err := badDecrypt.fetchQuoteForCaller(ctx, "NVDA"); err == nil || !strings.Contains(err.Error(), "could not be decrypted") || strings.Contains(err.Error(), "internal-project-123") {
			t.Fatalf("expected sanitized decrypt error, got %v", err)
		}
		if qDec.fallbackCalls != 0 {
			t.Fatalf("expected zero fallback calls on decrypt failure, got %d", qDec.fallbackCalls)
		}

		qStore := &stubCredentialedQuotes{fallbackPrice: 999.0}
		badStore := New(Dependencies{
			Quotes:          qStore,
			BrokerCreds:     &stubBrokerCreds{err: errors.New("rpc error: code = PermissionDenied desc = firestore-secret-path")},
			BrokerDecrypter: newDecrypter(),
		})
		if _, err := badStore.fetchQuoteForCaller(ctx, "NVDA"); err == nil || !strings.Contains(err.Error(), "failed to load stored Alpaca paper credentials") || strings.Contains(err.Error(), "firestore-secret-path") {
			t.Fatalf("expected sanitized store error without raw text, got %v", err)
		}
		if qStore.fallbackCalls != 0 {
			t.Fatalf("expected zero fallback calls on store failure, got %d", qStore.fallbackCalls)
		}
	})

	t.Run("sanitizes upstream Alpaca quote errors and never falls back", func(t *testing.T) {
		cases := []struct {
			name        string
			byoErr      error
			wantContain string
			wantAbsent  string
		}{
			{"unauthorized", &market.QuoteStatusError{StatusCode: http.StatusUnauthorized}, "rejected (status 401)", "SECALICE"},
			{"rate limited", &market.QuoteStatusError{StatusCode: http.StatusTooManyRequests}, "rate limit reached", "SECALICE"},
			{"not found", &market.QuoteStatusError{StatusCode: http.StatusNotFound}, "no live market quote found for NVDA", ""},
			{"server error", &market.QuoteStatusError{StatusCode: http.StatusBadGateway}, "upstream status 502", ""},
			{"transport error", errors.New("Get https://data.alpaca.markets: dial tcp 10.0.0.5:443: i/o timeout SECALICE"), "temporarily unavailable", "10.0.0.5"},
		}
		ctx := withCallerPrincipal(context.Background(), CallerPrincipal{Sub: "user_alice"})
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				q := &stubCredentialedQuotes{byoErr: tc.byoErr, fallbackPrice: 999.0}
				srv := New(Dependencies{
					Quotes:          q,
					BrokerCreds:     newCredsStore(),
					BrokerDecrypter: newDecrypter(),
				})
				_, err := srv.fetchQuoteForCaller(ctx, "NVDA")
				if err == nil || !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantContain)
				}
				if tc.wantAbsent != "" && strings.Contains(err.Error(), tc.wantAbsent) {
					t.Fatalf("err = %v leaked %q", err, tc.wantAbsent)
				}
				if q.fallbackCalls != 0 {
					t.Fatalf("fallbackCalls = %d, want 0", q.fallbackCalls)
				}
			})
		}
	})

	t.Run("skips Firestore and KMS when unauthenticated or using headless reviewer scope claims", func(t *testing.T) {
		creds := newCredsStore()
		dec := newDecrypter()
		q := &stubCredentialedQuotes{fallbackPrice: 150.0}
		srv := New(Dependencies{
			EnforceOBOAuth:  false,
			Quotes:          q,
			BrokerCreds:     creds,
			BrokerDecrypter: dec,
		})
		if price, err := srv.fetchQuoteForCaller(context.Background(), "NVDA"); err != nil || price != 150.0 {
			t.Fatalf("unauthenticated fetch = (%v, %v), want (150, nil)", price, err)
		}
		headlessCtx := withCallerPrincipal(context.Background(), CallerPrincipal{Sub: "user_alice"})
		headlessCtx = withScopeClaims(headlessCtx, ScopeClaims{Sub: "user_alice", Tools: ReviewerAllowedTools})
		if price, err := srv.fetchQuoteForCaller(headlessCtx, "NVDA"); err != nil || price != 150.0 {
			t.Fatalf("headless fetch = (%v, %v), want (150, nil)", price, err)
		}
		if creds.callCount() != 0 || dec.calls != 0 {
			t.Fatalf("expected zero credential reads/decrypts, got reads=%d decrypts=%d", creds.callCount(), dec.calls)
		}
	})

	t.Run("rejects invalid tickers before touching Firestore or KMS", func(t *testing.T) {
		creds := newCredsStore()
		dec := newDecrypter()
		srv := New(Dependencies{
			Quotes:          &stubCredentialedQuotes{byoPrice: 100.0},
			BrokerCreds:     creds,
			BrokerDecrypter: dec,
		})
		ctx := withCallerPrincipal(context.Background(), CallerPrincipal{Sub: "user_alice"})
		longTicker := strings.Repeat("A", 500)
		for _, bad := range []string{"", ".", "..", "../x", "AA PL", "AAPL?x=1", "AAPL#frag", longTicker} {
			_, err := srv.fetchQuoteForCaller(ctx, bad)
			if err == nil {
				t.Errorf("fetchQuoteForCaller(%q) = nil error, want rejection", bad)
			}
			if bad == longTicker && len(err.Error()) > 100 {
				t.Errorf("oversized ticker error was not truncated: len=%d", len(err.Error()))
			}
		}
		if creds.callCount() != 0 || dec.calls != 0 {
			t.Fatalf("expected zero credential reads/decrypts on invalid tickers, got reads=%d decrypts=%d", creds.callCount(), dec.calls)
		}
	})

	t.Run("HTTP MCP rejects or ignores spoofed user_id and never reads another tenant's broker key", func(t *testing.T) {
		creds := newCredsStore()
		q := &stubCredentialedQuotes{byoPrice: 200.0}
		rs := newFakeReadStore()
		rs.ips["user_alice"] = rs.ips["demo_user"]
		rs.holdings["user_alice"] = rs.holdings["demo_user"]
		srv := New(Dependencies{
			EnforceOBOAuth:  true,
			TokenVerifier:   funcTokenVerifier(func(context.Context, string) (CallerPrincipal, error) { return CallerPrincipal{Sub: "user_alice"}, nil }),
			Store:           rs,
			Fundamentals:    stubFundamentals{snap: newTestSECSnapshot(t, "NVDA")},
			Quotes:          q,
			BrokerCreds:     creds,
			BrokerDecrypter: newDecrypter(),
		})
		callTool := func(name string, args map[string]any) {
			body, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "tools/call",
				"params":  map[string]any{"name": name, "arguments": args},
			})
			req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer alice-token")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("tool %s HTTP status = %d, want 200 (%s)", name, rec.Code, rec.Body.String())
			}
		}
		callTool("analyze_equity", map[string]any{"ticker": "NVDA", "user_id": "user_bob"})
		callTool("assess_suitability", map[string]any{"ticker": "NVDA", "user_id": "user_bob"})
		callTool("draft_rebalance_action", map[string]any{"ticker": "NVDA", "side": "buy", "quantity": 1, "user_id": "user_bob"})
		for _, uid := range creds.requestedUsers {
			if uid != "user_alice" {
				t.Fatalf("BrokerCreds fetched unexpected user %q (all: %v)", uid, creds.requestedUsers)
			}
		}
	})

	t.Run("caches quotes per caller with TTL and enforces per-caller rate limit", func(t *testing.T) {
		now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
		dec := newDecrypter()
		q := &stubCredentialedQuotes{byoPrice: 123.45}
		srv := New(Dependencies{
			Now:             func() time.Time { return now },
			Quotes:          q,
			BrokerCreds:     newCredsStore(),
			BrokerDecrypter: dec,
		})
		alice := withCallerPrincipal(context.Background(), CallerPrincipal{Sub: "user_alice"})
		bob := withCallerPrincipal(context.Background(), CallerPrincipal{Sub: "user_bob"})

		if _, err := srv.fetchQuoteForCaller(alice, "NVDA"); err != nil {
			t.Fatalf("first alice fetch: %v", err)
		}
		if _, err := srv.fetchQuoteForCaller(alice, "NVDA"); err != nil {
			t.Fatalf("cached alice fetch: %v", err)
		}
		if q.byoCalls != 1 || dec.calls != 1 {
			t.Fatalf("expected cache hit (1 call), got quotes=%d decrypts=%d", q.byoCalls, dec.calls)
		}
		// Bob does not share Alice's cache entry.
		if _, err := srv.fetchQuoteForCaller(bob, "NVDA"); err != nil {
			t.Fatalf("bob fetch: %v", err)
		}
		if q.byoCalls != 2 || q.gotKey != "PKBOB" {
			t.Fatalf("expected separate cache for Bob, got calls=%d key=%q", q.byoCalls, q.gotKey)
		}
		// Advance past TTL: Alice fetches again.
		now = now.Add(defaultQuoteCacheTTL + time.Second)
		if _, err := srv.fetchQuoteForCaller(alice, "NVDA"); err != nil {
			t.Fatalf("post-TTL alice fetch: %v", err)
		}
		if q.byoCalls != 3 {
			t.Fatalf("expected post-TTL fetch (3 calls), got %d", q.byoCalls)
		}
		// Exhaust Alice's per-minute limit (2 uncached calls already in window).
		for i := 2; i < defaultQuoteRateLimit; i++ {
			if _, err := srv.fetchQuoteForCaller(alice, fmt.Sprintf("T%d", i)); err != nil {
				t.Fatalf("alice call %d failed unexpectedly: %v", i, err)
			}
		}
		if _, err := srv.fetchQuoteForCaller(alice, "TOVER"); err == nil || !strings.Contains(err.Error(), "rate limit exceeded") {
			t.Fatalf("expected rate limit error for Alice, got %v", err)
		}
		// Bob remains unaffected.
		if _, err := srv.fetchQuoteForCaller(bob, "MSFT"); err != nil {
			t.Fatalf("expected Bob unaffected by Alice's rate limit, got %v", err)
		}
	})

	t.Run("spending mode never retains broker credential reader or decrypter", func(t *testing.T) {
		srv := New(Dependencies{
			Mode:            ModeSpending,
			BrokerCreds:     newCredsStore(),
			BrokerDecrypter: newDecrypter(),
		})
		if srv.brokerCreds != nil || srv.brokerDecrypter != nil {
			t.Fatalf("expected spending mode to drop brokerCreds and brokerDecrypter")
		}
	})
}
