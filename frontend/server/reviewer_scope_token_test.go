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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/mcpserver"
)

func writeMockReviewerVerdictSSE(w http.ResponseWriter, actionID string) {
	w.Header().Set("Content-Type", "text/event-stream")
	verdictText := fmt.Sprintf(
		"```reviewer_verdict\n"+
			`{"verdict_id":"v-%s","action_id":%q,"overall_pass":true,"requires_human_approval":true,"rule_results":[{"rule_id":"qualitative_rationale_check","description":"ok","passed":true}]}`+
			"\n```",
		actionID, actionID,
	)
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "r-scope",
		"result": map[string]any{
			"statusUpdate": map[string]any{
				"taskId": "task-rev-" + actionID,
				"status": map[string]any{
					"state":   "TASK_STATE_COMPLETED",
					"message": map[string]any{"parts": []map[string]any{{"text": verdictText}}},
				},
			},
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
}

func TestReviewProposedAction_SendsScopedTokenInHeaderOnly(t *testing.T) {
	scopeKey := bytes.Repeat([]byte("h"), mcpserver.MinScopeTokenSecretLen)

	var (
		mu             sync.Mutex
		gotHeaders     []string
		gotBodies      []string
		gotAuthHeaders []string
	)
	reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotHeaders = append(gotHeaders, r.Header.Get(mcpserver.ReviewerScopeTokenHeader))
		gotAuthHeaders = append(gotAuthHeaders, r.Header.Get("Authorization"))
		gotBodies = append(gotBodies, string(rawBody))
		mu.Unlock()
		writeMockReviewerVerdictSSE(w, "act_1")
	}))
	defer reviewerSrv.Close()

	baseHTTPClient := reviewerSrv.Client()
	origTransport := baseHTTPClient.Transport
	reviewerClient := &A2AClient{
		baseURL:    reviewerSrv.URL,
		authMode:   "iam",
		httpClient: baseHTTPClient,
		tokenFn: func(_ context.Context, _ string) (string, error) {
			return "caller-id-token", nil
		},
	}

	ms := newMockStore()
	seedComplianceStore(ms)
	srv := &Server{
		Store:            ms,
		Quotes:           defaultTestQuotes(),
		ReviewerScopeKey: scopeKey,
		Reviewer:         reviewerClient,
	}

	before := time.Now().UTC()
	verdict := srv.reviewProposedAction(t.Context(), nil, "demo_user", ms.proposedActions["act_1"])
	after := time.Now().UTC()
	if verdict == nil || !verdict.OverallPass {
		t.Fatalf("expected passing merged verdict, got %+v", verdict)
	}

	if reviewerClient.httpClient != baseHTTPClient || reviewerClient.httpClient.Transport != origTransport {
		t.Fatal("invokeReviewer must not mutate shared A2AClient.httpClient or its Transport")
	}

	// A subsequent call with an empty scope token must not inherit the previous header.
	if _, _, err := reviewerClient.invokeReviewer(t.Context(), "demo_user", ms.proposedActions["act_1"], ""); err != nil {
		t.Fatalf("second invokeReviewer failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(gotHeaders) != 2 {
		t.Fatalf("expected 2 reviewer calls, got %d", len(gotHeaders))
	}
	tok := gotHeaders[0]
	if tok == "" {
		t.Fatalf("expected non-empty %s header on first call", mcpserver.ReviewerScopeTokenHeader)
	}
	if gotHeaders[1] != "" {
		t.Fatalf("expected empty %s header on second call, got %q", mcpserver.ReviewerScopeTokenHeader, gotHeaders[1])
	}
	if gotAuthHeaders[0] != "Bearer caller-id-token" {
		t.Fatalf("Authorization header = %q, want Bearer caller-id-token", gotAuthHeaders[0])
	}
	if strings.Contains(gotBodies[0], "scope_token") || strings.Contains(gotBodies[0], tok) {
		t.Fatalf("JSON-RPC body must not contain scope_token or token value: %s", gotBodies[0])
	}

	principal, claims, err := mcpserver.VerifyScopeToken(scopeKey, tok, after)
	if err != nil {
		t.Fatalf("VerifyScopeToken: %v", err)
	}
	if principal.Sub != "demo_user" || claims.ActionID != "act_1" {
		t.Fatalf("unexpected principal/claims: principal=%+v claims=%+v", principal, claims)
	}
	if claims.Aud != mcpserver.ScopeTokenAudience || claims.Typ != mcpserver.ScopeTokenType {
		t.Fatalf("unexpected aud/typ: %+v", claims)
	}
	if !slices.Equal(claims.Tools, mcpserver.ReviewerAllowedTools) {
		t.Fatalf("claims.Tools = %v, want %v", claims.Tools, mcpserver.ReviewerAllowedTools)
	}
	minExp := before.Add(2 * time.Minute).Unix()
	maxExp := after.Add(2 * time.Minute).Unix()
	if claims.Exp < minExp || claims.Exp > maxExp {
		t.Fatalf("claims.Exp = %d, want in [%d, %d] (2m TTL)", claims.Exp, minExp, maxExp)
	}
}

