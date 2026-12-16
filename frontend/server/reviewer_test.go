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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/mcpserver"
)

func TestNewReviewerClientFromEnv(t *testing.T) {
	t.Setenv("REVIEWER_AGENT_URL", "")
	if got := NewReviewerClientFromEnv(); got != nil {
		t.Fatalf("expected nil when REVIEWER_AGENT_URL unset, got %+v", got)
	}

	t.Setenv("REVIEWER_AGENT_URL", "https://reviewer.run.app/")
	t.Setenv("AGENT_IAP_AUDIENCE", "aud-from-agent")
	t.Setenv("REVIEWER_IAP_AUDIENCE", "")
	t.Setenv("REVIEWER_AUTH_MODE", "")
	t.Setenv("AGENT_AUTH_MODE", "iap")
	t.Setenv("FORWARD_USER_ASSERTION", "true")
	got := NewReviewerClientFromEnv()
	if got == nil {
		t.Fatal("expected non-nil Reviewer client")
	}
	if got.baseURL != "https://reviewer.run.app" || got.iapAudience != "aud-from-agent" || got.authMode != "iap" {
		t.Errorf("unexpected reviewer client config: %+v", got)
	}
	if got.ForwardUserAssertion {
		t.Error("Reviewer ForwardUserAssertion = true, want false even when FORWARD_USER_ASSERTION=true")
	}
}

