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
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/contracts"
)

func makeTestIAPJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"ES256","typ":"JWT"}`))
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("sig"))
	return header + "." + payload + "." + sig
}

func TestHandleGetMe(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name          string
		query         string
		headers       map[string]string
		store         *mockStore
		nilStore      bool
		wantStatus    int
		wantFirstName string
		wantFullName  string
		wantEmail     string
		wantSource    string
	}{
		{
			name: "prefers caller's own profile full_name while surfacing IAP email",
			headers: map[string]string{
				"X-Goog-Authenticated-User-ID":    "accounts.google.com:1000000000001",
				"X-Goog-Authenticated-User-Email": "accounts.google.com:nandan@example.com",
			},
			store: &mockStore{
				profiles: map[string]*contracts.UserProfile{
					"1000000000001": {
						UserID:   "1000000000001",
						FullName: "Nandan Sridhar",
						Email:    "nandan@example.com",
					},
					"demo_user": {
						UserID:   "demo_user",
						FullName: "Alex Mercer",
					},
				},
			},
			wantStatus:    http.StatusOK,
			wantFirstName: "Nandan",
			wantFullName:  "Nandan Sridhar",
			wantEmail:     "nandan@example.com",
			wantSource:    "profile",
		},
		{
			name: "IAP user never inherits demo_user profile and falls back to IAP email",
			headers: map[string]string{
				"X-Goog-Authenticated-User-ID":    "accounts.google.com:1000000000002",
				"X-Goog-Authenticated-User-Email": "accounts.google.com:jane.doe@example.com",
			},
			store: &mockStore{
				profiles: map[string]*contracts.UserProfile{
					"demo_user": {
						UserID:   "demo_user",
						FullName: "Alex Mercer",
					},
				},
			},
			wantStatus:    http.StatusOK,
			wantFirstName: "Jane",
			wantEmail:     "jane.doe@example.com",
			wantSource:    "iap",
		},
		{
			name: "falls back to IAP email when profile is missing",
			headers: map[string]string{
				"X-Goog-Authenticated-User-Email": "accounts.google.com:jane.doe@example.com",
			},
			store:         &mockStore{},
			wantStatus:    http.StatusOK,
			wantFirstName: "Jane",
			wantEmail:     "jane.doe@example.com",
			wantSource:    "iap",
		},
		{
			name: "skips placeholder demo_user profile name and falls back to IAP email",
			headers: map[string]string{
				"X-Goog-Authenticated-User-Email": "accounts.google.com:taylor@example.com",
			},
			store: &mockStore{
				profiles: map[string]*contracts.UserProfile{
					"taylor_example_com": {
						UserID:   "taylor_example_com",
						FullName: "demo_user",
					},
				},
			},
			wantStatus:    http.StatusOK,
			wantFirstName: "Taylor",
			wantEmail:     "taylor@example.com",
			wantSource:    "iap",
		},
		{
			name: "extracts email from IAP JWT assertion when email header is absent",
			headers: map[string]string{
				"X-Goog-IAP-JWT-Assertion": makeTestIAPJWT(t, map[string]any{"email": "priya_sharma@example.com", "sub": "12345"}),
			},
			store:         &mockStore{},
			wantStatus:    http.StatusOK,
			wantFirstName: "Priya",
			wantEmail:     "priya_sharma@example.com",
			wantSource:    "iap",
		},
		{
			name: "falls back gracefully on Firestore read error",
			headers: map[string]string{
				"X-Goog-Authenticated-User-Email": "accounts.google.com:sam@example.com",
			},
			store: &mockStore{
				failAll: true,
			},
			wantStatus:    http.StatusOK,
			wantFirstName: "Sam",
			wantEmail:     "sam@example.com",
			wantSource:    "iap",
		},
		{
			name:          "returns anonymous when Firestore has no profile and no IAP header",
			store:         &mockStore{},
			wantStatus:    http.StatusOK,
			wantFirstName: "",
			wantSource:    "anonymous",
		},
		{
			name:          "uses default demo profile in local fallback mode without Firestore or IAP",
			nilStore:      true,
			wantStatus:    http.StatusOK,
			wantFirstName: "Alex",
			wantFullName:  "Alex Mercer",
			wantEmail:     "alex.mercer@example.com",
			wantSource:    "default",
		},
		{
			name: "uses IAP identity when Firestore is nil and IAP header is present",
			headers: map[string]string{
				"X-Goog-Authenticated-User-Email": "accounts.google.com:morgan@example.com",
			},
			nilStore:      true,
			wantStatus:    http.StatusOK,
			wantFirstName: "Morgan",
			wantEmail:     "morgan@example.com",
			wantSource:    "iap",
		},
		{
			name:       "rejects invalid user_id query parameter",
			query:      "?user_id=../../bad",
			store:      &mockStore{},
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := &Server{}
			if !tc.nilStore {
				srv.Store = tc.store
			}

			r := gin.New()
			r.GET("/api/me", srv.HandleGetMe)

			req := httptest.NewRequest(http.MethodGet, "/api/me"+tc.query, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantStatus != http.StatusOK {
				return
			}
			if gotCC := w.Header().Get("Cache-Control"); gotCC != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", gotCC)
			}

			var got UserIdentity
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if got.FirstName != tc.wantFirstName {
				t.Errorf("first_name = %q, want %q", got.FirstName, tc.wantFirstName)
			}
			if got.FullName != tc.wantFullName {
				t.Errorf("full_name = %q, want %q", got.FullName, tc.wantFullName)
			}
			if got.Email != tc.wantEmail {
				t.Errorf("email = %q, want %q", got.Email, tc.wantEmail)
			}
			if got.Source != tc.wantSource {
				t.Errorf("source = %q, want %q", got.Source, tc.wantSource)
			}
		})
	}
}