func TestInvokeReviewer_ConcurrentHeaderIsolation(t *testing.T) {
	scopeKey := bytes.Repeat([]byte("c"), mcpserver.MinScopeTokenSecretLen)

	var (
		mu       sync.Mutex
		seenTok  = make(map[string]string)
		bodyLeak bool
	)
	reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		hdr := r.Header.Get(mcpserver.ReviewerScopeTokenHeader)

		var rpc struct {
			Params struct {
				Metadata struct {
					UserID string `json:"user_id"`
				} `json:"metadata"`
			} `json:"params"`
		}
		_ = json.Unmarshal(rawBody, &rpc)
		uid := rpc.Params.Metadata.UserID

		mu.Lock()
		seenTok[uid] = hdr
		if strings.Contains(string(rawBody), "scope_token") || (hdr != "" && strings.Contains(string(rawBody), hdr)) {
			bodyLeak = true
		}
		mu.Unlock()

		writeMockReviewerVerdictSSE(w, "act_"+uid)
	}))
	defer reviewerSrv.Close()

	sharedClient := &A2AClient{
		baseURL:    reviewerSrv.URL,
		authMode:   "none",
		httpClient: reviewerSrv.Client(),
	}

	const workers = 12
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			uid := fmt.Sprintf("user_%d", idx)
			aid := "act_" + uid
			tok, err := mcpserver.MintScopeToken(scopeKey, uid, aid, mcpserver.ReviewerAllowedTools, 0, time.Now().UTC())
			if err != nil {
				errCh <- fmt.Errorf("worker %d mint: %w", idx, err)
				return
			}
			action := &contracts.ProposedAction{
				ActionID: aid,
				UserID:   uid,
				Ticker:   "BND",
				Side:     "buy",
				Quantity: 10,
			}
			if _, _, err := sharedClient.invokeReviewer(t.Context(), uid, action, tok); err != nil {
				errCh <- fmt.Errorf("worker %d invokeReviewer: %w", idx, err)
				return
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	if bodyLeak {
		t.Fatal("detected scope_token leak in JSON-RPC request body during concurrent calls")
	}
	now := time.Now().UTC()
	for i := range workers {
		uid := fmt.Sprintf("user_%d", i)
		tok := seenTok[uid]
		principal, claims, err := mcpserver.VerifyScopeToken(scopeKey, tok, now)
		if err != nil {
			t.Fatalf("worker %d token verify failed: %v", i, err)
		}
		if principal.Sub != uid || claims.ActionID != "act_"+uid {
			t.Fatalf("worker %d header cross-contamination: got sub=%q action_id=%q, want %q / %q",
				i, principal.Sub, claims.ActionID, uid, "act_"+uid)
		}
	}
}

func TestReviewProposedAction_FailsClosedOnShortScopeKey(t *testing.T) {
	called := false
	reviewerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))
	defer reviewerSrv.Close()

	ms := newMockStore()
	seedComplianceStore(ms)
	srv := &Server{
		Store:            ms,
		Quotes:           defaultTestQuotes(),
		ReviewerScopeKey: []byte("too-short-secret"),
		Reviewer:         &A2AClient{baseURL: reviewerSrv.URL, authMode: "none", httpClient: reviewerSrv.Client()},
	}
	verdict := srv.reviewProposedAction(t.Context(), nil, "demo_user", ms.proposedActions["act_1"])
	if verdict == nil || verdict.OverallPass {
		t.Fatalf("expected fail-closed verdict on short ReviewerScopeKey, got %+v", verdict)
	}
	if called {
		t.Fatal("reviewer must not be called when ReviewerScopeKey is below MinScopeTokenSecretLen")
	}
}