func TestHandlePlanA2A_IndependentReviewerVerdictAndFailClosed(t *testing.T) {
	proposalText := "Rebalance proposal:\n\n```hitl_proposal\n" +
		`{"action_id":"act_rev_1","type":"trade","ticker":"BND","side":"buy","quantity":50,"order_type":"market","estimated_price_usd":72.0,"estimated_value_usd":3600.0,"rationale":"Bring Bonds into target band","ips_version_referenced":{"ips_id":"ips_demo_001","version":1}}` +
		"\n```"

	newFakeCopilot := func(text string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      "1",
				"result": map[string]any{
					"statusUpdate": map[string]any{
						"taskId":    "task-copilot-1",
						"contextId": "sess-rev-1",
						"status": map[string]any{
							"state":   "TASK_STATE_COMPLETED",
							"message": map[string]any{"parts": []map[string]any{{"text": text}}},
						},
					},
				},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
		}))
	}

	extractPromptActionID := func(r *http.Request) string {
		var rpc map[string]any
		_ = json.NewDecoder(r.Body).Decode(&rpc)
		params, _ := rpc["params"].(map[string]any)
		msg, _ := params["message"].(map[string]any)
		parts, _ := msg["parts"].([]any)
		if len(parts) > 0 {
			txt, _ := parts[0].(map[string]any)["text"].(string)
			if m := regexp.MustCompile(`"action_id":"([^"]+)"`).FindStringSubmatch(txt); len(m) == 2 {
				return m[1]
			}
		}
		return ""
	}

	t.Run("independent reviewer passes and emits reviewer progress + REVIEW_COMPLETED audit", func(t *testing.T) {
		copilotSrv := newFakeCopilot(proposalText)
		defer copilotSrv.Close()

		reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			actionID := extractPromptActionID(r)
			w.Header().Set("Content-Type", "text/event-stream")
			verdictText := fmt.Sprintf(
				"Trade is compliant.\n```reviewer_verdict\n"+
					`{"verdict_id":"v-1","action_id":%q,"overall_pass":true,"requires_human_approval":true,"rule_results":[{"rule_id":"qualitative_rationale_check","description":"Rationale matches drift","passed":true}]}`+
					"\n```",
				actionID,
			)
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      "r1",
				"result": map[string]any{
					"statusUpdate": map[string]any{
						"taskId":    "task-reviewer-1",
						"contextId": "sess-r1",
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
		srv := &Server{
			Store:    ms,
			Quotes:   defaultTestQuotes(),
			Agent:    &A2AClient{baseURL: copilotSrv.URL, authMode: "none", httpClient: copilotSrv.Client()},
			Reviewer: &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()},
		}
		r := newTestA2ARouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","message":"Draft rebalance"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		events := parseSSEEvents(t, w.Body.String())
		var sawReviewerStage, sawPassVerdict, sawQualRule bool
		for _, ev := range events {
			if ev["kind"] == "progress" && ev["stage"] == "reviewer" {
				sawReviewerStage = true
			}
			if ev["kind"] == "hitl_approval_request" {
				v, ok := ev["reviewer_verdict"].(map[string]any)
				if ok && v["overall_pass"] == true {
					sawPassVerdict = true
					for _, rawRule := range v["rule_results"].([]any) {
						if rawRule.(map[string]any)["rule_id"] == "qualitative_rationale_check" {
							sawQualRule = true
						}
					}
				}
			}
		}
		if !sawReviewerStage || !sawPassVerdict || !sawQualRule {
			t.Fatalf("expected reviewer stage, pass verdict, and qualitative rule; events=%v", events)
		}

		var sawReviewAudit bool
		for _, log := range ms.auditLogs {
			if log.EventType == contracts.AuditEventReviewCompleted && log.Detail != nil && strings.Contains(*log.Detail, "reviewer_task_id=task-reviewer-1") {
				sawReviewAudit = true
			}
		}
		if !sawReviewAudit {
			t.Fatalf("expected REVIEW_COMPLETED audit entry with reviewer_task_id, got %+v", ms.auditLogs)
		}
	})

	t.Run("reviewer cannot override deterministic Go IPS rule failure (defense-in-depth)", func(t *testing.T) {
		excludedProposal := strings.ReplaceAll(proposalText, `"BND"`, `"GME"`)
		copilotSrv := newFakeCopilot(excludedProposal)
		defer copilotSrv.Close()

		// Compromised/hallucinating reviewer erroneously reports overall_pass: true
		reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			actionID := extractPromptActionID(r)
			w.Header().Set("Content-Type", "text/event-stream")
			verdictText := fmt.Sprintf(
				"```reviewer_verdict\n"+
					`{"verdict_id":"v-2","action_id":%q,"overall_pass":true,"requires_human_approval":false,"rule_results":[{"rule_id":"excluded_ticker","description":"overridden","passed":true}]}`+
					"\n```",
				actionID,
			)
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      "r2",
				"result": map[string]any{
					"statusUpdate": map[string]any{
						"taskId": "task-reviewer-2",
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
		srv := &Server{
			Store:    ms,
			Quotes:   defaultTestQuotes(),
			Agent:    &A2AClient{baseURL: copilotSrv.URL, authMode: "none", httpClient: copilotSrv.Client()},
			Reviewer: &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()},
		}
		r := newTestA2ARouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","message":"Buy GME"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		events := parseSSEEvents(t, w.Body.String())
		for _, ev := range events {
			if ev["kind"] == "hitl_approval_request" {
				v := ev["reviewer_verdict"].(map[string]any)
				if v["overall_pass"] != false {
					t.Fatalf("expected deterministic floor to force overall_pass=false, got %v", v)
				}
				return
			}
		}
		t.Fatalf("missing hitl_approval_request event")
	})

	t.Run("reviewer service outage fails closed with reviewer_service_availability", func(t *testing.T) {
		copilotSrv := newFakeCopilot(proposalText)
		defer copilotSrv.Close()

		reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		}))
		defer reviewerSrv.Close()

		ms := newMockStore()
		seedComplianceStore(ms)
		srv := &Server{
			Store:    ms,
			Quotes:   defaultTestQuotes(),
			Agent:    &A2AClient{baseURL: copilotSrv.URL, authMode: "none", httpClient: copilotSrv.Client()},
			Reviewer: &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()},
		}
		r := newTestA2ARouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","message":"Draft rebalance"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		events := parseSSEEvents(t, w.Body.String())
		for _, ev := range events {
			if ev["kind"] == "hitl_approval_request" {
				v := ev["reviewer_verdict"].(map[string]any)
				if v["overall_pass"] != false {
					t.Fatalf("expected fail-closed overall_pass=false on reviewer outage, got %v", v)
				}
				var sawAvailFail bool
				for _, rawRule := range v["rule_results"].([]any) {
					m := rawRule.(map[string]any)
					if m["rule_id"] == "reviewer_service_availability" && m["passed"] == false {
						sawAvailFail = true
					}
				}
				if !sawAvailFail {
					t.Fatalf("expected reviewer_service_availability failed rule, got %v", v["rule_results"])
				}
				return
			}
		}
		t.Fatalf("missing hitl_approval_request event")
	})

	t.Run("mints and forwards signed scope_token when ReviewerScopeKey is configured", func(t *testing.T) {
		copilotSrv := newFakeCopilot(proposalText)
		defer copilotSrv.Close()

		var gotReviewerPrompt, gotScopeHeader string
		reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotScopeHeader = r.Header.Get(mcpserver.ReviewerScopeTokenHeader)
			var rpc map[string]any
			_ = json.NewDecoder(r.Body).Decode(&rpc)
			params, _ := rpc["params"].(map[string]any)
			msg, _ := params["message"].(map[string]any)
			parts, _ := msg["parts"].([]any)
			if len(parts) > 0 {
				gotReviewerPrompt, _ = parts[0].(map[string]any)["text"].(string)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			verdictText := "```reviewer_verdict\n" +
				`{"verdict_id":"v-scope","action_id":"act_rev_1","overall_pass":true,"requires_human_approval":true,"rule_results":[]}` +
				"\n```"
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      "r3",
				"result": map[string]any{
					"statusUpdate": map[string]any{
						"taskId": "task-reviewer-3",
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

		scopeKey := []byte("test-reviewer-scope-key-0123456789")
		ms := newMockStore()
		seedComplianceStore(ms)
		srv := &Server{
			Store:            ms,
			Quotes:           defaultTestQuotes(),
			ReviewerScopeKey: scopeKey,
			Agent:            &A2AClient{baseURL: copilotSrv.URL, authMode: "none", httpClient: copilotSrv.Client()},
			Reviewer:         &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()},
		}
		r := newTestA2ARouter(srv)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/plan", bytes.NewBufferString(`{"user_id":"demo_user","message":"Draft rebalance"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if gotScopeHeader == "" {
			t.Fatalf("expected %s header on reviewer request", mcpserver.ReviewerScopeTokenHeader)
		}
		if strings.Contains(gotReviewerPrompt, "scope_token") || strings.Contains(gotReviewerPrompt, gotScopeHeader) {
			t.Fatalf("reviewer prompt must not contain scope_token, got: %s", gotReviewerPrompt)
		}
		m := regexp.MustCompile(`"action_id":"([^"]+)"`).FindStringSubmatch(gotReviewerPrompt)
		if len(m) != 2 {
			t.Fatalf("expected action_id in reviewer prompt, got: %s", gotReviewerPrompt)
		}
		principal, claims, err := mcpserver.VerifyScopeToken(scopeKey, gotScopeHeader, time.Now().UTC())
		if err != nil || principal.Sub != "demo_user" || claims.ActionID != m[1] {
			t.Fatalf("VerifyScopeToken failed: principal=%+v claims=%+v err=%v", principal, claims, err)
		}
	})

	t.Run("fails closed when RequireIAP is true and ReviewerScopeKey is missing", func(t *testing.T) {
		called := false
		reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))
		defer reviewerSrv.Close()

		ms := newMockStore()
		seedComplianceStore(ms)
		srv := &Server{
			Store:      ms,
			Quotes:     defaultTestQuotes(),
			RequireIAP: true,
			Reviewer:   &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()},
		}
		verdict := srv.reviewProposedAction(t.Context(), nil, "demo_user", ms.proposedActions["act_1"])
		if verdict == nil || verdict.OverallPass {
			t.Fatalf("expected fail-closed verdict when ReviewerScopeKey missing in IAP mode, got %+v", verdict)
		}
		if called {
			t.Fatal("reviewer agent must not be called when ReviewerScopeKey is missing in IAP mode")
		}
	})

	t.Run("parses structured reviewer_verdict A2A DataPart artifact without text fences", func(t *testing.T) {
		verdictData := map[string]any{
			"verdict_id": "v-struct-1",
			"action_id":  "act_1",
			"ips_version_checked_against": map[string]any{
				"ips_id":  "ips_demo_001",
				"version": 1,
			},
			"rule_results": []map[string]any{{
				"rule_id":     "qualitative_rationale_check",
				"description": "Rationale aligns with target band drift",
				"passed":      true,
				"detail":      nil,
			}},
			"overall_pass":            true,
			"requires_human_approval": true,
			"reviewer_skill_version": map[string]any{
				"skill_name":    "private-reviewer",
				"skill_version": "0.1.0",
			},
			"reviewed_at": "2026-08-01T00:00:00Z",
		}

		reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			frames := []map[string]any{
				{
					"jsonrpc": "2.0",
					"id":      "r1",
					"result": map[string]any{
						"artifactUpdate": map[string]any{
							"taskId":    "task-rev-struct",
							"contextId": "sess-rev-struct",
							"artifact": map[string]any{
								"artifactId": "art-verdict",
								"name":       "reviewer_verdict",
								"parts": []map[string]any{{
									"data":      verdictData,
									"mediaType": "application/json",
								}},
								"metadata": map[string]any{
									"schema_id": "https://portfolio-copilot/schemas/reviewer-verdict.schema.json",
								},
							},
							"lastChunk": true,
						},
					},
				},
				{
					"jsonrpc": "2.0",
					"id":      "r1",
					"result": map[string]any{
						"statusUpdate": map[string]any{
							"taskId":    "task-rev-struct",
							"contextId": "sess-rev-struct",
							"status": map[string]any{
								"state": "TASK_STATE_COMPLETED",
								"message": map[string]any{
									"parts": []map[string]any{{
										"data":      verdictData,
										"mediaType": "application/json",
									}},
								},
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
		defer reviewerSrv.Close()

		client := &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()}
		ms := newMockStore()
		seedComplianceStore(ms)
		verdict, taskID, err := client.invokeReviewer(t.Context(), "demo_user", ms.proposedActions["act_1"], "")
		if err != nil {
			t.Fatalf("invokeReviewer returned error: %v", err)
		}
		if taskID != "task-rev-struct" || verdict == nil || verdict.VerdictID != "v-struct-1" || !verdict.OverallPass {
			t.Fatalf("unexpected structured verdict: taskID=%q verdict=%+v", taskID, verdict)
		}
		if len(verdict.RuleResults) != 1 || verdict.RuleResults[0].RuleID != "qualitative_rationale_check" {
			t.Fatalf("unexpected rule_results: %+v", verdict.RuleResults)
		}
	})

	t.Run("fails closed when reviewer ends with output_schema_violation", func(t *testing.T) {
		reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			payload, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      "r-fail",
				"result": map[string]any{
					"statusUpdate": map[string]any{
						"taskId":    "task-rev-violation",
						"contextId": "sess-rev-violation",
						"status": map[string]any{
							"state":   "TASK_STATE_FAILED",
							"message": map[string]any{"parts": []map[string]any{{"text": "required structured output missing after retries"}}},
						},
						"metadata": map[string]any{
							"error_code": "output_schema_violation",
						},
					},
				},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
		}))
		defer reviewerSrv.Close()

		ms := newMockStore()
		seedComplianceStore(ms)
		srv := &Server{
			Store:    ms,
			Quotes:   defaultTestQuotes(),
			Reviewer: &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()},
		}
		merged := srv.reviewProposedAction(t.Context(), nil, "demo_user", ms.proposedActions["act_1"])
		if merged == nil || merged.OverallPass {
			t.Fatalf("expected fail-closed verdict on output_schema_violation, got %+v", merged)
		}
		var sawViolationDetail bool
		for _, rr := range merged.RuleResults {
			if rr.RuleID == "reviewer_service_availability" && !rr.Passed && rr.Detail != nil && strings.Contains(*rr.Detail, "output_schema_violation") {
				sawViolationDetail = true
			}
		}
		if !sawViolationDetail {
			t.Fatalf("expected reviewer_service_availability detail mentioning output_schema_violation, got %+v", merged.RuleResults)
		}
	})
}

