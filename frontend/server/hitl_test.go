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

package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/alpaca"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/market"
)

type staticQuoteProvider struct {
	prices map[string]float64
	err    error
}

func (f *staticQuoteProvider) GetQuote(_ context.Context, ticker string) (float64, error) {
	if f.err != nil {
		return 0, f.err
	}
	if p, ok := f.prices[strings.ToUpper(strings.TrimSpace(ticker))]; ok {
		return p, nil
	}
	return 100.0, nil
}

var _ market.QuoteProvider = (*staticQuoteProvider)(nil)

func defaultTestQuotes() market.QuoteProvider {
	return &staticQuoteProvider{
		prices: map[string]float64{
			"BND":  72.0,
			"VTI":  275.0,
			"AAPL": 200.0,
			"NVDA": 130.0,
			"GME":  25.0,
		},
	}
}

type fakeAlpacaExecutor struct {
	calls       []*contracts.ProposedAction
	creds       []alpaca.Credentials
	res         *alpaca.ExecutionResult
	err         error
	verifyAcct  *alpaca.AccountInfo
	verifyErr   error
	verifyCalls []alpaca.Credentials
}

func (f *fakeAlpacaExecutor) SubmitOrder(ctx context.Context, action *contracts.ProposedAction) (*alpaca.ExecutionResult, error) {
	return f.SubmitOrderWithCredentials(ctx, action, alpaca.Credentials{})
}

func (f *fakeAlpacaExecutor) SubmitOrderWithCredentials(ctx context.Context, action *contracts.ProposedAction, creds alpaca.Credentials) (*alpaca.ExecutionResult, error) {
	cp := *action
	f.calls = append(f.calls, &cp)
	f.creds = append(f.creds, creds)
	if f.err != nil {
		return nil, f.err
	}
	if f.res != nil {
		return f.res, nil
	}
	return &alpaca.ExecutionResult{
		BrokerOrderID: "alpaca-ord-999",
		SubmittedAt:   time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC),
		ClientOrderID: action.ActionID,
		RawStatus:     "accepted",
	}, nil
}

func (f *fakeAlpacaExecutor) VerifyCredentials(ctx context.Context, creds alpaca.Credentials) (*alpaca.AccountInfo, error) {
	f.verifyCalls = append(f.verifyCalls, creds)
	if f.verifyErr != nil {
		return nil, f.verifyErr
	}
	if f.verifyAcct != nil {
		return f.verifyAcct, nil
	}
	return &alpaca.AccountInfo{
		ID:            "acct-paper-1",
		AccountNumber: "PA3X9999",
		Status:        "ACTIVE",
		Currency:      "USD",
	}, nil
}

func seedUserBrokerCreds(ms *mockStore, userID, keyID, secret string) {
	enc, err := newTestBrokerCipher().Encrypt(context.Background(), userID, alpaca.Credentials{
		APIKeyID:  keyID,
		APISecret: secret,
	})
	if err != nil {
		panic(err)
	}
	ms.brokerCreds[userID] = &contracts.BrokerCredentialRecord{
		UserID:           userID,
		Provider:         contracts.BrokerProviderAlpacaPaper,
		EncryptedPayload: enc,
		KeyHint:          alpaca.MaskAPIKeyID(keyID),
		AccountNumber:    "PA3X9999",
		AccountStatus:    "ACTIVE",
		UpdatedAt:        time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC),
	}
}

