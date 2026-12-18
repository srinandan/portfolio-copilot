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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/api/idtoken"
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
	authGroup := r.Group("/auth", SameOriginMiddleware())
	authGroup.GET("/callback", srv.HandleAuthCallbackGet)
	authGroup.POST("/callback", srv.HandleAuthCallbackPost)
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
				`{"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"task-auth-1","contextId":"sess-auth-1","status":{"state":"TASK_STATE_AUTH_REQUIRED"},"metadata":{"auth_required":{"server_name":"portfolio-copilot-advisory-mcp","consent_url":"https://accounts.google.com/o/oauth2/v2/auth?state=abc","auth_provider_id":"projects/demo/locations/us-central1/authProviders/portfolio-copilot-google-3lo","consent_nonce":"nonce-secret-123","uid":"uid-999"}}}}}`,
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
	if !strings.Contains(getW.Body.String(), "portfolio-copilot-advisory-mcp") {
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
	if loc := postW.Header().Get("Location"); loc != "/?auth_finalized=1&server=portfolio-copilot-advisory-mcp" {
		t.Fatalf("Location = %q, want /?auth_finalized=1&server=portfolio-copilot-advisory-mcp", loc)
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
	if gotResume.Prompt != "Analyze my portfolio" || gotResume.SessionID != "sess-auth-1" || gotResume.ServerName != "portfolio-copilot-advisory-mcp" {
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
	validCSRF := signAuthCSRFToken(srv.authCSRFSigningKey(), "demo_user", "nonce-active", time.Now().UTC().Add(time.Minute))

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
			name:       "POST unsigned double-submit CSRF token rejected",
			method:     http.MethodPost,
			url:        "/auth/callback",
			form:       url.Values{"csrf_token": {"forged"}, "uuid": {"uid-active"}, "user_id_validation_state": {"s"}},
			csrfCookie: "forged",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "POST upstream agent finalize error",
			method:     http.MethodPost,
			url:        "/auth/callback",
			form:       url.Values{"csrf_token": {validCSRF}, "uuid": {"uid-active"}, "user_id_validation_state": {"s"}},
			csrfCookie: validCSRF,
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
		ServerName:      "portfolio-copilot-advisory-mcp",
		Prompt:          "Secret prompt belonging to User A",
	})

	stubTestIAPJWT(t, testIAPAudience, map[string]testIAPUser{
		"jwt-user-a": {sub: "accounts.google.com:111111111111111111111", email: "usera@example.com"},
		"jwt-user-b": {sub: "accounts.google.com:222222222222222222222", email: "userb@example.com"},
	})
	srv := &Server{Store: newMockStore(), Agent: agentClient, RequireIAP: true, IAPJWTAudience: testIAPAudience}
	r := newTestAuthCallbackRouter(srv)

	// User B cannot access User A's pending consent via auth_provider_name fallback or uuid.
	wB := httptest.NewRecorder()
	reqB := httptest.NewRequest(http.MethodGet, "/auth/callback?user_id_validation_state=s&auth_provider_name=portfolio-copilot-google-3lo&uuid=uid-user-a", nil)
	reqB.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-b")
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
	reqA.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-a")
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
	postReqA.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-a")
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
	resReqB.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-b")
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

	stubTestIAPJWT(t, testIAPAudience, map[string]testIAPUser{
		"jwt-user-a": {sub: "accounts.google.com:111111111111111111111"},
	})
	srvWithKey := &Server{
		Store:            newMockStore(),
		ReviewerScopeKey: []byte("test-reviewer-scope-secret-key-32b"),
		RequireIAP:       true,
		IAPJWTAudience:   testIAPAudience,
	}
	srvFallback := &Server{
		Store:          newMockStore(),
		RequireIAP:     true,
		IAPJWTAudience: testIAPAudience,
	}

	futureExp := time.Now().UTC().Add(time.Minute).Unix()
	validPayload := mustMarshal(authResumePayload{
		OwnerUserID: "111111111111111111111",
		Prompt:      "Analyze my portfolio drift",
		SessionID:   "sess-signed-1",
		ServerName:  "portfolio-copilot-advisory-mcp",
		ExpiresAt:   futureExp,
	})
	emptyOwnerPayload := mustMarshal(authResumePayload{
		OwnerUserID: "",
		Prompt:      "Forged empty owner prompt",
		SessionID:   "sess-empty-owner",
		ExpiresAt:   futureExp,
	})
	otherOwnerPayload := mustMarshal(authResumePayload{
		OwnerUserID: "222222222222222222222",
		Prompt:      "Other user prompt",
		SessionID:   "sess-other",
		ExpiresAt:   futureExp,
	})
	expiredPayload := mustMarshal(authResumePayload{
		OwnerUserID: "111111111111111111111",
		Prompt:      "Expired prompt",
		SessionID:   "sess-expired",
		ExpiresAt:   time.Now().UTC().Add(-10 * time.Second).Unix(),
	})
	missingExpPayload := mustMarshal(authResumePayload{
		OwnerUserID: "111111111111111111111",
		Prompt:      "Missing exp prompt",
		SessionID:   "sess-no-exp",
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
		{
			name:       "expired signed cookie rejected",
			srv:        srvWithKey,
			cookieVal:  signAuthResumeValue(srvWithKey.authResumeSigningKey(), expiredPayload),
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "signed cookie missing exp rejected",
			srv:        srvWithKey,
			cookieVal:  signAuthResumeValue(srvWithKey.authResumeSigningKey(), missingExpPayload),
			wantStatus: http.StatusNoContent,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestAuthCallbackRouter(tc.srv)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/auth/resume", nil)
			req.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-user-a")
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

func TestAuthCallback_PendingConsentIsolationAndSingleUse(t *testing.T) {
	t.Run("forwards stored pending UID and AuthProviderID instead of client-supplied form values", func(t *testing.T) {
		var gotReq authFinalizeRequest
		mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&gotReq)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"finalized"}`))
		}))
		defer mockAgent.Close()

		const storedProvider = "projects/p/locations/us-central1/authProviders/prov-real"
		client := &A2AClient{baseURL: mockAgent.URL, authMode: "none", httpClient: mockAgent.Client()}
		client.recordPendingConsent(pendingConsent{
			InitiatorUserID: "demo_user",
			SessionID:       "sess-1",
			UID:             "", // empty UID; matched via authProvider
			AuthProviderID:  storedProvider,
			ConsentNonce:    "nonce-1",
		})

		srv := &Server{Store: newMockStore(), Agent: client}
		r := newTestAuthCallbackRouter(srv)
		csrfTok := signAuthCSRFToken(srv.authCSRFSigningKey(), "demo_user", "nonce-real", time.Now().UTC().Add(time.Minute))

		form := url.Values{
			"csrf_token":               {csrfTok},
			"uuid":                     {"attacker-supplied-uid"},
			"auth_provider_name":       {"prov-real"},
			"user_id_validation_state": {"state-1"},
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/auth/callback", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: authCallbackCSRFCookie, Value: csrfTok})
		r.ServeHTTP(w, req)

		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
		}
		if gotReq.UID != "" || gotReq.UUID != "" {
			t.Errorf("expected empty stored UID/UUID, got %q/%q", gotReq.UID, gotReq.UUID)
		}
		if gotReq.AuthProviderID != storedProvider || gotReq.AuthProviderName != storedProvider {
			t.Errorf("expected stored provider %q, got id=%q name=%q", storedProvider, gotReq.AuthProviderID, gotReq.AuthProviderName)
		}
	})

	t.Run("scoped map keys prevent cross-user overwrite when UID is empty", func(t *testing.T) {
		client := &A2AClient{}
		const provider = "projects/p/locations/us-central1/authProviders/shared-prov"
		client.recordPendingConsent(pendingConsent{
			InitiatorUserID: "user-a",
			AuthProviderID:  provider,
			ConsentNonce:    "nonce-a",
		})
		client.recordPendingConsent(pendingConsent{
			InitiatorUserID: "user-b",
			AuthProviderID:  provider,
			ConsentNonce:    "nonce-b",
		})

		_, pA, okA := client.lookupPendingConsent("user-a", "", provider)
		_, pB, okB := client.lookupPendingConsent("user-b", "", provider)
		if !okA || pA.ConsentNonce != "nonce-a" {
			t.Fatalf("user-a entry lost or overwritten: ok=%v entry=%+v", okA, pA)
		}
		if !okB || pB.ConsentNonce != "nonce-b" {
			t.Fatalf("user-b entry missing: ok=%v entry=%+v", okB, pB)
		}
	})

	t.Run("caps pendingConsents at maxPendingConsents by evicting expired then oldest", func(t *testing.T) {
		client := &A2AClient{}
		base := time.Now().UTC().Add(time.Minute)
		for i := 0; i < maxPendingConsents-1; i++ {
			client.recordPendingConsent(pendingConsent{
				InitiatorUserID: "user-cap",
				UID:             fmt.Sprintf("uid-%04d", i),
				ConsentNonce:    fmt.Sprintf("nonce-%04d", i),
				ExpiresAt:       base.Add(time.Duration(i) * time.Second),
			})
		}
		// Insert an already-expired entry directly so the map sits at capacity with one expired slot.
		client.consentMu.Lock()
		client.pendingConsents[pendingConsentKey("user-cap", "uid-expired")] = pendingConsent{
			InitiatorUserID: "user-cap",
			UID:             "uid-expired",
			ConsentNonce:    "nonce-expired",
			ExpiresAt:       time.Now().UTC().Add(-time.Minute),
		}
		client.consentMu.Unlock()

		client.recordPendingConsent(pendingConsent{
			InitiatorUserID: "user-cap",
			UID:             "uid-newest",
			ConsentNonce:    "nonce-newest",
			ExpiresAt:       base.Add(2 * time.Hour),
		})
		if len(client.pendingConsents) != maxPendingConsents {
			t.Fatalf("len(pendingConsents) = %d, want %d", len(client.pendingConsents), maxPendingConsents)
		}
		if _, _, ok := client.lookupPendingConsent("user-cap", "uid-expired", ""); ok {
			t.Fatal("expected expired entry uid-expired to be pruned")
		}
		if _, _, ok := client.lookupPendingConsent("user-cap", "uid-0000", ""); !ok {
			t.Fatal("expected oldest live entry uid-0000 to remain when expired slot freed space")
		}

		// With no expired entries left, inserting one more evicts the oldest live entry.
		client.recordPendingConsent(pendingConsent{
			InitiatorUserID: "user-cap",
			UID:             "uid-overflow",
			ConsentNonce:    "nonce-overflow",
			ExpiresAt:       base.Add(3 * time.Hour),
		})
		if len(client.pendingConsents) != maxPendingConsents {
			t.Fatalf("len(pendingConsents) = %d, want %d", len(client.pendingConsents), maxPendingConsents)
		}
		if _, _, ok := client.lookupPendingConsent("user-cap", "uid-0000", ""); ok {
			t.Fatal("expected oldest entry uid-0000 to be evicted")
		}
		if _, _, ok := client.lookupPendingConsent("user-cap", "uid-0001", ""); !ok {
			t.Fatal("expected uid-0001 to remain")
		}
		if _, _, ok := client.lookupPendingConsent("user-cap", "uid-overflow", ""); !ok {
			t.Fatal("expected uid-overflow to remain")
		}
	})

	t.Run("concurrent POST /auth/callback consumes pending consent once", func(t *testing.T) {
		var finalizeCalls atomic.Int32
		entered := make(chan struct{}, 2)
		rejected := make(chan struct{}, 2)
		gate := make(chan struct{})
		mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			finalizeCalls.Add(1)
			entered <- struct{}{}
			<-gate
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"finalized"}`))
		}))
		defer mockAgent.Close()

		client := &A2AClient{baseURL: mockAgent.URL, authMode: "none", httpClient: mockAgent.Client()}
		client.recordPendingConsent(pendingConsent{
			InitiatorUserID: "demo_user",
			SessionID:       "sess-race",
			UID:             "uid-race",
			AuthProviderID:  "projects/p/locations/us-central1/authProviders/prov",
			ConsentNonce:    "nonce-race",
		})
		srv := &Server{Store: newMockStore(), Agent: client}
		r := newTestAuthCallbackRouter(srv)

		var (
			wg        sync.WaitGroup
			startGate = make(chan struct{})
			codes     [2]int
		)
		raceCSRF := signAuthCSRFToken(srv.authCSRFSigningKey(), "demo_user", "nonce-race", time.Now().UTC().Add(time.Minute))
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startGate
				form := url.Values{
					"csrf_token":               {raceCSRF},
					"uuid":                     {"uid-race"},
					"user_id_validation_state": {"state-race"},
				}
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/auth/callback", strings.NewReader(form.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.AddCookie(&http.Cookie{Name: authCallbackCSRFCookie, Value: raceCSRF})
				r.ServeHTTP(w, req)
				codes[idx] = w.Code
				if w.Code != http.StatusSeeOther {
					rejected <- struct{}{}
				}
			}(i)
		}
		close(startGate)
		// Wait until one request is blocked in upstream finalize and the contender has been rejected (or both entered).
		<-entered
		select {
		case <-rejected:
		case <-entered:
		case <-time.After(2 * time.Second):
			close(gate)
			t.Fatal("timed out waiting for concurrent contender request")
		}
		close(gate)
		wg.Wait()

		if finalizeCalls.Load() != 1 {
			t.Fatalf("finalizeCalls = %d, want 1", finalizeCalls.Load())
		}
		ok := (codes[0] == http.StatusSeeOther && codes[1] == http.StatusBadRequest) ||
			(codes[1] == http.StatusSeeOther && codes[0] == http.StatusBadRequest)
		if !ok {
			t.Fatalf("expected one 303 and one 400, got %v", codes)
		}
	})
}

