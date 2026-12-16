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

	"portfolio-copilot/pkg/contracts"
)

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

		if !strings.Contains(wMissing.Body.String(), errProposedActionNotFound) {
			t.Errorf("expected %q in missing action SSE body, got %q", errProposedActionNotFound, wMissing.Body.String())
		}
		if wMissing.Body.String() != wOther.Body.String() {
			t.Errorf("SSE bodies differ between missing (%q) and non-owned (%q) actions", wMissing.Body.String(), wOther.Body.String())
		}
	})
}

func TestHandlePlanResumeA2A_ComplianceAndOwnershipGuards(t *testing.T) {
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
	})
}

func TestHandlePlanResumeA2A_ExpiredPendingActionTTL(t *testing.T) {
	for _, decision := range []string{"approve", "edit", "reject"} {
		ms := newMockStore()
		seedComplianceStore(ms)
		ms.proposedActions["act_1"].CreatedAt = time.Now().UTC().Add(-(contracts.DefaultPendingActionTTL + time.Minute))
		srv := &Server{Store: ms}
		r := newTestResumeRouter(srv)

		body := `{"user_id":"demo_user","interrupt_id":"act_1","session_id":"sess-1","payload":{"decision":"` + decision + `"}}`
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan/resume", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if decision == "reject" {
			if ms.proposedActions["act_1"].Status != contracts.ActionStatusRejected {
				t.Fatalf("reject on expired action: status=%q, want rejected (body=%s)", ms.proposedActions["act_1"].Status, w.Body.String())
			}
		} else {
			if !strings.Contains(w.Body.String(), "expired") {
				t.Fatalf("%s on expired action: expected expired error, got %s", decision, w.Body.String())
			}
			if ms.proposedActions["act_1"].Status != contracts.ActionStatusPendingApproval {
				t.Fatalf("%s on expired action mutated status to %q", decision, ms.proposedActions["act_1"].Status)
			}
		}
	}
}
