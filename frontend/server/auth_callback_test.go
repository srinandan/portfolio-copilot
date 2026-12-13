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
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func newTestAuthCallbackRouter(srv *Server) *gin.Engine {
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
	r.GET("/auth/callback", srv.HandleAuthCallbackGet)
	r.POST("/auth/callback", srv.HandleAuthCallbackPost)
	r.GET("/api/auth/resume", srv.HandleAuthResume)
	return r
}

var csrfHiddenInputRe = regexp.MustCompile(`name="csrf_token"\s+value="([^"]+)"`)

func TestAuthCallback_EndToEndFromA2AAuthRequired(t *testing.T) {
	var (
		gotFinalizeAuthHeader string
		gotFinalizeReq        authFinalizeRequest
		finalizeCalled        bool
	)

	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a2a":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			frames := []string{
				`{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"task-auth-1","contextId":"sess-auth-1","status":{"state":"TASK_STATE_WORKING"}}}}`,
				`{"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"task-auth-1","contextId":"sess-auth-1","status":{"state":"TASK_STATE_AUTH_REQUIRED"},"metadata":{"auth_required":{"server_name":"portfolio-copilot-mcp","consent_url":"https://accounts.google.com/o/oauth2/v2/auth?state=abc","auth_provider_id":"projects/demo/locations/us-central1/authProviders/portfolio-copilot-google-3lo","consent_nonce":"nonce-secret-123","uid":"uid-999"}}}}}`,
			}
			for _, f := range frames {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", f)
				flusher.Flush()
			}
		case "/v1/auth/finalize":
			finalizeCalled = true
			gotFinalizeAuthHeader = r.Header.Get("Authorization")
			if err := json.NewDecoder(r.Body).Decode(&gotFinalizeReq); err != nil {
				t.Errorf("decode finalize body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"finalized"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockAgent.Close()

	agentClient := &A2AClient{
		baseURL:     mockAgent.URL,
		iapAudience: "aud-frontend-sa",
		authMode:    "iap",
		httpClient:  mockAgent.Client(),
		tokenFn: func(_ context.Context, audience string) (string, error) {
			if audience != "aud-frontend-sa" {
				return "", fmt.Errorf("unexpected audience %q", audience)
			}
			return "fake-iap-oidc-token", nil
		},
	}
	srv := &Server{Store: newMockStore(), Agent: agentClient}
	r := newTestAuthCallbackRouter(srv)

	// Step 1: A2A turn emits TASK_STATE_AUTH_REQUIRED and BFF records pending consent.
	planW := httptest.NewRecorder()
	planReq := httptest.NewRequest(http.MethodPost, "/api/plan", strings.NewReader(`{"user_id":"demo_user","message":"Analyze my portfolio"}`))
	planReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(planW, planReq)
	if planW.Code != http.StatusOK {
		t.Fatalf("/api/plan status = %d, want 200", planW.Code)
	}
	if !strings.Contains(planW.Body.String(), `"kind":"auth_required"`) {
		t.Fatalf("expected structured auth_required SSE event, got: %s", planW.Body.String())
	}
	if !strings.Contains(planW.Body.String(), "https://accounts.google.com/o/oauth2/v2/auth?state=abc") {
		t.Fatalf("expected consent_url in SSE output, got: %s", planW.Body.String())
	}

	// Step 2: Auth Manager redirects browser to GET /auth/callback.
	getW := httptest.NewRecorder()
	getReq := httptest.NewRequest(
		http.MethodGet,
		"/auth/callback?user_id_validation_state=state-xyz&auth_provider_name=portfolio-copilot-google-3lo&uuid=uid-999",
		nil,
	)
	r.ServeHTTP(getW, getReq)
	if getW.Code != http.StatusOK {
		t.Fatalf("GET /auth/callback status = %d, want 200; body=%s", getW.Code, getW.Body.String())
	}
	if finalizeCalled {
		t.Fatal("GET /auth/callback must not mutate state or call /v1/auth/finalize")
	}
	if strings.Contains(getW.Body.String(), "nonce-secret-123") {
		t.Fatal("GET /auth/callback HTML must never leak consent_nonce to the browser")
	}
	if !strings.Contains(getW.Body.String(), "portfolio-copilot-mcp") {
		t.Fatalf("expected target server name in confirmation HTML, got: %s", getW.Body.String())
	}

	m := csrfHiddenInputRe.FindStringSubmatch(getW.Body.String())
	if len(m) != 2 || m[1] == "" {
		t.Fatalf("missing csrf_token hidden input in confirmation HTML")
	}
	csrfToken := m[1]
	cookies := getW.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected CSRF cookie on GET /auth/callback")
	}

	// Step 3: User clicks "Complete Authorization" -> POST /auth/callback -> POST /v1/auth/finalize.
	form := url.Values{
		"csrf_token":               {csrfToken},
		"uuid":                     {"uid-999"},
		"auth_provider_name":       {"portfolio-copilot-google-3lo"},
		"user_id_validation_state": {"state-xyz"},
	}
	postW := httptest.NewRecorder()
	postReq := httptest.NewRequest(http.MethodPost, "/auth/callback", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		postReq.AddCookie(c)
	}
	r.ServeHTTP(postW, postReq)
	if postW.Code != http.StatusSeeOther {
		t.Fatalf("POST /auth/callback status = %d, want 303; body=%s", postW.Code, postW.Body.String())
	}
	if !finalizeCalled {
		t.Fatal("expected /v1/auth/finalize to be called on POST /auth/callback")
	}
	if gotFinalizeAuthHeader != "Bearer fake-iap-oidc-token" {
		t.Errorf("Authorization = %q, want Bearer fake-iap-oidc-token", gotFinalizeAuthHeader)
	}
	if gotFinalizeReq.SessionID != "sess-auth-1" {
		t.Errorf("SessionID = %q, want sess-auth-1", gotFinalizeReq.SessionID)
	}
	if gotFinalizeReq.ConsentNonce != "nonce-secret-123" {
		t.Errorf("ConsentNonce = %q, want nonce-secret-123", gotFinalizeReq.ConsentNonce)
	}
	if gotFinalizeReq.UserIDValidationState != "state-xyz" {
		t.Errorf("UserIDValidationState = %q, want state-xyz", gotFinalizeReq.UserIDValidationState)
	}
	if gotFinalizeReq.UUID != "uid-999" || gotFinalizeReq.UID != "uid-999" {
		t.Errorf("UUID/UID = %q/%q, want uid-999", gotFinalizeReq.UUID, gotFinalizeReq.UID)
	}
	if loc := postW.Header().Get("Location"); loc != "/?auth_finalized=1&server=portfolio-copilot-mcp" {
		t.Fatalf("Location = %q, want /?auth_finalized=1&server=portfolio-copilot-mcp", loc)
	}

	// Step 3b: Browser fetches GET /api/auth/resume with the short-lived HttpOnly cookie
	// (works even when OAuth callback landed on a different Cloud Run URL alias).
	var resumeCookie *http.Cookie
	for _, c := range postW.Result().Cookies() {
		if c.Name == authResumeCookie && c.MaxAge > 0 {
			resumeCookie = c
			break
		}
	}
	if resumeCookie == nil {
		t.Fatal("expected pc_auth_resume HttpOnly cookie on POST /auth/callback")
	}
	if !resumeCookie.HttpOnly || resumeCookie.Path != "/api/auth/resume" {
		t.Errorf("resume cookie attributes = HttpOnly:%v Path:%q, want HttpOnly:true Path:/api/auth/resume",
			resumeCookie.HttpOnly, resumeCookie.Path)
	}

	resumeW := httptest.NewRecorder()
	resumeReq := httptest.NewRequest(http.MethodGet, "/api/auth/resume", nil)
	resumeReq.AddCookie(resumeCookie)
	r.ServeHTTP(resumeW, resumeReq)
	if resumeW.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/resume status = %d, want 200; body=%s", resumeW.Code, resumeW.Body.String())
	}
	var gotResume authResumePayload
	if err := json.Unmarshal(resumeW.Body.Bytes(), &gotResume); err != nil {
		t.Fatalf("decode /api/auth/resume response: %v", err)
	}
	if gotResume.Prompt != "Analyze my portfolio" || gotResume.SessionID != "sess-auth-1" || gotResume.ServerName != "portfolio-copilot-mcp" {
		t.Fatalf("unexpected resume payload: %+v", gotResume)
	}
	var clearedResume bool
	for _, c := range resumeW.Result().Cookies() {
		if c.Name == authResumeCookie && c.MaxAge < 0 {
			clearedResume = true
		}
	}
	if !clearedResume {
		t.Error("expected GET /api/auth/resume to clear pc_auth_resume cookie")
	}

	emptyResumeW := httptest.NewRecorder()
	r.ServeHTTP(emptyResumeW, httptest.NewRequest(http.MethodGet, "/api/auth/resume", nil))
	if emptyResumeW.Code != http.StatusNoContent {
		t.Fatalf("GET /api/auth/resume without cookie status = %d, want 204", emptyResumeW.Code)
	}

	// Step 4: Pending consent was consumed; replaying GET returns 400.
	replayW := httptest.NewRecorder()
	replayReq := httptest.NewRequest(
		http.MethodGet,
		"/auth/callback?user_id_validation_state=state-xyz&auth_provider_name=portfolio-copilot-google-3lo&uuid=uid-999",
		nil,
	)
	r.ServeHTTP(replayW, replayReq)
	if replayW.Code != http.StatusBadRequest {
		t.Fatalf("replayed GET /auth/callback status = %d, want 400", replayW.Code)
	}
}

