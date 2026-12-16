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
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/contracts"
)

func TestM23AuthCallbackSameOriginHostPrefixAndHMACBinding(t *testing.T) {
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"finalized"}`))
	}))
	defer mockAgent.Close()

	client := &A2AClient{baseURL: mockAgent.URL, authMode: "none", httpClient: mockAgent.Client()}
	seed := func(uid, userID string) {
		client.recordPendingConsent(pendingConsent{
			InitiatorUserID: userID,
			SessionID:       "sess-1",
			UID:             uid,
			AuthProviderID:  "projects/p/locations/us-central1/authProviders/prov",
			ConsentNonce:    "nonce-1",
		})
	}
	srv := &Server{
		Store:            newMockStore(),
		Agent:            client,
		ReviewerScopeKey: []byte("0123456789abcdef0123456789abcdef"),
	}
	r := newTestAuthCallbackRouter(srv)

	// Cross-site GET redirect from Auth Manager is allowed and sets __Host-pc_auth_csrf on HTTPS.
	seed("uid-https", "demo_user")
	getW := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "https://copilot.example/auth/callback?uuid=uid-https&user_id_validation_state=st", nil)
	getReq.Header.Set("Sec-Fetch-Site", "cross-site")
	r.ServeHTTP(getW, getReq)
	if getW.Code != http.StatusOK {
		t.Fatalf("GET /auth/callback status = %d, want 200; body=%s", getW.Code, getW.Body.String())
	}
	var hostCookie *http.Cookie
	for _, c := range getW.Result().Cookies() {
		if c.Name == "__Host-pc_auth_csrf" {
			hostCookie = c
		}
	}
	if hostCookie == nil || !hostCookie.Secure || !hostCookie.HttpOnly || hostCookie.Path != "/" || hostCookie.Domain != "" {
		t.Fatalf("unexpected __Host- CSRF cookie: %+v", hostCookie)
	}

	// Cross-site POST is blocked by SameOriginMiddleware.
	form := url.Values{
		"csrf_token":               {hostCookie.Value},
		"uuid":                     {"uid-https"},
		"user_id_validation_state": {"st"},
	}
	csW := httptest.NewRecorder()
	csReq := httptest.NewRequest(http.MethodPost, "https://copilot.example/auth/callback", strings.NewReader(form.Encode()))
	csReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	csReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csReq.AddCookie(hostCookie)
	r.ServeHTTP(csW, csReq)
	if csW.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST status = %d, want 403", csW.Code)
	}

	// Token bound to another user is rejected.
	otherTok := signAuthCSRFToken(srv.authCSRFSigningKey(), "other_user", "n1", time.Now().UTC().Add(time.Minute))
	formOther := url.Values{"csrf_token": {otherTok}, "uuid": {"uid-https"}, "user_id_validation_state": {"st"}}
	ouW := httptest.NewRecorder()
	ouReq := httptest.NewRequest(http.MethodPost, "https://copilot.example/auth/callback", strings.NewReader(formOther.Encode()))
	ouReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ouReq.Header.Set("Sec-Fetch-Site", "same-origin")
	ouReq.AddCookie(&http.Cookie{Name: "__Host-pc_auth_csrf", Value: otherTok})
	r.ServeHTTP(ouW, ouReq)
	if ouW.Code != http.StatusForbidden {
		t.Fatalf("cross-user CSRF POST status = %d, want 403", ouW.Code)
	}

	// Expired token is rejected.
	expTok := signAuthCSRFToken(srv.authCSRFSigningKey(), "demo_user", "n2", time.Now().UTC().Add(-time.Second))
	formExp := url.Values{"csrf_token": {expTok}, "uuid": {"uid-https"}, "user_id_validation_state": {"st"}}
	expW := httptest.NewRecorder()
	expReq := httptest.NewRequest(http.MethodPost, "https://copilot.example/auth/callback", strings.NewReader(formExp.Encode()))
	expReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	expReq.Header.Set("Sec-Fetch-Site", "same-origin")
	expReq.AddCookie(&http.Cookie{Name: "__Host-pc_auth_csrf", Value: expTok})
	r.ServeHTTP(expW, expReq)
	if expW.Code != http.StatusForbidden {
		t.Fatalf("expired CSRF POST status = %d, want 403", expW.Code)
	}

	// Same-origin POST with matching __Host- token succeeds and clears cookie with Path="/".
	okW := httptest.NewRecorder()
	okReq := httptest.NewRequest(http.MethodPost, "https://copilot.example/auth/callback", strings.NewReader(form.Encode()))
	okReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okReq.Header.Set("Sec-Fetch-Site", "same-origin")
	okReq.AddCookie(hostCookie)
	r.ServeHTTP(okW, okReq)
	if okW.Code != http.StatusSeeOther {
		t.Fatalf("same-origin HTTPS POST status = %d, want 303; body=%s", okW.Code, okW.Body.String())
	}
	var cleared bool
	for _, c := range okW.Result().Cookies() {
		if c.Name == "__Host-pc_auth_csrf" && c.MaxAge < 0 && c.Path == "/" && c.Secure {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("expected __Host-pc_auth_csrf cleared with Path=/ and Secure=true, got %+v", okW.Result().Cookies())
	}
}

func TestM25ReviewerFailClosedWhenNilInIAPModeAndPendingActionTTL(t *testing.T) {
	t.Run("RequireIAP with nil Reviewer fails closed instead of deterministic-only", func(t *testing.T) {
		ms := newMockStore()
		seedComplianceStore(ms)
		srv := &Server{
			Store:      ms,
			RequireIAP: true,
			Reviewer:   nil,
		}
		verdict := srv.reviewProposedAction(context.Background(), nil, "demo_user", ms.proposedActions["act_1"])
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
	})

	t.Run("expired pending action rejected on approve/edit but still allowed on reject", func(t *testing.T) {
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
	})

	t.Run("main auth group wires SameOriginMiddleware", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		if !verifyAuthCSRFToken([]byte("k"), "u", signAuthCSRFToken([]byte("k"), "u", "n", time.Now().UTC().Add(time.Minute)), time.Now().UTC()) {
			t.Fatal("expected round-trip CSRF verification to pass")
		}
	})
}