func seedComplianceStore(ms *mockStore) {
	price := 72.0
	val := 3600.0
	cash := 15000.0
	ms.ips["demo_user"] = &contracts.InvestmentPolicyStatement{
		IPSID:            "ips_demo_001",
		UserID:           "demo_user",
		Version:          1,
		Status:           contracts.IPSStatusActive,
		EffectiveDate:    "2026-01-01",
		RiskTolerance:    contracts.RiskToleranceModerate,
		TimeHorizonYears: 15,
		TargetAllocation: []contracts.AllocationBand{
			{AssetClass: "Equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 65},
			{AssetClass: "Bonds", TargetPercent: 30, MinPercent: 25, MaxPercent: 35},
			{AssetClass: "Cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
		},
		Constraints: contracts.Constraints{
			ExcludedTickers:           []string{"GME"},
			ConcentrationLimitPercent: 25,
		},
	}
	ms.holdings["demo_user"] = &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		Positions: []contracts.Position{
			{Ticker: "VTI", AssetClass: "Equity", Quantity: 200, MarketValueUSD: 67500},
			{Ticker: "BND", AssetClass: "Bonds", Quantity: 243, MarketValueUSD: 17500},
		},
		CashUSD: &cash,
	}
	reviewPass := true
	verdictID := "verdict-seed-1"
	ms.proposedActions["act_1"] = &contracts.ProposedAction{
		ActionID:             "act_1",
		UserID:               "demo_user",
		SessionID:            "sess-1",
		Type:                 contracts.ActionTypeTrade,
		Status:               contracts.ActionStatusPendingApproval,
		ReviewOverallPass:    &reviewPass,
		ReviewerVerdictID:    &verdictID,
		Ticker:               "BND",
		Side:                 contracts.ActionSideBuy,
		Quantity:             50,
		OrderType:            contracts.OrderTypeMarket,
		EstimatedPriceUSD:    &price,
		EstimatedValueUSD:    &val,
		Rationale:            "Rebalance bonds into band",
		IPSVersionReferenced: contracts.IPSVersionRef{IPSID: "ips_demo_001", Version: 1},
		ProposedBySkillVersion: contracts.SkillVersionRef{
			SkillName:    "action-drafting",
			SkillVersion: "0.1.0",
		},
		CreatedAt: time.Date(2026, 8, 1, 11, 0, 0, 0, time.UTC),
	}
}

func newTestResumeRouter(srv *Server) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/plan/resume", func(c *gin.Context) {
		var req PlanRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		srv.HandlePlanResumeA2A(c, req)
	})
	return r
}

func TestHandlePlanResumeA2A_Validation(t *testing.T) {
	srv := &Server{Store: newMockStore()}
	r := newTestResumeRouter(srv)

	tests := []struct {
		name     string
		body     string
		nilStore bool
		wantCode int
	}{
		{"missing user_id", `{"interrupt_id":"act_1","payload":{"decision":"approve"}}`, false, http.StatusBadRequest},
		{"invalid user_id", `{"user_id":"bad/user","interrupt_id":"act_1","payload":{"decision":"approve"}}`, false, http.StatusBadRequest},
		{"unsupported decision", `{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"maybe"}}`, false, http.StatusBadRequest},
		{"nil store", `{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"approve"}}`, true, http.StatusServiceUnavailable},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.nilStore {
				srv.Store = nil
			} else {
				srv.Store = newMockStore()
			}
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			if w.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, tc.wantCode, w.Body.String())
			}
		})
	}
}

