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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/api/idtoken"
	"portfolio-copilot/pkg/contracts"
)

func parseSSEEvents(t *testing.T, body string) []map[string]any {
	t.Helper()
	var events []map[string]any
	scanner := bufio.NewScanner(strings.NewReader(body))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("failed to parse SSE JSON %q: %v", raw, err)
		}
		events = append(events, m)
	}
	return events
}

func newTestA2ARouter(srv *Server) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/plan", func(c *gin.Context) {
		var req PlanRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		srv.HandlePlanA2A(c, req)
	})
	return r
}

func TestNewA2AClientFromEnv(t *testing.T) {
	t.Setenv("AGENT_URL", "")
	if got := NewA2AClientFromEnv(); got != nil {
		t.Fatalf("expected nil client when AGENT_URL unset, got %+v", got)
	}

	t.Setenv("AGENT_URL", "https://copilot.run.app/")
	t.Setenv("AGENT_IAP_AUDIENCE", "12345.apps.googleusercontent.com")
	t.Setenv("AGENT_AUTH_MODE", "")
	t.Setenv("FORWARD_USER_ASSERTION", "")
	got := NewA2AClientFromEnv()
	if got == nil {
		t.Fatal("expected non-nil A2AClient")
	}
	if got.baseURL != "https://copilot.run.app" {
		t.Errorf("baseURL = %q, want trimmed URL", got.baseURL)
	}
	if got.authMode != "iap" {
		t.Errorf("authMode = %q, want iap default", got.authMode)
	}
	if got.ForwardUserAssertion {
		t.Error("ForwardUserAssertion = true, want false by default")
	}
	if got.targetAudience() != "12345.apps.googleusercontent.com" {
		t.Errorf("targetAudience() = %q", got.targetAudience())
	}

	t.Setenv("FORWARD_USER_ASSERTION", "true")
	if gotFwd := NewA2AClientFromEnv(); !gotFwd.ForwardUserAssertion {
		t.Error("ForwardUserAssertion = false, want true when FORWARD_USER_ASSERTION=true")
	}

	t.Setenv("FORWARD_USER_ASSERTION", "false")
	t.Setenv("AGENT_IAP_AUDIENCE", "")
	gotNoIAP := NewA2AClientFromEnv()
	if gotNoIAP.ForwardUserAssertion {
		t.Error("ForwardUserAssertion = true, want false when FORWARD_USER_ASSERTION=false")
	}
	if gotNoIAP.targetAudience() != "https://copilot.run.app" {
		t.Errorf("targetAudience() fallback = %q", gotNoIAP.targetAudience())
	}
}

