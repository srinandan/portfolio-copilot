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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/contracts"
)

type failingUpdateIPSStore struct {
	*mockStore
}

func (s *failingUpdateIPSStore) UpdateIPS(_ context.Context, _ *contracts.InvestmentPolicyStatement) error {
	return errors.New("secret firestore write detail")
}

func onboardingRouter(srv *Server) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/onboarding", srv.HandleApplyOnboarding)
	return r
}

const validOnboardingPayload = `{
  "user_id": "demo_user",
  "trigger": "initial",
  "approval_required_above_usd": 1000,
  "approval_required_above_percent": 5,
  "result": {
    "user_id": "demo_user",
    "primary_goal": {"name": "Retirement", "target_amount_usd": 1500000, "target_date": "2045-01-01"},
    "risk_tolerance": "moderate",
    "time_horizon_years": 15,
    "target_allocation": [
      {"asset_class": "equity", "target_percent": 60, "min_percent": 50, "max_percent": 70},
      {"asset_class": "bonds", "target_percent": 30, "min_percent": 20, "max_percent": 40},
      {"asset_class": "cash", "target_percent": 10, "min_percent": 5, "max_percent": 15}
    ],
    "constraints": {"concentration_limit_percent": 20},
    "identified_liabilities": [
      {"liability_id": "l-1", "type": "mortgage", "balance_usd": 250000, "minimum_payment_usd": 1800}
    ],
    "interview_summary": "Wizard submission"
  }
}`

func TestHandleApplyOnboarding(t *testing.T) {
	t.Run("missing result returns 400", func(t *testing.T) {
		r := onboardingRouter(&Server{Store: newMockStore()})
		req := httptest.NewRequest(http.MethodPost, "/api/onboarding", strings.NewReader(`{"user_id":"demo_user"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("no store configured returns 503", func(t *testing.T) {
		r := onboardingRouter(&Server{})
		req := httptest.NewRequest(http.MethodPost, "/api/onboarding", strings.NewReader(validOnboardingPayload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("store persistence failure returns sanitized 500", func(t *testing.T) {
		r := onboardingRouter(&Server{Store: &failingUpdateIPSStore{mockStore: newMockStore()}})
		req := httptest.NewRequest(http.MethodPost, "/api/onboarding", strings.NewReader(validOnboardingPayload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d: %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "secret firestore write detail") {
			t.Fatalf("expected sanitized error without raw store error, got %s", w.Body.String())
		}
	})

	t.Run("concentration limit above integrity ceiling returns 422", func(t *testing.T) {
		r := onboardingRouter(&Server{Store: newMockStore()})
		bad := strings.Replace(validOnboardingPayload, `"concentration_limit_percent": 20`, `"concentration_limit_percent": 95`, 1)
		req := httptest.NewRequest(http.MethodPost, "/api/onboarding", strings.NewReader(bad))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("initial apply creates v1 and subsequent apply supersedes to v2", func(t *testing.T) {
		ms := newMockStore()
		r := onboardingRouter(&Server{Store: ms})

		req1 := httptest.NewRequest(http.MethodPost, "/api/onboarding", strings.NewReader(validOnboardingPayload))
		req1.Header.Set("Content-Type", "application/json")
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, req1)

		if w1.Code != http.StatusOK {
			t.Fatalf("expected 200 on initial apply, got %d: %s", w1.Code, w1.Body.String())
		}
		var res1 struct {
			Status           string `json:"status"`
			IPSID            string `json:"ips_id"`
			Version          int    `json:"version"`
			LiabilitiesCount int    `json:"liabilities_count"`
		}
		if err := json.Unmarshal(w1.Body.Bytes(), &res1); err != nil {
			t.Fatalf("unmarshal v1: %v", err)
		}
		if res1.Status != "applied" || res1.Version != 1 || res1.LiabilitiesCount != 1 || res1.IPSID == "" {
			t.Fatalf("unexpected v1 response: %+v", res1)
		}

		// Re-submitting should supersede on the same IPSID with version 2.
		req2 := httptest.NewRequest(http.MethodPost, "/api/onboarding", strings.NewReader(validOnboardingPayload))
		req2.Header.Set("Content-Type", "application/json")
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)

		if w2.Code != http.StatusOK {
			t.Fatalf("expected 200 on second apply, got %d: %s", w2.Code, w2.Body.String())
		}
		var res2 struct {
			IPSID   string `json:"ips_id"`
			Version int    `json:"version"`
		}
		_ = json.Unmarshal(w2.Body.Bytes(), &res2)
		if res2.IPSID != res1.IPSID || res2.Version != 2 {
			t.Fatalf("expected same IPSID (%s) v2, got %+v", res1.IPSID, res2)
		}
	})
}