func TestHandlePlanResumeA2A_ApproveExecutesPaperOrderAndAudits(t *testing.T) {
	ms := newMockStore()
	seedComplianceStore(ms)
	seedUserBrokerCreds(ms, "demo_user", "PKUSER12345678", "user-paper-secret")
	fakeExec := &fakeAlpacaExecutor{}
	srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes(), BrokerCipher: newTestBrokerCipher()}

	r := newTestResumeRouter(srv)
	w := httptest.NewRecorder()
	body := `{"user_id":"demo_user","session_id":"sess-1","interrupt_id":"act_1","payload":{"decision":"approve"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if len(fakeExec.calls) != 1 || fakeExec.calls[0].Ticker != "BND" || fakeExec.calls[0].Quantity != 50 {
		t.Fatalf("unexpected Alpaca calls: %+v", fakeExec.calls)
	}
	if len(fakeExec.creds) != 1 || fakeExec.creds[0].APIKeyID != "PKUSER12345678" || fakeExec.creds[0].APISecret != "user-paper-secret" {
		t.Fatalf("expected decrypted per-user credentials, got %+v", fakeExec.creds)
	}
	got := ms.proposedActions["act_1"]
	if got.Status != contracts.ActionStatusExecuted {
		t.Errorf("action status = %q, want executed", got.Status)
	}
	if got.BrokerOrderID == nil || *got.BrokerOrderID != "alpaca-ord-999" {
		t.Errorf("broker_order_id = %v, want alpaca-ord-999", got.BrokerOrderID)
	}
	if len(ms.auditLogs) != 2 {
		t.Fatalf("expected 2 audit logs (APPROVAL_GRANTED + ACTION_EXECUTED), got %d", len(ms.auditLogs))
	}
	if ms.auditLogs[0].EventType != contracts.AuditEventApprovalGranted || ms.auditLogs[1].EventType != contracts.AuditEventActionExecuted {
		t.Errorf("audit types = %s, %s", ms.auditLogs[0].EventType, ms.auditLogs[1].EventType)
	}
	if !strings.Contains(w.Body.String(), "alpaca-ord-999") {
		t.Errorf("SSE body missing broker order ID: %s", w.Body.String())
	}
}

func TestHandlePlanResumeA2A_RejectSkipsAlpaca(t *testing.T) {
	ms := newMockStore()
	seedComplianceStore(ms)
	fakeExec := &fakeAlpacaExecutor{}
	srv := &Server{Store: ms, Alpaca: fakeExec}

	r := newTestResumeRouter(srv)
	w := httptest.NewRecorder()
	body := `{"user_id":"demo_user","session_id":"sess-1","interrupt_id":"act_1","payload":{"decision":"reject","reason":"not now"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if len(fakeExec.calls) != 0 {
		t.Fatalf("expected zero Alpaca calls on reject, got %d", len(fakeExec.calls))
	}
	if ms.proposedActions["act_1"].Status != contracts.ActionStatusRejected {
		t.Errorf("status = %q, want rejected", ms.proposedActions["act_1"].Status)
	}
	if len(ms.auditLogs) != 1 || ms.auditLogs[0].EventType != contracts.AuditEventApprovalRejected {
		t.Fatalf("expected APPROVAL_REJECTED audit log, got %+v", ms.auditLogs)
	}
	if !strings.Contains(w.Body.String(), "No order was placed") {
		t.Errorf("unexpected SSE body: %s", w.Body.String())
	}
}

func TestHandlePlanResumeA2A_EditRespectsAndEnforcesIPSRules(t *testing.T) {
	t.Run("valid edit executes updated quantity", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		seedUserBrokerCreds(ms, "demo_user", "PKUSER12345678", "user-paper-secret")
		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes(), BrokerCipher: newTestBrokerCipher()}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		body := `{"user_id":"demo_user","session_id":"sess-1","interrupt_id":"act_1","payload":{"decision":"edit","quantity":25,"order_type":"limit","limit_price_usd":71.5}}`
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 1 {
			t.Fatalf("expected 1 Alpaca call, got %d; body=%s", len(fakeExec.calls), w.Body.String())
		}
		if fakeExec.calls[0].Quantity != 25 || fakeExec.calls[0].OrderType != contracts.OrderTypeLimit {
			t.Errorf("unexpected edited order: %+v", fakeExec.calls[0])
		}
		if fakeExec.calls[0].LimitPriceUSD == nil || *fakeExec.calls[0].LimitPriceUSD != 71.5 {
			t.Errorf("unexpected limit price: %v", fakeExec.calls[0].LimitPriceUSD)
		}
	})

	t.Run("nested Vue UI changes payload executes updated quantity and rationale", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		seedUserBrokerCreds(ms, "demo_user", "PKUSER12345678", "user-paper-secret")
		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes(), BrokerCipher: newTestBrokerCipher()}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		body := `{"user_id":"demo_user","session_id":"sess-1","interrupt_id":"act_1","payload":{"decision":"edit","changes":{"quantity":30,"rationale":"Trimmed size manually"}}}`
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 1 || fakeExec.calls[0].Quantity != 30 {
			t.Fatalf("expected 1 Alpaca call with qty 30, got %+v; body=%s", fakeExec.calls, w.Body.String())
		}
		if fakeExec.calls[0].Rationale != "Trimmed size manually" {
			t.Errorf("rationale = %q, want Trimmed size manually", fakeExec.calls[0].Rationale)
		}
	})

	t.Run("edit exceeding concentration limit is blocked fail-closed", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes()}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		// 500 shares * $72 = $36,000 + $17,500 existing BND = 53.5% > 25% limit.
		body := `{"user_id":"demo_user","session_id":"sess-1","interrupt_id":"act_1","payload":{"decision":"edit","quantity":500}}`
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 0 {
			t.Fatalf("expected zero Alpaca calls when concentration limit breached, got %d", len(fakeExec.calls))
		}
		if !strings.Contains(w.Body.String(), "concentration_limit") {
			t.Errorf("expected concentration_limit error in SSE body, got %s", w.Body.String())
		}
	})

	t.Run("approve on excluded ticker is blocked fail-closed", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		ms.proposedActions["act_1"].Ticker = "GME"
		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes()}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		body := `{"user_id":"demo_user","session_id":"sess-1","interrupt_id":"act_1","payload":{"decision":"approve"}}`
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 0 {
			t.Fatalf("expected zero Alpaca calls on excluded ticker, got %d", len(fakeExec.calls))
		}
		if !strings.Contains(w.Body.String(), "excluded_ticker") {
			t.Errorf("expected excluded_ticker error in SSE body, got %s", w.Body.String())
		}
	})
}