func TestHandlePlanA2A_Validation(t *testing.T) {
	srv := &Server{Store: newMockStore(), Agent: &A2AClient{baseURL: "http://example.invalid", authMode: "none"}}
	r := newTestA2ARouter(srv)

	tests := []struct {
		name string
		body string
	}{
		{"missing user_id", `{"message":"check drift"}`},
		{"invalid user_id", `{"user_id":"../etc/passwd","message":"check drift"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/plan", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
			}
		})
	}
	t.Run("nil agent returns 503", func(t *testing.T) {
		noAgentRouter := newTestA2ARouter(&Server{Store: newMockStore()})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan", strings.NewReader(`{"user_id":"demo_user","message":"check drift"}`))
		req.Header.Set("Content-Type", "application/json")
		noAgentRouter.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestHandlePlanA2A_StreamingNarrativeAndToolProgress(t *testing.T) {
	var gotAuthHeader, gotA2AVersion string
	var gotRPCMethod, gotPromptText string
	fakeAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/a2a" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		gotAuthHeader = r.Header.Get("Authorization")
		gotA2AVersion = r.Header.Get("A2A-Version")

		var rpc map[string]any
		if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
			t.Errorf("decode RPC body: %v", err)
		}
		gotRPCMethod, _ = rpc["method"].(string)
		if params, ok := rpc["params"].(map[string]any); ok {
			if msg, ok := params["message"].(map[string]any); ok {
				if parts, ok := msg["parts"].([]any); ok && len(parts) > 0 {
					if p0, ok := parts[0].(map[string]any); ok {
						gotPromptText, _ = p0["text"].(string)
					}
				}
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		frames := []string{
			`{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"task-1","contextId":"sess-42","status":{"state":"TASK_STATE_SUBMITTED"}}}}`,
			`{"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"task-1","contextId":"sess-42","status":{"state":"TASK_STATE_WORKING","message":{"parts":[{"text":"Executing tool: calculate_portfolio_drift"}]}}}}}`,
			`{"jsonrpc":"2.0","id":"1","result":{"artifactUpdate":{"taskId":"task-1","contextId":"sess-42","artifact":{"name":"response","parts":[{"text":"Equities are 67.5% "}]},"append":true}}}`,
			`{"jsonrpc":"2.0","id":"1","result":{"artifactUpdate":{"taskId":"task-1","contextId":"sess-42","artifact":{"name":"response","parts":[{"text":"vs 60% target."}]},"append":true,"lastChunk":true}}}`,
			`{"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"task-1","contextId":"sess-42","status":{"state":"TASK_STATE_COMPLETED"}}}}`,
		}
		for _, f := range frames {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", f)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer fakeAgent.Close()

	ms := newMockStore()
	ms.profiles["demo_user"] = &contracts.UserProfile{UserID: "demo_user", FullName: "Alex Mercer"}
	srv := &Server{
		Store: ms,
		Agent: &A2AClient{
			baseURL:     fakeAgent.URL,
			iapAudience: "aud-123",
			authMode:    "iap",
			httpClient:  fakeAgent.Client(),
			tokenFn: func(ctx context.Context, audience string) (string, error) {
				if audience != "aud-123" {
					t.Errorf("audience = %q, want aud-123", audience)
				}
				return "fake-id-token", nil
			},
		},
	}

	r := newTestA2ARouter(srv)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","session_id":"sess-42","message":"How is my drift?"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if gotAuthHeader != "Bearer fake-id-token" {
		t.Errorf("Authorization = %q, want Bearer fake-id-token", gotAuthHeader)
	}
	if gotA2AVersion != "1.0" {
		t.Errorf("A2A-Version = %q, want 1.0", gotA2AVersion)
	}
	if gotRPCMethod != "SendStreamingMessage" {
		t.Errorf("RPC method = %q, want SendStreamingMessage", gotRPCMethod)
	}
	if !strings.Contains(gotPromptText, "user_id=demo_user") ||
		!strings.Contains(gotPromptText, "never mention user_id") ||
		!strings.Contains(gotPromptText, "user_name=Alex") {
		t.Errorf("prompt text = %q, want internal user_id framing and user_name=Alex", gotPromptText)
	}

	events := parseSSEEvents(t, w.Body.String())
	if len(events) != 4 {
		t.Fatalf("expected 4 SSE events (start, tool, done, content), got %d: %v", len(events), events)
	}
	if events[0]["kind"] != "progress" || events[0]["status"] != "running" {
		t.Errorf("event[0] = %v, want running progress", events[0])
	}
	if events[1]["stage"] != "tool:calculate_portfolio_drift" {
		t.Errorf("event[1] stage = %v, want tool:calculate_portfolio_drift", events[1]["stage"])
	}
	if events[2]["status"] != "done" {
		t.Errorf("event[2] status = %v, want done", events[2]["status"])
	}
	content := events[3]["content"].(map[string]any)
	parts := content["parts"].([]any)
	gotText := parts[0].(map[string]any)["text"].(string)
	if gotText != "Equities are 67.5% vs 60% target." {
		t.Errorf("final text = %q", gotText)
	}
}

func TestHandlePlanA2A_ExtractsAndStagesHITLProposal(t *testing.T) {
	proposalText := "Here is my rebalance recommendation:\n\n```hitl_proposal\n" +
		`{"action_id":"act_rebal_1","type":"trade","ticker":"BND","side":"buy","quantity":50,"order_type":"market","estimated_price_usd":72.0,"estimated_value_usd":3600.0,"rationale":"Bring Bonds back into 25-35% band","ips_version_referenced":{"ips_id":"ips_demo_001","version":1}}` +
		"\n```"

	fakeAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "1",
			"result": map[string]any{
				"statusUpdate": map[string]any{
					"taskId":    "task-hitl",
					"contextId": "sess-hitl",
					"status": map[string]any{
						"state":   "TASK_STATE_COMPLETED",
						"message": map[string]any{"parts": []map[string]any{{"text": proposalText}}},
					},
				},
			},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	}))
	defer fakeAgent.Close()

	ms := newMockStore()
	seedComplianceStore(ms)
	srv := &Server{
		Store:  ms,
		Quotes: defaultTestQuotes(),
		Agent:  &A2AClient{baseURL: fakeAgent.URL, authMode: "none", httpClient: fakeAgent.Client()},
	}
	r := newTestA2ARouter(srv)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","message":"Draft a rebalance trade"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	events := parseSSEEvents(t, w.Body.String())
	var sawNarrative, sawHITL, sawVerdict bool
	var mintedActionID string
	for _, ev := range events {
		if ev["kind"] == "hitl_approval_request" {
			sawHITL = true
			mintedActionID, _ = ev["id"].(string)
			if mintedActionID == "" || mintedActionID == "act_rebal_1" || ev["invocation_id"] != "task-hitl" || ev["session_id"] != "sess-hitl" {
				t.Errorf("expected server-minted action_id (not LLM-supplied act_rebal_1); envelope: %v", ev)
			}
			if v, ok := ev["reviewer_verdict"].(map[string]any); ok && v["overall_pass"] == true {
				sawVerdict = true
			}
		}
		if c, ok := ev["content"].(map[string]any); ok {
			parts := c["parts"].([]any)
			txt := parts[0].(map[string]any)["text"].(string)
			if strings.Contains(txt, "```hitl_proposal") {
				t.Errorf("narrative leaked raw hitl_proposal fence: %q", txt)
			}
			if strings.Contains(txt, "rebalance recommendation") {
				sawNarrative = true
			}
		}
	}
	if !sawNarrative || !sawHITL || !sawVerdict {
		t.Fatalf("expected narrative, hitl_approval_request, and reviewer_verdict, got events: %v", events)
	}

	if _, collided := ms.proposedActions["act_rebal_1"]; collided {
		t.Fatal("LLM-supplied action_id must never be used as Firestore document key")
	}
	staged, ok := ms.proposedActions[mintedActionID]
	if !ok {
		t.Fatalf("proposed action %q was not persisted to store", mintedActionID)
	}
	if staged.Status != contracts.ActionStatusPendingApproval {
		t.Errorf("staged status = %q, want pending_approval", staged.Status)
	}
	if staged.ReviewOverallPass == nil || !*staged.ReviewOverallPass {
		t.Errorf("expected persisted ReviewOverallPass=true, got %v", staged.ReviewOverallPass)
	}
	if len(ms.auditLogs) != 3 {
		t.Fatalf("expected 3 audit logs (ACTION_PROPOSED + APPROVAL_REQUESTED + REVIEW_COMPLETED), got %d", len(ms.auditLogs))
	}
	if ms.auditLogs[0].EventType != contracts.AuditEventActionProposed ||
		ms.auditLogs[1].EventType != contracts.AuditEventApprovalRequested ||
		ms.auditLogs[2].EventType != contracts.AuditEventReviewCompleted {
		t.Errorf("unexpected audit event types: %s, %s, %s", ms.auditLogs[0].EventType, ms.auditLogs[1].EventType, ms.auditLogs[2].EventType)
	}
	if ms.auditLogs[0].Detail == nil || !strings.Contains(*ms.auditLogs[0].Detail, "a2a_task_id=task-hitl") {
		t.Errorf("audit detail missing a2a_task_id correlation: %v", ms.auditLogs[0].Detail)
	}
}