func TestAuthCallback_ErrorCases(t *testing.T) {
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"upstream_failure"}`))
	}))
	defer mockAgent.Close()

	agentClient := &A2AClient{
		baseURL:    mockAgent.URL,
		authMode:   "none",
		httpClient: mockAgent.Client(),
	}
	agentClient.recordPendingConsent(pendingConsent{
		InitiatorUserID: "demo_user",
		SessionID:       "sess-1",
		UID:             "uid-active",
		AuthProviderID:  "projects/p/locations/us-central1/authProviders/prov-1",
		ConsentNonce:    "nonce-1",
		ServerName:      "bigquery",
	})
	agentClient.recordPendingConsent(pendingConsent{
		InitiatorUserID: "demo_user",
		SessionID:       "sess-expired",
		UID:             "uid-expired",
		AuthProviderID:  "projects/p/locations/us-central1/authProviders/prov-expired",
		ConsentNonce:    "nonce-exp",
		ExpiresAt:       time.Now().UTC().Add(-1 * time.Minute),
	})

	srv := &Server{Store: newMockStore(), Agent: agentClient}
	r := newTestAuthCallbackRouter(srv)

	tests := []struct {
		name       string
		method     string
		url        string
		form       url.Values
		csrfCookie string
		wantStatus int
	}{
		{
			name:       "GET missing validation state",
			method:     http.MethodGet,
			url:        "/auth/callback?uuid=uid-active",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "GET unknown uuid",
			method:     http.MethodGet,
			url:        "/auth/callback?user_id_validation_state=s&uuid=does-not-exist",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "GET expired consent",
			method:     http.MethodGet,
			url:        "/auth/callback?user_id_validation_state=s&uuid=uid-expired",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "POST missing CSRF cookie",
			method:     http.MethodPost,
			url:        "/auth/callback",
			form:       url.Values{"csrf_token": {"abc"}, "uuid": {"uid-active"}, "user_id_validation_state": {"s"}},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "POST mismatched CSRF token",
			method:     http.MethodPost,
			url:        "/auth/callback",
			form:       url.Values{"csrf_token": {"wrong"}, "uuid": {"uid-active"}, "user_id_validation_state": {"s"}},
			csrfCookie: "expected",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "POST upstream agent finalize error",
			method:     http.MethodPost,
			url:        "/auth/callback",
			form:       url.Values{"csrf_token": {"tok"}, "uuid": {"uid-active"}, "user_id_validation_state": {"s"}},
			csrfCookie: "tok",
			wantStatus: http.StatusBadGateway,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			var req *http.Request
			if tc.method == http.MethodPost {
				req = httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.form.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				if tc.csrfCookie != "" {
					req.AddCookie(&http.Cookie{Name: authCallbackCSRFCookie, Value: tc.csrfCookie})
				}
			} else {
				req = httptest.NewRequest(tc.method, tc.url, nil)
			}
			r.ServeHTTP(w, req)
			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, tc.wantStatus, w.Body.String())
			}
		})
	}

	t.Run("nil agent returns 503", func(t *testing.T) {
		noAgentRouter := newTestAuthCallbackRouter(&Server{Store: newMockStore()})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/auth/callback?user_id_validation_state=s&uuid=u", nil)
		noAgentRouter.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", w.Code)
		}
	})
}

func TestAuthCallback_CrossTenantIsolation(t *testing.T) {
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"finalized"}`))
	}))
	defer mockAgent.Close()

	agentClient := &A2AClient{
		baseURL:    mockAgent.URL,
		authMode:   "none",
		httpClient: mockAgent.Client(),
	}
	agentClient.recordPendingConsent(pendingConsent{
		InitiatorUserID: "111111111111111111111",
		SessionID:       "sess-user-a",
		UID:             "uid-user-a",
		AuthProviderID:  "projects/p/locations/us-central1/authProviders/portfolio-copilot-google-3lo",
		ConsentNonce:    "nonce-user-a",
		ServerName:      "portfolio-copilot-mcp",
		Prompt:          "Secret prompt belonging to User A",
	})

	srv := &Server{Store: newMockStore(), Agent: agentClient, RequireIAP: true}
	r := newTestAuthCallbackRouter(srv)

	// User B cannot access User A's pending consent via auth_provider_name fallback or uuid.
	wB := httptest.NewRecorder()
	reqB := httptest.NewRequest(http.MethodGet, "/auth/callback?user_id_validation_state=s&auth_provider_name=portfolio-copilot-google-3lo&uuid=uid-user-a", nil)
	reqB.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:222222222222222222222")
	reqB.Header.Set("X-Goog-Authenticated-User-Email", "accounts.google.com:userb@example.com")
	r.ServeHTTP(wB, reqB)
	if wB.Code != http.StatusBadRequest {
		t.Fatalf("User B GET /auth/callback status = %d, want 400; body=%s", wB.Code, wB.Body.String())
	}

	// Unauthenticated caller fails closed when RequireIAP=true.
	wAnon := httptest.NewRecorder()
	reqAnon := httptest.NewRequest(http.MethodGet, "/auth/callback?user_id_validation_state=s&uuid=uid-user-a", nil)
	r.ServeHTTP(wAnon, reqAnon)
	if wAnon.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /auth/callback status = %d, want 401", wAnon.Code)
	}

	// User A completes callback cleanly, receives pc_auth_resume cookie bound to User A.
	wA := httptest.NewRecorder()
	reqA := httptest.NewRequest(http.MethodGet, "/auth/callback?user_id_validation_state=s&auth_provider_name=portfolio-copilot-google-3lo", nil)
	reqA.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:111111111111111111111")
	reqA.Header.Set("X-Goog-Authenticated-User-Email", "accounts.google.com:usera@example.com")
	r.ServeHTTP(wA, reqA)
	if wA.Code != http.StatusOK {
		t.Fatalf("User A GET /auth/callback status = %d, want 200; body=%s", wA.Code, wA.Body.String())
	}
	csrf := csrfHiddenInputRe.FindStringSubmatch(wA.Body.String())[1]

	form := url.Values{
		"csrf_token":               {csrf},
		"uuid":                     {"uid-user-a"},
		"auth_provider_name":       {"portfolio-copilot-google-3lo"},
		"user_id_validation_state": {"s"},
	}
	postA := httptest.NewRecorder()
	postReqA := httptest.NewRequest(http.MethodPost, "/auth/callback", strings.NewReader(form.Encode()))
	postReqA.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReqA.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:111111111111111111111")
	postReqA.Header.Set("X-Goog-Authenticated-User-Email", "accounts.google.com:usera@example.com")
	for _, c := range wA.Result().Cookies() {
		postReqA.AddCookie(c)
	}
	r.ServeHTTP(postA, postReqA)
	if postA.Code != http.StatusSeeOther {
		t.Fatalf("User A POST /auth/callback status = %d, want 303", postA.Code)
	}

	var resumeCookie *http.Cookie
	for _, c := range postA.Result().Cookies() {
		if c.Name == authResumeCookie && c.MaxAge > 0 {
			resumeCookie = c
			break
		}
	}
	if resumeCookie == nil {
		t.Fatal("expected pc_auth_resume cookie")
	}

	// User B presenting User A's resume cookie gets 204 (never receives User A's prompt).
	resB := httptest.NewRecorder()
	resReqB := httptest.NewRequest(http.MethodGet, "/api/auth/resume", nil)
	resReqB.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:222222222222222222222")
	resReqB.AddCookie(resumeCookie)
	r.ServeHTTP(resB, resReqB)
	if resB.Code != http.StatusNoContent {
		t.Fatalf("User B /api/auth/resume status = %d, want 204; body=%s", resB.Code, resB.Body.String())
	}
}