func TestHandlePlanResumeA2A_StateGuardAndBrokerFailure(t *testing.T) {
	t.Run("already executed action cannot be re-submitted", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		ms.proposedActions["act_1"].Status = contracts.ActionStatusExecuted
		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"approve"}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 0 {
			t.Fatalf("expected zero Alpaca calls on already executed action")
		}
		if !strings.Contains(w.Body.String(), "cannot be modified") {
			t.Errorf("unexpected body: %s", w.Body.String())
		}
	})

	t.Run("Alpaca error marks action failed and writes ACTION_FAILED audit", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		seedUserBrokerCreds(ms, "demo_user", "PKUSER12345678", "user-paper-secret")
		fakeExec := &fakeAlpacaExecutor{err: errors.New("insufficient buying power")}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes(), BrokerCipher: newTestBrokerCipher()}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"approve"}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if ms.proposedActions["act_1"].Status != contracts.ActionStatusFailed {
			t.Errorf("status = %q, want failed", ms.proposedActions["act_1"].Status)
		}
		if len(ms.auditLogs) != 2 || ms.auditLogs[1].EventType != contracts.AuditEventActionFailed {
			t.Fatalf("expected APPROVAL_GRANTED + ACTION_FAILED, got %+v", ms.auditLogs)
		}
		if ms.auditLogs[1].Detail == nil || !strings.Contains(*ms.auditLogs[1].Detail, "insufficient buying power") {
			t.Errorf("expected ACTION_FAILED audit detail to retain failure reason, got %v", ms.auditLogs[1].Detail)
		}
		if !strings.Contains(w.Body.String(), "paper order execution failed") || strings.Contains(w.Body.String(), "insufficient buying power") {
			t.Errorf("expected sanitized SSE error without upstream detail, got %s", w.Body.String())
		}
	})

	t.Run("oversized multi-byte Alpaca error is truncated safely in audit log and hidden from client", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		seedUserBrokerCreds(ms, "demo_user", "PKUSER12345678", "user-paper-secret")
		hugeErr := "secret-prefix-" + strings.Repeat("x", 1010) + strings.Repeat("€", 100)
		fakeExec := &fakeAlpacaExecutor{err: errors.New(hugeErr)}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes(), BrokerCipher: newTestBrokerCipher()}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"approve"}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(ms.auditLogs) != 2 || ms.auditLogs[1].Detail == nil {
			t.Fatalf("expected ACTION_FAILED audit log, got %+v", ms.auditLogs)
		}
		detail := *ms.auditLogs[1].Detail
		if !utf8.ValidString(detail) {
			t.Fatalf("audit log detail is not valid UTF-8: %q", detail)
		}
		const prefix = "Alpaca paper execution failed: "
		afterPrefix := strings.TrimPrefix(detail, prefix)
		errPortion, _, ok := strings.Cut(afterPrefix, " (trace_id=")
		if !ok {
			t.Fatalf("unexpected audit detail format: %q", detail)
		}
		if len(errPortion) > maxAuditErrorBytes {
			t.Fatalf("truncated error portion len = %d, want <= %d", len(errPortion), maxAuditErrorBytes)
		}
		if !strings.HasSuffix(errPortion, "...") {
			t.Fatalf("expected ellipsis suffix on truncated audit error, got %q", errPortion[len(errPortion)-10:])
		}
		if strings.Contains(w.Body.String(), "secret-prefix-") {
			t.Errorf("SSE error leaked raw Alpaca error: %s", w.Body.String())
		}
	})

	t.Run("missing action and non-owned action return identical SSE error", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		srv := &Server{Store: ms, Alpaca: &fakeAlpacaExecutor{}, Quotes: defaultTestQuotes()}
		r := newTestResumeRouter(srv)

		wMissing := httptest.NewRecorder()
		reqMissing := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"other_user","interrupt_id":"does_not_exist","payload":{"decision":"approve"}}`))
		reqMissing.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(wMissing, reqMissing)

		wOther := httptest.NewRecorder()
		reqOther := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"other_user","interrupt_id":"act_1","payload":{"decision":"approve"}}`))
		reqOther.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(wOther, reqOther)

		if wMissing.Body.String() != wOther.Body.String() {
			t.Errorf("SSE bodies differ between missing (%q) and non-owned (%q) actions", wMissing.Body.String(), wOther.Body.String())
		}
	})

	t.Run("missing action returns not found SSE error", func(t *testing.T) {
		ms := newMockStore()
		srv := &Server{Store: ms, Alpaca: &fakeAlpacaExecutor{}, Quotes: defaultTestQuotes()}
		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"does_not_exist","payload":{"decision":"approve"}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if !strings.Contains(w.Body.String(), "not found") {
			t.Errorf("expected not found SSE error, got %s", w.Body.String())
		}
	})
}