func TestAuthCallbackPost_ForwardsVerifiedIAPAssertion(t *testing.T) {
	origValidate := validateIAPJWT
	defer func() { validateIAPJWT = origValidate }()
	const testAud = "/projects/123456/locations/us-central1/services/portfolio-copilot-frontend"
	validateIAPJWT = func(_ context.Context, jwtToken, audience string) (*idtoken.Payload, error) {
		if audience != testAud || jwtToken != "verified-callback-jwt" {
			return nil, fmt.Errorf("invalid assertion")
		}
		return &idtoken.Payload{
			Issuer:  expectedIAPIssuer,
			Subject: "accounts.google.com:111111111111111111111",
			Claims:  map[string]any{"email": "usera@example.com"},
		}, nil
	}

	tests := []struct {
		name          string
		iapAudience   string
		forward       bool
		wantStatus    int
		wantAssertion string
	}{
		{
			name:          "forwards verified assertion when enabled",
			iapAudience:   testAud,
			forward:       true,
			wantStatus:    http.StatusSeeOther,
			wantAssertion: "verified-callback-jwt",
		},
		{
			name:          "omits assertion when ForwardUserAssertion is false",
			iapAudience:   testAud,
			forward:       false,
			wantStatus:    http.StatusSeeOther,
			wantAssertion: "",
		},
		{
			name:        "rejects request when IAP audience is unset",
			iapAudience: "",
			forward:     true,
			wantStatus:  http.StatusUnauthorized,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotAssertions []string
			mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/auth/finalize" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				gotAssertions = append([]string(nil), r.Header.Values("X-User-Assertion")...)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"finalized"}`))
			}))
			defer mockAgent.Close()

			client := &A2AClient{
				baseURL:              mockAgent.URL,
				authMode:             "none",
				ForwardUserAssertion: tc.forward,
				httpClient:           mockAgent.Client(),
			}
			client.recordPendingConsent(pendingConsent{
				InitiatorUserID: "111111111111111111111",
				SessionID:       "sess-1",
				UID:             "uid-1",
				AuthProviderID:  "projects/demo/locations/us-central1/authProviders/prov-1",
				ConsentNonce:    "nonce-1",
			})
			srv := &Server{
				Store:          newMockStore(),
				Agent:          client,
				RequireIAP:     true,
				IAPJWTAudience: tc.iapAudience,
			}
			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.POST("/auth/callback", IAPIdentityMiddleware(true, tc.iapAudience), srv.HandleAuthCallbackPost)

			csrfToken := signAuthCSRFToken(srv.authCSRFSigningKey(), "111111111111111111111", "nonce-1", time.Now().UTC().Add(time.Minute))
			form := url.Values{
				"csrf_token":               {csrfToken},
				"uuid":                     {"uid-1"},
				"user_id_validation_state": {"state-1"},
			}
			req := httptest.NewRequest(http.MethodPost, "/auth/callback", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("X-Goog-IAP-JWT-Assertion", "verified-callback-jwt")
			req.Header.Set("X-Goog-Authenticated-User-ID", "accounts.google.com:111111111111111111111")
			req.AddCookie(&http.Cookie{Name: authCallbackCSRFCookie, Value: csrfToken})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantAssertion == "" {
				if len(gotAssertions) != 0 {
					t.Fatalf("X-User-Assertion = %v, want absent", gotAssertions)
				}
			} else if len(gotAssertions) != 1 || gotAssertions[0] != tc.wantAssertion {
				t.Fatalf("X-User-Assertion = %v, want [%s]", gotAssertions, tc.wantAssertion)
			}
		})
	}
}

func TestAuthCallback_SameOriginHostPrefixAndHMACBinding(t *testing.T) {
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