func TestHandleAuthResume_CookieSignatureAndOwnerValidation(t *testing.T) {
	mustMarshal := func(p authResumePayload) []byte {
		t.Helper()
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		return b
	}

	srvWithKey := &Server{
		Store:            newMockStore(),
		ReviewerScopeKey: []byte("test-reviewer-scope-secret-key-32b"),
		RequireIAP:       true,
	}
	srvFallback := &Server{
		Store:      newMockStore(),
		RequireIAP: true,
	}

	validPayload := mustMarshal(authResumePayload{
		OwnerUserID: "111111111111111111111",
		Prompt:      "Analyze my portfolio drift",
		SessionID:   "sess-signed-1",
		ServerName:  "portfolio-copilot-mcp",
	})
	emptyOwnerPayload := mustMarshal(authResumePayload{
		OwnerUserID: "",
		Prompt:      "Forged empty owner prompt",
		SessionID:   "sess-empty-owner",
	})
	otherOwnerPayload := mustMarshal(authResumePayload{
		OwnerUserID: "222222222222222222222",
		Prompt:      "Other user prompt",
		SessionID:   "sess-other",
	})

	signedWithKey := signAuthResumeValue(srvWithKey.authResumeSigningKey(), validPayload)
	signedPayloadPart, signedMACPart, _ := strings.Cut(signedWithKey, ".")
	tamperedPayload := base64.RawURLEncoding.EncodeToString(otherOwnerPayload) + "." + signedMACPart
	tamperedMAC := signedPayloadPart + "." + base64.RawURLEncoding.EncodeToString([]byte("bad-mac-bytes-0123456789abcdef01"))
	extraSegment := signedWithKey + ".extra"

	tests := []struct {
		name       string
		srv        *Server
		cookieVal  string
		wantStatus int
		wantPrompt string
	}{
		{
			name:       "valid signed cookie with ReviewerScopeKey succeeds",
			srv:        srvWithKey,
			cookieVal:  signedWithKey,
			wantStatus: http.StatusOK,
			wantPrompt: "Analyze my portfolio drift",
		},
		{
			name:       "valid signed cookie with fallback random key succeeds",
			srv:        srvFallback,
			cookieVal:  signAuthResumeValue(srvFallback.authResumeSigningKey(), validPayload),
			wantStatus: http.StatusOK,
			wantPrompt: "Analyze my portfolio drift",
		},
		{
			name:       "unsigned raw base64url JSON cookie rejected",
			srv:        srvWithKey,
			cookieVal:  base64.RawURLEncoding.EncodeToString(validPayload),
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "unsigned cookie rejected even without ReviewerScopeKey",
			srv:        srvFallback,
			cookieVal:  base64.RawURLEncoding.EncodeToString(validPayload),
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "tampered payload rejected",
			srv:        srvWithKey,
			cookieVal:  tamperedPayload,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "tampered HMAC rejected",
			srv:        srvWithKey,
			cookieVal:  tamperedMAC,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "extra dot segment rejected",
			srv:        srvWithKey,
			cookieVal:  extraSegment,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "cookie signed with different key rejected",
			srv:        srvWithKey,
			cookieVal:  signAuthResumeValue([]byte("wrong-signing-key"), validPayload),
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "validly signed cookie with empty OwnerUserID fails closed",
			srv:        srvWithKey,
			cookieVal:  signAuthResumeValue(srvWithKey.authResumeSigningKey(), emptyOwnerPayload),
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "validly signed cookie with mismatched OwnerUserID fails closed",
			srv:        srvWithKey,
			cookieVal:  signAuthResumeValue(srvWithKey.authResumeSigningKey(), otherOwnerPayload),
			wantStatus: http.StatusNoContent,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestAuthCallbackRouter(tc.srv)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/auth/resume", nil)
			req.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:111111111111111111111")
			req.AddCookie(&http.Cookie{Name: authResumeCookie, Value: tc.cookieVal})
			r.ServeHTTP(w, req)

			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantStatus == http.StatusOK {
				var got authResumePayload
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
					t.Fatalf("unmarshal response: %v", err)
				}
				if got.Prompt != tc.wantPrompt {
					t.Errorf("Prompt = %q, want %q", got.Prompt, tc.wantPrompt)
				}
				if got.OwnerUserID != "" {
					t.Errorf("OwnerUserID leaked in JSON response: %q", got.OwnerUserID)
				}
			}
		})
	}
}