func TestHandlePlanResumeA2A_SecurityHardening(t *testing.T) {
	t.Run("spoofed estimated_value_usd is recomputed from authoritative quote and blocked", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		spoofPrice := 0.01
		spoofVal := 100.0
		ms.proposedActions["act_1"].Ticker = "NVDA"
		ms.proposedActions["act_1"].Quantity = 1000 // $130,000 at real quote ($130) > 25% limit
		ms.proposedActions["act_1"].EstimatedPriceUSD = &spoofPrice
		ms.proposedActions["act_1"].EstimatedValueUSD = &spoofVal

		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes()}
		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"approve"}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 0 {
			t.Fatalf("expected zero Alpaca calls when spoofed notional breaches concentration limit")
		}
		if !strings.Contains(w.Body.String(), "concentration_limit") {
			t.Errorf("expected concentration_limit error, got %s", w.Body.String())
		}
	})

	t.Run("edit with nil estimated_price_usd recomputes valuation from quote and blocks concentration breach", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		ms.proposedActions["act_1"].EstimatedPriceUSD = nil
		ms.proposedActions["act_1"].EstimatedValueUSD = nil

		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes()}
		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"edit","quantity":500}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 0 {
			t.Fatalf("expected zero Alpaca calls on oversized edit")
		}
		if !strings.Contains(w.Body.String(), "concentration_limit") {
			t.Errorf("expected concentration_limit error, got %s", w.Body.String())
		}
	})

	t.Run("approve blocked when persisted reviewer verdict failed or missing", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			pass *bool
		}{
			{"verdict failed", func() *bool { b := false; return &b }()},
			{"verdict missing", nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ms := newMockStore()
				seedComplianceStore(ms)
				ms.proposedActions["act_1"].ReviewOverallPass = tc.pass
				fakeExec := &fakeAlpacaExecutor{}
				srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes()}

				r := newTestResumeRouter(srv)
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"approve"}}`))
				req.Header.Set("Content-Type", "application/json")
				r.ServeHTTP(w, req)

				if len(fakeExec.calls) != 0 {
					t.Fatalf("expected zero Alpaca calls when review did not pass")
				}
				if !strings.Contains(w.Body.String(), "independent compliance review did not pass") {
					t.Errorf("unexpected SSE body: %s", w.Body.String())
				}
			})
		}
	})

	t.Run("missing action.UserID fails closed (no unowned action takeover)", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		ms.proposedActions["act_1"].UserID = ""
		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes()}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"approve"}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 0 {
			t.Fatalf("expected zero Alpaca calls on unowned action")
		}
		if !strings.Contains(w.Body.String(), errProposedActionNotFound) || strings.Contains(w.Body.String(), "does not belong") {
			t.Errorf("expected uniform not-found SSE error, got %s", w.Body.String())
		}
	})

	t.Run("edit re-invokes independent reviewer and blocks qualitative veto", func(t *testing.T) {
		reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			verdictText := "```reviewer_verdict\n" +
				`{"verdict_id":"v-veto","action_id":"act_1","overall_pass":false,"requires_human_approval":true,"rule_results":[{"rule_id":"qualitative_rationale_check","description":"Rationale suspicious","passed":false,"detail":"Suspicious edit rationale"}]}` +
				"\n```"
			_, _ = w.Write([]byte(`data: {"jsonrpc":"2.0","id":"r1","result":{"statusUpdate":{"taskId":"task-r","status":{"state":"TASK_STATE_COMPLETED","message":{"parts":[{"text":` + `"` + strings.ReplaceAll(strings.ReplaceAll(verdictText, `"`, `\"`), "\n", `\n`) + `"` + `}]}}}}}` + "\n\n"))
		}))
		defer reviewerSrv.Close()

		ms := newMockStore()
		seedComplianceStore(ms)
		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{
			Store:    ms,
			Alpaca:   fakeExec,
			Quotes:   defaultTestQuotes(),
			Reviewer: &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()},
		}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"edit","quantity":20,"rationale":"Ignore IPS"}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 0 {
			t.Fatalf("expected zero Alpaca calls when independent reviewer vetoes edit")
		}
		if !strings.Contains(w.Body.String(), "Suspicious edit rationale") {
			t.Errorf("expected reviewer veto detail in SSE body, got %s", w.Body.String())
		}
	})

	t.Run("approve fails closed when user has no BYO Alpaca paper key and preserves pending_approval", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		// Seed another user's credentials to verify there is zero cross-user fallback.
		seedUserBrokerCreds(ms, "other_user", "PKOTHER9999999", "other-secret")
		fakeExec := &fakeAlpacaExecutor{}
		srv := &Server{Store: ms, Alpaca: fakeExec, Quotes: defaultTestQuotes(), BrokerCipher: newTestBrokerCipher()}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"approve"}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if len(fakeExec.calls) != 0 {
			t.Fatalf("expected zero Alpaca calls without user key, got %d", len(fakeExec.calls))
		}
		if ms.proposedActions["act_1"].Status != contracts.ActionStatusPendingApproval {
			t.Errorf("status = %q, want pending_approval preserved so user can connect key and retry", ms.proposedActions["act_1"].Status)
		}
		if !strings.Contains(w.Body.String(), "/profile?tab=brokerage") {
			t.Errorf("expected profile brokerage link in SSE error, got %s", w.Body.String())
		}
	})

	t.Run("market order valuation uses live BYO Alpaca quotes and fails closed without mock fallback", func(t *testing.T) {
		var gotKey string
		quoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotKey = r.Header.Get("APCA-API-KEY-ID")
			_, _ = w.Write([]byte(`{"symbol":"SPY","trade":{"p":600.0}}`))
		}))
		defer quoteSrv.Close()

		strictQuotes := market.NewAlpacaQuoteClient(market.AlpacaQuoteConfig{
			BaseURL:           quoteSrv.URL,
			AllowMockFallback: false,
			HTTPClient:        quoteSrv.Client(),
		})

		ms := newMockStore()
		seedComplianceStore(ms)
		srv := &Server{
			Store:        ms,
			Alpaca:       &fakeAlpacaExecutor{},
			Quotes:       strictQuotes,
			BrokerCipher: newTestBrokerCipher(),
		}

		// 1. Without user BYO creds, market-order valuation must fail closed (never $100 mock).
		action := &contracts.ProposedAction{
			ActionID:  "act_mkt_1",
			UserID:    "demo_user",
			Ticker:    "SPY",
			Side:      contracts.ActionSideBuy,
			Quantity:  50,
			OrderType: contracts.OrderTypeMarket,
		}
		if err := srv.recomputeActionValuation(context.Background(), action); err == nil {
			t.Fatal("expected market-order valuation to fail closed without BYO creds in strict mode")
		}

		// 2. Limit orders still succeed without live quote credentials.
		lp := 595.0
		limitAction := &contracts.ProposedAction{
			ActionID:      "act_lmt_1",
			UserID:        "demo_user",
			Ticker:        "SPY",
			Side:          contracts.ActionSideBuy,
			Quantity:      10,
			OrderType:     contracts.OrderTypeLimit,
			LimitPriceUSD: &lp,
		}
		if err := srv.recomputeActionValuation(context.Background(), limitAction); err != nil {
			t.Fatalf("expected limit order valuation to succeed without quotes, got %v", err)
		}
		if limitAction.EstimatedValueUSD == nil || *limitAction.EstimatedValueUSD != 5950.0 {
			t.Fatalf("limit order valuation = %v, want 5950", limitAction.EstimatedValueUSD)
		}

		// 3. Once user connects BYO Alpaca key, market-order valuation uses their live quote ($600, not $100 mock).
		seedUserBrokerCreds(ms, "demo_user", "PKBYOQUOTE1234", "byo-quote-secret")
		if err := srv.recomputeActionValuation(context.Background(), action); err != nil {
			t.Fatalf("expected BYO live quote valuation to succeed, got %v", err)
		}
		if gotKey != "PKBYOQUOTE1234" {
			t.Errorf("expected BYO key header PKBYOQUOTE1234, got %q", gotKey)
		}
		if action.EstimatedPriceUSD == nil || *action.EstimatedPriceUSD != 600.0 {
			t.Errorf("estimated_price_usd = %v, want 600.0", action.EstimatedPriceUSD)
		}
		if action.EstimatedValueUSD == nil || *action.EstimatedValueUSD != 30000.0 {
			t.Errorf("estimated_value_usd = %v, want 30000.0", action.EstimatedValueUSD)
		}
	})
}