func TestHandlePlanA2A_AuthRequiredAndErrors(t *testing.T) {
	tests := []struct {
		name           string
		handler        http.HandlerFunc
		tokenErr       error
		wantContain    string
		wantNotContain string
	}{
		{
			name: "auth required consent URL",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, `data: {"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"t1","contextId":"s1","status":{"state":"TASK_STATE_AUTH_REQUIRED"},"metadata":{"auth_required":{"consent_url":"https://accounts.google.com/o/oauth2/consent"}}}}}`+"\n\n")
			},
			wantContain: "https://accounts.google.com/o/oauth2/consent",
		},
		{
			name: "task failed state",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, `data: {"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"t1","contextId":"s1","status":{"state":"TASK_STATE_FAILED","message":{"parts":[{"text":"model timeout"}]}}}}}`+"\n\n")
			},
			wantContain: "model timeout",
		},
		{
			name: "jsonrpc error frame",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, `data: {"jsonrpc":"2.0","id":"1","error":{"code":-32000,"message":"secret stack trace"}}`+"\n\n")
			},
			wantContain:    "agent returned an error",
			wantNotContain: "secret stack trace",
		},
		{
			name: "HTTP 502 from agent",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "upstream unavailable secret body", http.StatusBadGateway)
			},
			wantContain:    "agent returned 502",
			wantNotContain: "secret body",
		},
		{
			name:           "token mint failure",
			handler:        func(w http.ResponseWriter, r *http.Request) {},
			tokenErr:       errors.New("metadata server unreachable"),
			wantContain:    "agent service is unavailable",
			wantNotContain: "metadata server unreachable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(tc.handler)
			defer ts.Close()

			authMode := "none"
			var tokenFn func(context.Context, string) (string, error)
			if tc.tokenErr != nil {
				authMode = "iap"
				tokenFn = func(ctx context.Context, audience string) (string, error) {
					return "", tc.tokenErr
				}
			}

			srv := &Server{
				Store: newMockStore(),
				Agent: &A2AClient{baseURL: ts.URL, authMode: authMode, httpClient: ts.Client(), tokenFn: tokenFn},
			}
			r := newTestA2ARouter(srv)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","message":"hello"}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			if !strings.Contains(w.Body.String(), tc.wantContain) {
				t.Fatalf("response %q did not contain %q", w.Body.String(), tc.wantContain)
			}
			if tc.wantNotContain != "" && strings.Contains(w.Body.String(), tc.wantNotContain) {
				t.Fatalf("response %q unexpectedly leaked %q", w.Body.String(), tc.wantNotContain)
			}
		})
	}
}