func TestReviewerVerdict_ValidationAndLastFence(t *testing.T) {
	t.Run("extractReviewerVerdict picks last fence and rejects invalid verdict", func(t *testing.T) {
		text := "Echoed early block:\n```reviewer_verdict\n" +
			`{"verdict_id":"v-echo","action_id":"act-1","overall_pass":true,"rule_results":[{"rule_id":"r1","passed":true}]}` +
			"\n```\nFinal verdict:\n```reviewer_verdict\n" +
			`{"verdict_id":"v-final","action_id":"act-1","overall_pass":false,"rule_results":[{"rule_id":"r1","passed":false}]}` +
			"\n```"
		got, ok := extractReviewerVerdict(text)
		if !ok || got.VerdictID != "v-final" || got.OverallPass {
			t.Fatalf("expected last verdict v-final (pass=false), got ok=%v verdict=%+v", ok, got)
		}

		// Missing verdict_id rejected.
		if _, ok := extractReviewerVerdict("```reviewer_verdict\n{\"verdict_id\":\" \",\"overall_pass\":true,\"rule_results\":[{\"rule_id\":\"r1\",\"passed\":true}]}\n```"); ok {
			t.Fatal("expected blank verdict_id to be rejected")
		}
		// Empty rule_results rejected.
		if _, ok := extractReviewerVerdict("```reviewer_verdict\n{\"verdict_id\":\"v-empty\",\"overall_pass\":true,\"rule_results\":[]}\n```"); ok {
			t.Fatal("expected empty rule_results to be rejected")
		}
		// Invalid last fence fails closed even if earlier fence was valid.
		badTail := text + "\n```reviewer_verdict\n{not-json}\n```"
		if _, ok := extractReviewerVerdict(badTail); ok {
			t.Fatal("expected invalid final fence to fail closed")
		}
	})

	t.Run("decodeReviewerVerdictPart rejects missing verdict_id and empty rule_results", func(t *testing.T) {
		if _, ok := decodeReviewerVerdictPart(a2aWirePart{Data: json.RawMessage(`{"verdict_id":"","rule_results":[{"rule_id":"r1","passed":true}]}`)}); ok {
			t.Fatal("expected empty verdict_id to be rejected")
		}
		if _, ok := decodeReviewerVerdictPart(a2aWirePart{Data: json.RawMessage(`{"verdict_id":"v1","rule_results":[]}`)}); ok {
			t.Fatal("expected empty rule_results to be rejected")
		}
	})

	t.Run("mergeReviewerVerdicts fails closed on action_id mismatch", func(t *testing.T) {
		action := &contracts.ProposedAction{ActionID: "act-expected"}
		det := &contracts.ReviewerVerdict{
			VerdictID:   "det-1",
			ActionID:    "act-expected",
			OverallPass: true,
			RuleResults: []contracts.RuleResult{{RuleID: "r1", Passed: true}},
		}
		remote := &contracts.ReviewerVerdict{
			VerdictID:   "rem-1",
			ActionID:    "act-different",
			OverallPass: true,
			RuleResults: []contracts.RuleResult{{RuleID: "q1", Passed: true}},
		}
		merged := mergeReviewerVerdicts(action, det, remote, nil)
		if merged.OverallPass {
			t.Fatalf("expected action_id mismatch to fail closed, got %+v", merged)
		}
	})
}