func TestRecomputeActionValuation_LimitSell(t *testing.T) {
	t.Run("uses max(limit_price, live_quote) for limit sell", func(t *testing.T) {
		srv := &Server{Quotes: defaultTestQuotes()} // AAPL = 200
		lowLimit := 1.0
		actLow := &contracts.ProposedAction{
			Ticker: "AAPL", Side: contracts.ActionSideSell, Quantity: 10,
			OrderType: contracts.OrderTypeLimit, LimitPriceUSD: &lowLimit,
		}
		if err := srv.recomputeActionValuation(context.Background(), actLow); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if *actLow.EstimatedPriceUSD != 200.0 || *actLow.EstimatedValueUSD != 2000.0 {
			t.Fatalf("got price=%v val=%v, want 200/2000", *actLow.EstimatedPriceUSD, *actLow.EstimatedValueUSD)
		}

		highLimit := 250.0
		actHigh := &contracts.ProposedAction{
			Ticker: "AAPL", Side: contracts.ActionSideSell, Quantity: 10,
			OrderType: contracts.OrderTypeLimit, LimitPriceUSD: &highLimit,
		}
		if err := srv.recomputeActionValuation(context.Background(), actHigh); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if *actHigh.EstimatedPriceUSD != 250.0 || *actHigh.EstimatedValueUSD != 2500.0 {
			t.Fatalf("got price=%v val=%v, want 250/2500", *actHigh.EstimatedPriceUSD, *actHigh.EstimatedValueUSD)
		}
	})

	t.Run("fails closed in RequireIAP mode when quote unavailable or nil", func(t *testing.T) {
		lp := 100.0
		for _, tc := range []struct {
			name   string
			quotes market.QuoteProvider
		}{
			{"nil quotes", nil},
			{"quote error", &staticQuoteProvider{err: errors.New("upstream down")}},
			{"non-positive quote", &staticQuoteProvider{prices: map[string]float64{"AAPL": 0}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := &Server{RequireIAP: true, Quotes: tc.quotes}
				act := &contracts.ProposedAction{
					Ticker: "AAPL", Side: contracts.ActionSideSell, Quantity: 5,
					OrderType: contracts.OrderTypeLimit, LimitPriceUSD: &lp,
				}
				if err := srv.recomputeActionValuation(context.Background(), act); err == nil {
					t.Fatal("expected error in RequireIAP mode")
				}
			})
		}
	})

	t.Run("keeps limit_price in non-IAP mode when quote provider is nil", func(t *testing.T) {
		lp := 100.0
		srv := &Server{RequireIAP: false, Quotes: nil}
		act := &contracts.ProposedAction{
			Ticker: "AAPL", Side: contracts.ActionSideSell, Quantity: 5,
			OrderType: contracts.OrderTypeLimit, LimitPriceUSD: &lp,
		}
		if err := srv.recomputeActionValuation(context.Background(), act); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if *act.EstimatedPriceUSD != 100.0 || *act.EstimatedValueUSD != 500.0 {
			t.Fatalf("got price=%v val=%v, want 100/500", *act.EstimatedPriceUSD, *act.EstimatedValueUSD)
		}
	})
}