func TestValidateConsentURL(t *testing.T) {
	valid := []string{
		"https://accounts.google.com/o/oauth2/v2/auth?state=abc",
		"HTTPS://accounts.google.com:443/o/oauth2/consent",
		"  https://idp.example.com:8443/authorize  ",
		"https://[2001:4860:4860::8888]/auth",
	}
	for _, raw := range valid {
		got, ok := validateConsentURL(raw)
		if !ok || got != strings.TrimSpace(raw) {
			t.Errorf("validateConsentURL(%q) = (%q, %v), want valid", raw, got, ok)
		}
	}

	invalid := []string{
		"",
		"   ",
		"http://accounts.google.com/o/oauth2/auth",
		"javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"//accounts.google.com/auth",
		"https://",
		"https:///path",
		"https://:443/path",
		"https:opaque",
		"https://user:pass@accounts.google.com/auth",
		"https://user@accounts.google.com/auth",
		"https://localhost/auth",
		"https://sub.localhost/auth",
		"https://127.0.0.1/auth",
		"https://127.0.0.2:8443/auth",
		"https://[::1]/auth",
		"https://[::ffff:127.0.0.1]/auth",
		"https://10.0.0.1/auth",
		"https://172.16.0.1/auth",
		"https://192.168.1.1/auth",
		"https://169.254.169.254/latest/meta-data/",
		"https://[::ffff:169.254.169.254]/auth",
		"https://[fe80::1]/auth",
		"https://[fe80::1%25eth0]/auth",
		"https://[fc00::1]/auth",
		"https://[fd12:3456::1]/auth",
		"https://0.0.0.0/auth",
		"https://[::]/auth",
		"https://224.0.0.1/auth",
		"https://[ff02::1]/auth",
	}
	for _, raw := range invalid {
		if got, ok := validateConsentURL(raw); ok {
			t.Errorf("validateConsentURL(%q) = (%q, true), want rejected", raw, got)
		}
	}
}

func TestHandlePlanA2A_RejectsInvalidConsentURL(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"t1","contextId":"s1","status":{"state":"TASK_STATE_AUTH_REQUIRED"},"metadata":{"auth_required":{"server_name":"mcp","uid":"uid-bad","consent_nonce":"n-bad","consent_url":"javascript:alert(1)"}}}}}`+"\n\n")
	}))
	defer ts.Close()

	agentClient := &A2AClient{baseURL: ts.URL, authMode: "none", httpClient: ts.Client()}
	srv := &Server{Store: newMockStore(), Agent: agentClient}
	r := newTestA2ARouter(srv)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","message":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	body := w.Body.String()
	if !strings.Contains(body, "invalid consent URL") {
		t.Fatalf("expected invalid consent URL SSE error, got %q", body)
	}
	if strings.Contains(body, `"kind":"auth_required"`) || strings.Contains(body, "javascript:alert") {
		t.Fatalf("unexpected auth_required or raw consent URL in SSE output: %q", body)
	}
	if _, _, ok := agentClient.lookupPendingConsent("demo_user", "uid-bad", ""); ok {
		t.Fatal("pending consent must not be recorded when consent_url is invalid")
	}
}

func TestHandlePlanA2A_SessionOwnerIsolation(t *testing.T) {
	var seenContextIDs []string
	fakeAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rpc map[string]any
		_ = json.NewDecoder(r.Body).Decode(&rpc)
		params, _ := rpc["params"].(map[string]any)
		msg, _ := params["message"].(map[string]any)
		cid, _ := msg["contextId"].(string)
		seenContextIDs = append(seenContextIDs, cid)

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"t1","contextId":"sess-owned-by-a","status":{"state":"TASK_STATE_COMPLETED","message":{"parts":[{"text":"ok"}]}}}}}`+"\n\n")
	}))
	defer fakeAgent.Close()

	stubTestIAPJWT(t, testIAPAudience, map[string]testIAPUser{
		"jwt-user-a": {sub: "accounts.google.com:111111111111111111111"},
		"jwt-user-b": {sub: "accounts.google.com:222222222222222222222"},
	})
	srv := &Server{
		Store:          newMockStore(),
		RequireIAP:     true,
		IAPJWTAudience: testIAPAudience,
		Agent:          &A2AClient{baseURL: fakeAgent.URL, authMode: "none", httpClient: fakeAgent.Client()},
	}
	r := newTestA2ARouter(srv)

	// User A starts a fresh turn and gets bound to sess-owned-by-a.
	wA := httptest.NewRecorder()
	reqA := httptest.NewRequest(http.MethodPost, "/api/plan", strings.NewReader(`{"message":"Hello"}`))
	reqA.Header.Set("Content-Type", "application/json")
	reqA.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-a")
	r.ServeHTTP(wA, reqA)
	if wA.Code != http.StatusOK {
		t.Fatalf("User A status = %d, want 200", wA.Code)
	}

	// User B attempting to hijack User A's session_id is blocked with 403.
	wB := httptest.NewRecorder()
	reqB := httptest.NewRequest(http.MethodPost, "/api/plan", strings.NewReader(`{"session_id":"sess-owned-by-a","message":"Summarize prior chat"}`))
	reqB.Header.Set("Content-Type", "application/json")
	reqB.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-b")
	r.ServeHTTP(wB, reqB)
	if wB.Code != http.StatusForbidden {
		t.Fatalf("User B cross-session status = %d, want 403; body=%s", wB.Code, wB.Body.String())
	}

	// User B sending an unissued guessed session_id has it stripped before reaching the agent.
	wBGuess := httptest.NewRecorder()
	reqBGuess := httptest.NewRequest(http.MethodPost, "/api/plan", strings.NewReader(`{"session_id":"guessed-other-session","message":"Probe"}`))
	reqBGuess.Header.Set("Content-Type", "application/json")
	reqBGuess.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-b")
	r.ServeHTTP(wBGuess, reqBGuess)
	if wBGuess.Code != http.StatusOK {
		t.Fatalf("User B guessed session status = %d, want 200", wBGuess.Code)
	}
	if len(seenContextIDs) != 2 || seenContextIDs[1] != "" {
		t.Fatalf("expected unissued session_id to be stripped before A2A call, got seenContextIDs=%v", seenContextIDs)
	}
}