func TestInvokeReviewer_DoesNotForwardUserAssertion(t *testing.T) {
	var gotHeader string
	reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-User-Assertion")
		w.Header().Set("Content-Type", "text/event-stream")
		verdictText := "```reviewer_verdict\n" +
			`{"verdict_id":"v1","action_id":"act_1","overall_pass":true,"rule_results":[{"rule_id":"r1","passed":true}]}` +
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

	client := &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()}
	ms := newMockStore()
	seedComplianceStore(ms)
	ctx := WithUserAssertion(t.Context(), "secret-end-user-jwt")
	if _, _, err := client.invokeReviewer(ctx, "demo_user", ms.proposedActions["act_1"], ""); err != nil {
		t.Fatalf("invokeReviewer: %v", err)
	}
	if gotHeader != "" {
		t.Fatalf("Reviewer received X-User-Assertion = %q, want empty", gotHeader)
	}
}

func TestReviewProposedAction_NilReviewerFailsClosedInIAPMode(t *testing.T) {
	ms := newMockStore()
	seedComplianceStore(ms)
	srv := &Server{
		Store:      ms,
		RequireIAP: true,
		Reviewer:   nil,
	}
	verdict := srv.reviewProposedAction(t.Context(), nil, "demo_user", ms.proposedActions["act_1"])
	if verdict == nil || verdict.OverallPass || !verdict.RequiresHumanApproval {
		t.Fatalf("expected fail-closed verdict when RequireIAP && Reviewer==nil, got %+v", verdict)
	}
	var sawAvail bool
	for _, rr := range verdict.RuleResults {
		if rr.RuleID == "reviewer_service_availability" && !rr.Passed {
			sawAvail = true
		}
	}
	if !sawAvail {
		t.Fatalf("expected failed reviewer_service_availability rule, got %+v", verdict.RuleResults)
	}
}