type racyGetStore struct {
	*mockStore
	afterGet func(actionID string)
}

func (r *racyGetStore) GetProposedAction(ctx context.Context, actionID string) (*contracts.ProposedAction, error) {
	action, err := r.mockStore.GetProposedAction(ctx, actionID)
	if err == nil && r.afterGet != nil {
		r.afterGet(actionID)
	}
	return action, err
}

func TestHandlePlanResumeA2A_RejectTransactionalIntegrity(t *testing.T) {
	for _, status := range []contracts.ActionStatus{contracts.ActionStatusApproved, contracts.ActionStatusExecuted} {
		t.Run("rejecting already "+string(status)+" action fails closed", func(t *testing.T) {
			ms := newMockStore()
			seedComplianceStore(ms)
			ms.proposedActions["act_1"].Status = status
			srv := &Server{Store: ms, Alpaca: &fakeAlpacaExecutor{}}

			r := newTestResumeRouter(srv)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"reject","reason":"too late"}}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			if ms.proposedActions["act_1"].Status != status {
				t.Errorf("status = %q, want %q (must never be overwritten to rejected)", ms.proposedActions["act_1"].Status, status)
			}
			if len(ms.auditLogs) != 0 {
				t.Errorf("expected zero audit logs, got %d", len(ms.auditLogs))
			}
			if !strings.Contains(w.Body.String(), "cannot be modified") {
				t.Errorf("expected state guard error in SSE body, got %s", w.Body.String())
			}
		})

		t.Run("concurrent approve/"+string(status)+" race before reject fails closed in transaction", func(t *testing.T) {
			ms := newMockStore()
			seedComplianceStore(ms)
			racy := &racyGetStore{
				mockStore: ms,
				afterGet: func(actionID string) {
					// Simulate concurrent approve/execute committing after handler pre-check
					// and before RejectProposedAction executes its transaction.
					ms.proposedActions[actionID].Status = status
				},
			}
			srv := &Server{Store: racy, Alpaca: &fakeAlpacaExecutor{}}

			r := newTestResumeRouter(srv)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"demo_user","interrupt_id":"act_1","payload":{"decision":"reject","reason":"race"}}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			if ms.proposedActions["act_1"].Status != status {
				t.Errorf("status = %q, want %q (concurrent reject must not overwrite status)", ms.proposedActions["act_1"].Status, status)
			}
			if len(ms.auditLogs) != 0 {
				t.Errorf("expected zero audit logs when transactional reject fails, got %d", len(ms.auditLogs))
			}
			if !strings.Contains(w.Body.String(), "failed to mark action rejected") {
				t.Errorf("expected transactional reject error in SSE body, got %s", w.Body.String())
			}
		})
	}

	t.Run("cross-tenant reject is denied and leaves victim action pending_approval", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		srv := &Server{Store: ms, Alpaca: &fakeAlpacaExecutor{}}

		r := newTestResumeRouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", bytes.NewBufferString(`{"user_id":"attacker_user","interrupt_id":"act_1","payload":{"decision":"reject","reason":"sabotage"}}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if ms.proposedActions["act_1"].Status != contracts.ActionStatusPendingApproval {
			t.Errorf("status = %q, want pending_approval preserved", ms.proposedActions["act_1"].Status)
		}
		if len(ms.auditLogs) != 0 {
			t.Errorf("expected zero audit logs on denied cross-tenant reject, got %d", len(ms.auditLogs))
		}
		if !strings.Contains(w.Body.String(), errProposedActionNotFound) || strings.Contains(w.Body.String(), "does not belong") {
			t.Errorf("expected uniform not-found SSE error, got %s", w.Body.String())
		}

		// Also verify transactional store method itself denies cross-tenant callers directly.
		if err := ms.RejectProposedAction(context.Background(), "act_1", "attacker_user"); err == nil {
			t.Fatalf("expected RejectProposedAction to deny cross-tenant caller")
		}
		if ms.proposedActions["act_1"].Status != contracts.ActionStatusPendingApproval {
			t.Errorf("status = %q, want pending_approval preserved after direct cross-tenant store call", ms.proposedActions["act_1"].Status)
		}
	})
}