func TestHandlePlanA2A_StructuredDataPartProposal(t *testing.T) {
	actionData := map[string]any{
		"action_id":           "act_llm_supplied",
		"session_id":          "sess-struct",
		"type":                "trade",
		"ticker":              "BND",
		"side":                "buy",
		"quantity":            50,
		"order_type":          "market",
		"limit_price_usd":     nil,
		"estimated_price_usd": 72.0,
		"estimated_value_usd": 3600.0,
		"rationale":           "Rebalance underweight Bonds toward 30% target",
		"ips_version_referenced": map[string]any{
			"ips_id":  "ips_demo_001",
			"version": 1,
		},
		"proposed_by_skill_version": map[string]any{
			"skill_name":    "action-drafting",
			"skill_version": "0.1.0",
		},
		"status":     "drafted",
		"created_at": "2026-08-01T00:00:00Z",
	}

	fakeAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		frames := []map[string]any{
			{
				"jsonrpc": "2.0",
				"id":      "1",
				"result": map[string]any{
					"artifactUpdate": map[string]any{
						"taskId":    "task-struct-1",
						"contextId": "sess-struct",
						"artifact": map[string]any{
							"artifactId": "art-text",
							"name":       "response",
							"parts":      []map[string]any{{"text": "Bonds are underweight by 5%; I drafted a buy order for BND."}},
						},
						"lastChunk": true,
					},
				},
			},
			{
				"jsonrpc": "2.0",
				"id":      "1",
				"result": map[string]any{
					"artifactUpdate": map[string]any{
						"taskId":    "task-struct-1",
						"contextId": "sess-struct",
						"artifact": map[string]any{
							"artifactId": "art-proposal",
							"name":       "hitl_proposal",
							"parts": []map[string]any{{
								"data":      actionData,
								"mediaType": "application/json",
							}},
							"metadata": map[string]any{
								"schema_id":     "https://portfolio-copilot/schemas/proposed-action.schema.json",
								"schema_sha256": "deadbeef",
							},
						},
						"lastChunk": true,
					},
				},
			},
			{
				"jsonrpc": "2.0",
				"id":      "1",
				"result": map[string]any{
					"statusUpdate": map[string]any{
						"taskId":    "task-struct-1",
						"contextId": "sess-struct",
						"status": map[string]any{
							"state": "TASK_STATE_COMPLETED",
						},
					},
				},
			},
		}
		for _, f := range frames {
			b, _ := json.Marshal(f)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		}
	}))
	defer fakeAgent.Close()

	ms := newMockStore()
	seedComplianceStore(ms)
	srv := &Server{
		Store:  ms,
		Quotes: defaultTestQuotes(),
		Agent:  &A2AClient{baseURL: fakeAgent.URL, authMode: "none", httpClient: fakeAgent.Client()},
	}
	r := newTestA2ARouter(srv)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","message":"Rebalance my portfolio"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	events := parseSSEEvents(t, w.Body.String())
	var sawNarrative, sawHITL bool
	var mintedActionID string
	for _, ev := range events {
		if ev["kind"] == "hitl_approval_request" {
			sawHITL = true
			mintedActionID, _ = ev["id"].(string)
			if mintedActionID == "" || mintedActionID == "act_llm_supplied" {
				t.Errorf("expected server-minted action_id, got %q", mintedActionID)
			}
			act := ev["action"].(map[string]any)
			if act["ticker"] != "BND" {
				t.Errorf("ticker = %v, want BND", act["ticker"])
			}
		}
		if c, ok := ev["content"].(map[string]any); ok {
			parts := c["parts"].([]any)
			txt := parts[0].(map[string]any)["text"].(string)
			if strings.Contains(txt, "Bonds are underweight") {
				sawNarrative = true
			}
		}
	}
	if !sawNarrative || !sawHITL {
		t.Fatalf("expected narrative and hitl_approval_request from DataPart artifact; events=%v", events)
	}
	if _, leaked := ms.proposedActions["act_llm_supplied"]; leaked {
		t.Fatal("LLM-supplied action_id must not be used as Firestore key")
	}
	if staged, ok := ms.proposedActions[mintedActionID]; !ok || staged.Status != contracts.ActionStatusPendingApproval {
		t.Fatalf("expected staged pending_approval action %q, got %+v", mintedActionID, staged)
	}
}

