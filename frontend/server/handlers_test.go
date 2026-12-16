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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/documentai"
)

func TestGetHoldingsEndpoint(t *testing.T) {
	r := setupTestRouter()
	req, _ := http.NewRequest(http.MethodGet, "/api/holdings?user_id=test_user", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var snapshot contracts.HoldingsSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatalf("failed to unmarshal HoldingsSnapshot: %v", err)
	}
	if snapshot.TotalValueUSD == nil || *snapshot.TotalValueUSD <= 0 {
		t.Errorf("expected positive TotalValueUSD, got %v", snapshot.TotalValueUSD)
	}
}

func TestGetDocumentsEndpoint_UserScoping(t *testing.T) {
	mock := newMockStore()
	mock.documents["doc-alice"] = contracts.DocumentItem{
		ID:       "doc-alice",
		UserID:   "alice",
		Filename: "alice.csv",
		Status:   "SUCCESS",
	}
	mock.documents["doc-bob"] = contracts.DocumentItem{
		ID:       "doc-bob",
		UserID:   "bob",
		Filename: "bob.csv",
		Status:   "SUCCESS",
	}

	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	req, _ := http.NewRequest(http.MethodGet, "/api/documents?user_id=alice", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var docs []contracts.DocumentItem
	if err := json.Unmarshal(w.Body.Bytes(), &docs); err != nil {
		t.Fatalf("failed to unmarshal DocumentItem slice: %v", err)
	}
	if len(docs) != 1 || docs[0].UserID != "alice" {
		t.Errorf("expected 1 document for alice, got %v", docs)
	}
}

func TestSetUserProfileEndpoint_WithMockStore(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	body := `{"user_id":"demo_user","full_name":"Alex Mercer","age":46,"marital_status":"married"}`
	req, _ := http.NewRequest(http.MethodPost, "/api/profile", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}
	if mock.profiles["demo_user"] == nil || mock.profiles["demo_user"].FullName != "Alex Mercer" {
		t.Errorf("expected profile saved to mock store")
	}
}

func TestGetOnboardingEndpoint_NilStoreReturnsHasActiveIPSFalse(t *testing.T) {
	srv := &Server{Store: nil}
	r := setupTestRouterWithServer(srv)

	req, _ := http.NewRequest(http.MethodGet, "/api/onboarding?user_id=demo_user", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var profile contracts.OnboardingProfile
	if err := json.Unmarshal(w.Body.Bytes(), &profile); err != nil {
		t.Fatalf("failed to unmarshal OnboardingProfile: %v", err)
	}
	if profile.HasActiveIPS {
		t.Errorf("expected HasActiveIPS=false in nil store mode")
	}
}

func TestGetOnboardingEndpoint_WithActiveIPS(t *testing.T) {
	mock := newMockStore()
	mock.ips["demo_user"] = &contracts.InvestmentPolicyStatement{
		IPSID:            "ips_123",
		UserID:           "demo_user",
		Version:          1,
		TimeHorizonYears: 10,
		RiskTolerance:    contracts.RiskToleranceAggressive,
		Goals: []contracts.Goal{
			{Name: "House", TargetAmountUSD: 500000, TargetDate: "2030-01-01"},
		},
		Constraints: contracts.Constraints{
			ConcentrationLimitPercent: 20,
		},
	}
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	req, _ := http.NewRequest(http.MethodGet, "/api/onboarding?user_id=demo_user", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var profile contracts.OnboardingProfile
	if err := json.Unmarshal(w.Body.Bytes(), &profile); err != nil {
		t.Fatalf("failed to unmarshal OnboardingProfile: %v", err)
	}
	if !profile.HasActiveIPS || profile.IPSID != "ips_123" {
		t.Errorf("expected HasActiveIPS=true with IPSID ips_123, got %+v", profile)
	}
	if profile.Constraints == nil || profile.Constraints.ConcentrationLimitPercent != 20 {
		t.Errorf("expected constraints pointer with concentration limit 20, got %+v", profile.Constraints)
	}
}

func TestHandlers_StoreErrorReturns5xx(t *testing.T) {
	mock := newMockStore()
	mock.failAll = true
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/holdings?user_id=usr_test"},
		{http.MethodGet, "/api/spending_report?user_id=usr_test"},
		{http.MethodGet, "/api/drift_report?user_id=usr_test"},
		{http.MethodGet, "/api/documents?user_id=usr_test"},
		{http.MethodGet, "/api/profile?user_id=usr_test"},
		{http.MethodGet, "/api/onboarding?user_id=usr_test"},
	}

	for _, ep := range endpoints {
		req, _ := http.NewRequest(ep.method, ep.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadGateway && w.Code != http.StatusInternalServerError {
			t.Errorf("endpoint %s %s returned %d, expected 502/500 on upstream error", ep.method, ep.path, w.Code)
		}
	}
}

func TestHandlers_NilStoreReturnsFallback(t *testing.T) {
	srv := &Server{Store: nil}
	r := setupTestRouterWithServer(srv)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/holdings?user_id=usr_test"},
		{http.MethodGet, "/api/spending_report?user_id=usr_test"},
		{http.MethodGet, "/api/drift_report?user_id=usr_test"},
		{http.MethodGet, "/api/documents?user_id=usr_test"},
		{http.MethodGet, "/api/profile?user_id=usr_test"},
		{http.MethodGet, "/api/profile/w2?user_id=usr_test"},
		{http.MethodGet, "/api/onboarding?user_id=usr_test"},
	}

	for _, ep := range endpoints {
		req, _ := http.NewRequest(ep.method, ep.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("endpoint %s %s returned %d, expected 200 OK when Store is nil", ep.method, ep.path, w.Code)
		}
	}
}

func TestHandlers_RejectMalformedUserID(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	malformedIDs := []string{
		"../traversal",
		"user/subcollection",
		"user;DROP",
		"user space",
		"user@domain",
	}

	for _, badID := range malformedIDs {
		escapedID := url.QueryEscape(badID)
		// GET endpoints with bad user_id
		getEndpoints := []string{
			"/api/holdings?user_id=" + escapedID,
			"/api/spending_report?user_id=" + escapedID,
			"/api/drift_report?user_id=" + escapedID,
			"/api/documents?user_id=" + escapedID,
			"/api/profile?user_id=" + escapedID,
			"/api/onboarding?user_id=" + escapedID,
			"/api/profile/w2?user_id=" + escapedID,
		}

		for _, path := range getEndpoints {
			req, _ := http.NewRequest(http.MethodGet, path, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Errorf("path %s with bad user_id %q returned %d, want 400 Bad Request", path, badID, w.Code)
			}
		}

		// POST profile with bad user_id
		body := fmt.Sprintf(`{"user_id":%q,"full_name":"Attacker"}`, badID)
		req, _ := http.NewRequest(http.MethodPost, "/api/profile", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("POST /api/profile with bad user_id %q returned %d, want 400 Bad Request", badID, w.Code)
		}
	}
}

func TestHandlers_NilStoreFailsClosedWithRequireIAP(t *testing.T) {
	stubTestIAPJWT(t, testIAPAudience, map[string]testIAPUser{
		"jwt-u1": {sub: "accounts.google.com:u1", email: "u1@example.com"},
	})
	srv := &Server{
		Store:          nil,
		DocAIParser:    documentai.NewMockW2Parser(),
		RequireIAP:     true,
		IAPJWTAudience: testIAPAudience,
	}
	r := setupTestRouterWithServer(srv)

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/holdings", ""},
		{http.MethodGet, "/api/spending_report", ""},
		{http.MethodGet, "/api/drift_report", ""},
		{http.MethodGet, "/api/documents", ""},
		{http.MethodGet, "/api/profile", ""},
		{http.MethodPost, "/api/profile", `{"full_name":"Test"}`},
		{http.MethodGet, "/api/onboarding", ""},
		{http.MethodGet, "/api/profile/w2", ""},
		{http.MethodDelete, "/api/profile/w2/w2-demo-1", ""},
		{http.MethodPost, "/api/profile/w2/w2-demo-1/apply", ""},
	}

	for _, ep := range endpoints {
		req := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
		if ep.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-u1")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s returned %d, want 503 with RequireIAP=true and nil Store; body=%s", ep.method, ep.path, w.Code, w.Body.String())
		}
	}

	w2Req, err := createW2MultipartUpload("w2_2025.pdf", "", []byte("%PDF-1.4 body"))
	if err != nil {
		t.Fatalf("createW2MultipartUpload: %v", err)
	}
	w2Req.Header.Set("X-Goog-IAP-JWT-Assertion", "jwt-u1")
	w2W := httptest.NewRecorder()
	r.ServeHTTP(w2W, w2Req)
	if w2W.Code != http.StatusServiceUnavailable {
		t.Errorf("POST /api/profile/w2/upload returned %d, want 503 with RequireIAP=true and nil Store; body=%s", w2W.Code, w2W.Body.String())
	}
}