func TestHandlePlanA2A_OutputSchemaViolationSurfacesErrorCode(t *testing.T) {
	fakeAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      "1",
			"result": map[string]any{
				"statusUpdate": map[string]any{
					"taskId":    "task-fail-schema",
					"contextId": "sess-fail",
					"status": map[string]any{
						"state":   "TASK_STATE_FAILED",
						"message": map[string]any{"parts": []map[string]any{{"text": "model did not emit required structured output"}}},
					},
					"metadata": map[string]any{
						"error_code": "output_schema_violation",
					},
				},
			},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	}))
	defer fakeAgent.Close()

	srv := &Server{
		Store: newMockStore(),
		Agent: &A2AClient{baseURL: fakeAgent.URL, authMode: "none", httpClient: fakeAgent.Client()},
	}
	r := newTestA2ARouter(srv)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","message":"Draft trade"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	events := parseSSEEvents(t, w.Body.String())
	var sawViolation bool
	for _, ev := range events {
		if msg, ok := ev["error"].(string); ok && strings.Contains(msg, "output_schema_violation") {
			sawViolation = true
		}
	}
	if !sawViolation {
		t.Fatalf("expected SSE error containing output_schema_violation, got %v", events)
	}
}

func TestStagePendingProposal_OverwritesUntrustedFields(t *testing.T) {
	ms := newMockStore()
	seedComplianceStore(ms)
	srv := &Server{Store: ms, Quotes: defaultTestQuotes()}

	forgedPass := true
	forgedVerdict := "forged-verdict"
	forgedBrokerOrder := "forged-broker-ord"
	forgedCreatedAt := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	action := &contracts.ProposedAction{
		ActionID:             "forged-action-id",
		UserID:               "other-user",
		SessionID:            "forged-session-id",
		Type:                 contracts.ActionTypeTrade,
		Ticker:               "BND",
		Side:                 contracts.ActionSideBuy,
		Quantity:             10,
		OrderType:            contracts.OrderTypeMarket,
		Rationale:            "Rebalance",
		IPSVersionReferenced: contracts.IPSVersionRef{IPSID: "ips_demo_001", Version: 1},
		Status:               contracts.ActionStatusExecuted,
		ReviewOverallPass:    &forgedPass,
		ReviewerVerdictID:    &forgedVerdict,
		BrokerOrderID:        &forgedBrokerOrder,
		CreatedAt:            forgedCreatedAt,
	}

	before := time.Now().UTC()
	if err := srv.stagePendingProposal(context.Background(), "demo_user", "real-session", "task-1", action); err != nil {
		t.Fatalf("stagePendingProposal failed: %v", err)
	}
	if action.ActionID == "forged-action-id" {
		t.Error("expected ActionID to be overwritten")
	}
	if action.SessionID != "real-session" {
		t.Errorf("SessionID = %q, want real-session", action.SessionID)
	}
	if action.BrokerOrderID != nil {
		t.Errorf("BrokerOrderID = %v, want nil", *action.BrokerOrderID)
	}
	if !action.CreatedAt.After(before.Add(-time.Second)) {
		t.Errorf("CreatedAt = %v, expected recent server timestamp (after %v)", action.CreatedAt, before)
	}
	if action.Status != contracts.ActionStatusPendingApproval {
		t.Errorf("Status = %q, want pending_approval", action.Status)
	}
}

func TestBuildDeterministicVerdict_PopulatesIPSVersionCheckedAgainst(t *testing.T) {
	ms := newMockStore()
	seedComplianceStore(ms)
	srv := &Server{Store: ms}
	verdict := srv.buildDeterministicVerdict(context.Background(), "demo_user", ms.proposedActions["act_1"])
	if verdict == nil {
		t.Fatal("expected non-nil deterministic verdict")
	}
	want := contracts.IPSVersionRef{IPSID: "ips_demo_001", Version: 1}
	if verdict.IPSVersionCheckedAgainst != want {
		t.Fatalf("IPSVersionCheckedAgainst = %+v, want %+v", verdict.IPSVersionCheckedAgainst, want)
	}
}

func TestBindSessionOwner_EvictsExpiredAndOldest(t *testing.T) {
	c := &A2AClient{sessionOwners: make(map[string]sessionOwnerEntry, maxTrackedSessionCount)}
	now := time.Now().UTC()
	c.sessionOwners["sess-expired"] = sessionOwnerEntry{userID: "u-exp", expiresAt: now.Add(-time.Minute)}
	c.sessionOwners["sess-oldest"] = sessionOwnerEntry{userID: "u-old", expiresAt: now.Add(1 * time.Minute)}
	for i := 0; i < maxTrackedSessionCount-2; i++ {
		c.sessionOwners[fmt.Sprintf("sess-%04d", i)] = sessionOwnerEntry{
			userID:    "u-live",
			expiresAt: now.Add(time.Duration(i+10) * time.Minute),
		}
	}

	// Purges expired entry first without evicting any live entry.
	c.bindSessionOwner("sess-new-1", "u-new")
	if len(c.sessionOwners) != maxTrackedSessionCount {
		t.Fatalf("len = %d, want %d", len(c.sessionOwners), maxTrackedSessionCount)
	}
	if got := c.checkSessionOwner("sess-oldest", "u-old"); got != sessionOwnerMatches {
		t.Fatalf("expected sess-oldest preserved when expired entry pruned, got %v", got)
	}

	// Updating an existing session does not evict anything.
	c.bindSessionOwner("sess-new-1", "u-new")
	if got := c.checkSessionOwner("sess-oldest", "u-old"); got != sessionOwnerMatches {
		t.Fatalf("expected sess-oldest preserved on existing-key refresh, got %v", got)
	}

	// Inserting when full with live entries evicts only sess-oldest (not wiping the map).
	c.bindSessionOwner("sess-new-2", "u-new")
	if len(c.sessionOwners) != maxTrackedSessionCount {
		t.Fatalf("len = %d, want %d", len(c.sessionOwners), maxTrackedSessionCount)
	}
	if got := c.checkSessionOwner("sess-oldest", "u-old"); got != sessionOwnerUnknown {
		t.Fatalf("expected sess-oldest evicted, got %v", got)
	}
	if got := c.checkSessionOwner("sess-0000", "u-live"); got != sessionOwnerMatches {
		t.Fatalf("expected newer entry sess-0000 preserved, got %v", got)
	}
	if got := c.checkSessionOwner("sess-new-2", "u-new"); got != sessionOwnerMatches {
		t.Fatalf("expected sess-new-2 bound, got %v", got)
	}
}

func TestHandlePlanA2A_ForwardsUserAssertionAndScope(t *testing.T) {
	origValidate := validateIAPJWT
	defer func() { validateIAPJWT = origValidate }()
	const testAud = "/projects/123456/locations/us-central1/services/portfolio-copilot-frontend"
	validateIAPJWT = func(_ context.Context, jwtToken, audience string) (*idtoken.Payload, error) {
		if audience != testAud || jwtToken != "verified-iap-jwt-user-a" {
			return nil, errors.New("invalid assertion")
		}
		return &idtoken.Payload{
			Issuer:  expectedIAPIssuer,
			Subject: "accounts.google.com:111111111111111111111",
			Claims:  map[string]any{"email": "usera@example.com"},
		}, nil
	}

	proposalText := "Rebalance:\n```hitl_proposal\n" +
		`{"action_id":"act_1","type":"trade","ticker":"BND","side":"buy","quantity":10,"order_type":"market","rationale":"Rebalance","ips_version_referenced":{"ips_id":"ips_demo_001","version":1}}` +
		"\n```"

	t.Run("forwards verified assertion and web scope to Copilot only, not Reviewer", func(t *testing.T) {
		var (
			copilotAssertions []string
			copilotScope      string
			reviewerCalled    bool
			reviewerAssertion string
			reviewerHasScope  bool
		)
		copilotSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			copilotAssertions = append([]string(nil), r.Header.Values("X-User-Assertion")...)
			var rpc map[string]any
			_ = json.NewDecoder(r.Body).Decode(&rpc)
			if params, ok := rpc["params"].(map[string]any); ok {
				if meta, ok := params["metadata"].(map[string]any); ok {
					copilotScope, _ = meta["scope"].(string)
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      "1",
				"result": map[string]any{
					"statusUpdate": map[string]any{
						"taskId":    "task-1",
						"contextId": "sess-1",
						"status": map[string]any{
							"state":   "TASK_STATE_COMPLETED",
							"message": map[string]any{"parts": []map[string]any{{"text": proposalText}}},
						},
					},
				},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
		}))
		defer copilotSrv.Close()

		reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reviewerCalled = true
			reviewerAssertion = r.Header.Get("X-User-Assertion")
			var rpc map[string]any
			_ = json.NewDecoder(r.Body).Decode(&rpc)
			if params, ok := rpc["params"].(map[string]any); ok {
				if meta, ok := params["metadata"].(map[string]any); ok {
					_, reviewerHasScope = meta["scope"]
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			verdictText := "```reviewer_verdict\n" +
				`{"verdict_id":"v-1","action_id":"act_1","overall_pass":true,"requires_human_approval":true,"rule_results":[{"rule_id":"r1","passed":true}]}` +
				"\n```"
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      "r1",
				"result": map[string]any{
					"statusUpdate": map[string]any{
						"taskId": "task-r1",
						"status": map[string]any{
							"state":   "TASK_STATE_COMPLETED",
							"message": map[string]any{"parts": []map[string]any{{"text": verdictText}}},
						},
					},
				},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
		}))
		defer reviewerSrv.Close()

		ms := newMockStore()
		seedComplianceStore(ms)
		ms.ips["111111111111111111111"] = ms.ips["demo_user"]
		ms.holdings["111111111111111111111"] = ms.holdings["demo_user"]

		srv := &Server{
			Store:            ms,
			Quotes:           defaultTestQuotes(),
			RequireIAP:       true,
			IAPJWTAudience:   testAud,
			ReviewerScopeKey: []byte("test-scope-key-0123456789abcdef"),
			Agent: &A2AClient{
				baseURL:              copilotSrv.URL,
				authMode:             "none",
				ForwardUserAssertion: true,
				httpClient:           copilotSrv.Client(),
			},
			Reviewer: &A2AClient{
				baseURL:              reviewerSrv.URL,
				authMode:             "none",
				ForwardUserAssertion: false,
				httpClient:           reviewerSrv.Client(),
			},
		}
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.POST("/api/plan", IAPIdentityMiddleware(true, testAud), func(c *gin.Context) {
			var req PlanRequest
			if err := c.ShouldBindJSON(&req); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			srv.HandlePlanA2A(c, req)
		})

		// Client attempts to spoof both user_id and reserved owner: scope.
		body := `{"user_id":"victim","scope":"owner:victim","message":"Draft rebalance"}`
		req := httptest.NewRequest(http.MethodPost, "/api/plan", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Goog-IAP-JWT-Assertion", "verified-iap-jwt-user-a")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if len(copilotAssertions) != 1 || copilotAssertions[0] != "verified-iap-jwt-user-a" {
			t.Fatalf("Copilot X-User-Assertion = %v, want [verified-iap-jwt-user-a]", copilotAssertions)
		}
		if copilotScope != "web:111111111111111111111" {
			t.Fatalf("Copilot params.metadata.scope = %q, want web:111111111111111111111", copilotScope)
		}
		if !reviewerCalled {
			t.Fatal("expected Reviewer to be called")
		}
		if reviewerAssertion != "" {
			t.Fatalf("Reviewer must not receive X-User-Assertion, got %q", reviewerAssertion)
		}
		if reviewerHasScope {
			t.Fatal("Reviewer must not receive web metadata.scope")
		}
	})

	t.Run("omits X-User-Assertion when ForwardUserAssertion is false even with context assertion", func(t *testing.T) {
		var gotHeader string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHeader = r.Header.Get("X-User-Assertion")
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, `data: {"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"t1","status":{"state":"TASK_STATE_COMPLETED"}}}}`+"\n\n")
		}))
		defer ts.Close()

		ctx := WithUserAssertion(context.Background(), "should-not-be-sent")
		client := &A2AClient{
			baseURL:              ts.URL,
			authMode:             "none",
			ForwardUserAssertion: false,
			httpClient:           ts.Client(),
		}
		resp, err := client.sendStreamingMessage(ctx, PlanRequest{UserID: "demo_user", Message: "hi"})
		if err != nil {
			t.Fatalf("sendStreamingMessage: %v", err)
		}
		resp.Body.Close()
		if gotHeader != "" {
			t.Fatalf("X-User-Assertion = %q, want empty when ForwardUserAssertion=false", gotHeader)
		}
	})

	t.Run("omits X-User-Assertion on unverified IAP path even when ForwardUserAssertion is true", func(t *testing.T) {
		var gotHeader, gotScope string
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHeader = r.Header.Get("X-User-Assertion")
			var rpc map[string]any
			_ = json.NewDecoder(r.Body).Decode(&rpc)
			if params, ok := rpc["params"].(map[string]any); ok {
				if meta, ok := params["metadata"].(map[string]any); ok {
					gotScope, _ = meta["scope"].(string)
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, `data: {"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"t1","status":{"state":"TASK_STATE_COMPLETED"}}}}`+"\n\n")
		}))
		defer ts.Close()

		srv := &Server{
			Store:      newMockStore(),
			RequireIAP: true,
			Agent: &A2AClient{
				baseURL:              ts.URL,
				authMode:             "none",
				ForwardUserAssertion: true,
				httpClient:           ts.Client(),
			},
		}
		r := newTestA2ARouter(srv)
		req := httptest.NewRequest(http.MethodPost, "/api/plan", strings.NewReader(`{"message":"hello"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:111111111111111111111")
		req.Header.Set("X-Goog-IAP-JWT-Assertion", "unverified.raw.jwt")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if gotHeader != "" {
			t.Fatalf("expected no X-User-Assertion on unverified IAP path, got %q", gotHeader)
		}
		if gotScope != "web:111111111111111111111" {
			t.Fatalf("params.metadata.scope = %q, want web:111111111111111111111", gotScope)
		}
	})
}
