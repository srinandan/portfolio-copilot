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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/documentai"
)

func TestW2Handlers_EndToEnd(t *testing.T) {
	mock := newMockStore()
	mockParser := documentai.NewMockW2Parser()
	srv := &Server{
		Store:       mock,
		DocAIParser: mockParser,
	}
	r := setupTestRouterWithServer(srv)

	// 1. Upload valid W-2 PDF
	req, err := createW2MultipartUpload("w2_2024.pdf", "user_abc", []byte("%PDF-1.4 test document"))
	if err != nil {
		t.Fatalf("failed to create upload request: %v", err)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for W-2 upload, got %d: %s", w.Code, w.Body.String())
	}

	var uploadedDoc contracts.W2Document
	if err := json.Unmarshal(w.Body.Bytes(), &uploadedDoc); err != nil {
		t.Fatalf("failed to parse upload response: %v", err)
	}
	if uploadedDoc.UserID != "user_abc" || uploadedDoc.TaxYear != 2024 {
		t.Errorf("unexpected doc metadata: %+v", uploadedDoc)
	}
	if uploadedDoc.WagesAndCompensation.Box1WagesTipsOtherCompUSD != 220000.0 {
		t.Errorf("unexpected Box 1 wages: %v", uploadedDoc.WagesAndCompensation.Box1WagesTipsOtherCompUSD)
	}

	// 2. Query W-2 documents for user
	getReq, _ := http.NewRequest(http.MethodGet, "/api/profile/w2?user_id=user_abc", nil)
	getW := httptest.NewRecorder()
	r.ServeHTTP(getW, getReq)

	if getW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for get W-2s, got %d", getW.Code)
	}
	var docList []contracts.W2Document
	if err := json.Unmarshal(getW.Body.Bytes(), &docList); err != nil {
		t.Fatalf("failed to unmarshal W-2 list: %v", err)
	}
	if len(docList) != 1 || docList[0].ID != uploadedDoc.ID {
		t.Fatalf("expected 1 document with ID %s, got %d documents", uploadedDoc.ID, len(docList))
	}

	// 3. Apply W-2 to Profile
	applyReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("/api/profile/w2/%s/apply?user_id=user_abc", uploadedDoc.ID), nil)
	applyW := httptest.NewRecorder()
	r.ServeHTTP(applyW, applyReq)

	if applyW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for apply W-2, got %d: %s", applyW.Code, applyW.Body.String())
	}

	profileReq, _ := http.NewRequest(http.MethodGet, "/api/profile?user_id=user_abc", nil)
	profileW := httptest.NewRecorder()
	r.ServeHTTP(profileW, profileReq)
	var updatedProfile contracts.UserProfile
	if err := json.Unmarshal(profileW.Body.Bytes(), &updatedProfile); err != nil {
		t.Fatalf("failed to parse profile response: %v", err)
	}
	if updatedProfile.AnnualIncomeUSD != 220000.0 {
		t.Errorf("expected AnnualIncomeUSD = 220000, got %v", updatedProfile.AnnualIncomeUSD)
	}

	// 4. Delete W-2 document
	delReq, _ := http.NewRequest(http.MethodDelete, fmt.Sprintf("/api/profile/w2/%s?user_id=user_abc", uploadedDoc.ID), nil)
	delW := httptest.NewRecorder()
	r.ServeHTTP(delW, delReq)

	if delW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for delete W-2, got %d", delW.Code)
	}

	// Verify deleted
	getReq2, _ := http.NewRequest(http.MethodGet, "/api/profile/w2?user_id=user_abc", nil)
	getW2 := httptest.NewRecorder()
	r.ServeHTTP(getW2, getReq2)
	var docList2 []contracts.W2Document
	_ = json.Unmarshal(getW2.Body.Bytes(), &docList2)
	if len(docList2) != 0 {
		t.Errorf("expected 0 documents after delete, got %d", len(docList2))
	}
}

func TestW2Handlers_ValidationErrors(t *testing.T) {
	mock := newMockStore()
	mockParser := documentai.NewMockW2Parser()
	srv := &Server{
		Store:       mock,
		DocAIParser: mockParser,
	}
	r := setupTestRouterWithServer(srv)

	// Unsupported extension (.txt)
	req1, _ := createW2MultipartUpload("w2.txt", "user1", []byte("hello"))
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusBadRequest {
		t.Errorf("expected 400 Bad Request for .txt file, got %d", w1.Code)
	}

	// Delete non-existent ID
	delReq, _ := http.NewRequest(http.MethodDelete, "/api/profile/w2/non-existent-id?user_id=user1", nil)
	delW := httptest.NewRecorder()
	r.ServeHTTP(delW, delReq)
	if delW.Code != http.StatusNotFound {
		t.Errorf("expected 404 Not Found for deleting non-existent W-2, got %d", delW.Code)
	}

	// Apply non-existent ID
	applyReq, _ := http.NewRequest(http.MethodPost, "/api/profile/w2/non-existent-id/apply?user_id=user1", nil)
	applyW := httptest.NewRecorder()
	r.ServeHTTP(applyW, applyReq)
	if applyW.Code != http.StatusNotFound {
		t.Errorf("expected 404 Not Found for applying non-existent W-2, got %d", applyW.Code)
	}
}

func TestW2Handlers_ProfilePreservation(t *testing.T) {
	mock := newMockStore()
	mockParser := documentai.NewMockW2Parser()
	srv := &Server{
		Store:       mock,
		DocAIParser: mockParser,
	}
	r := setupTestRouterWithServer(srv)

	// Pre-seed an existing profile for user_custom
	existingProfile := &contracts.UserProfile{
		UserID:              "user_custom",
		FullName:            "Custom User",
		Occupation:          "Senior Architect",
		AnnualIncomeUSD:     120000.0,
		TargetRetirementAge: 62,
		RiskToleranceNotes:  "Moderate risk with 30-year horizon",
	}
	_ = mock.SetUserProfile(context.Background(), "user_custom", existingProfile)

	// Upload a W-2
	uploadReq, _ := createW2MultipartUpload("w2_2024.pdf", "user_custom", []byte("%PDF-fake-content"))
	uploadW := httptest.NewRecorder()
	r.ServeHTTP(uploadW, uploadReq)
	var uploadedDoc contracts.W2Document
	_ = json.Unmarshal(uploadW.Body.Bytes(), &uploadedDoc)

	// Apply W-2
	applyReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("/api/profile/w2/%s/apply?user_id=user_custom", uploadedDoc.ID), nil)
	applyW := httptest.NewRecorder()
	r.ServeHTTP(applyW, applyReq)

	if applyW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", applyW.Code, applyW.Body.String())
	}

	// Verify profile retained existing fields and only updated income (occupation not overwritten since already non-empty)
	updated, _ := mock.GetUserProfile(context.Background(), "user_custom")
	if updated.FullName != "Custom User" {
		t.Errorf("expected FullName preserved, got %s", updated.FullName)
	}
	if updated.Occupation != "Senior Architect" {
		t.Errorf("expected Occupation preserved, got %s", updated.Occupation)
	}
	if updated.AnnualIncomeUSD != 220000.0 {
		t.Errorf("expected AnnualIncomeUSD updated to 220000, got %v", updated.AnnualIncomeUSD)
	}
	if updated.RiskToleranceNotes != "Moderate risk with 30-year horizon" {
		t.Errorf("expected RiskToleranceNotes preserved, got %s", updated.RiskToleranceNotes)
	}
}

func TestW2Handlers_FallbackMode_UnknownIDReturns404(t *testing.T) {
	srv := &Server{Store: nil, BQRunner: nil}
	r := setupTestRouterWithServer(srv)

	// Apply unknown ID
	req1, _ := http.NewRequest(http.MethodPost, "/api/profile/w2/invalid-id/apply?user_id=demo_user", nil)
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusNotFound {
		t.Errorf("expected 404 Not Found for invalid ID in fallback mode, got %d", w1.Code)
	}

	// Delete unknown ID
	req2, _ := http.NewRequest(http.MethodDelete, "/api/profile/w2/invalid-id?user_id=demo_user", nil)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusNotFound {
		t.Errorf("expected 404 Not Found for invalid ID in fallback mode, got %d", w2.Code)
	}
}

func TestW2Handlers_DeleteRemovesMirroredDocumentEntry(t *testing.T) {
	mock := newMockStore()
	mockParser := documentai.NewMockW2Parser()
	srv := &Server{
		Store:       mock,
		DocAIParser: mockParser,
	}
	r := setupTestRouterWithServer(srv)

	// Seed an unrelated document for the same user to ensure it is not removed.
	_ = mock.SetDocument(context.Background(), &contracts.DocumentItem{
		ID:           "doc-keep",
		UserID:       "user_abc",
		Filename:     "checking.csv",
		DocumentType: "transactions",
		Status:       "SUCCESS",
	})

	// Upload a W-2; this records both w2_documents/{id} and documents/{id}.
	uploadReq, err := createW2MultipartUpload("w2_2024.pdf", "user_abc", []byte("%PDF-1.4 test"))
	if err != nil {
		t.Fatalf("failed to create upload request: %v", err)
	}
	uploadW := httptest.NewRecorder()
	r.ServeHTTP(uploadW, uploadReq)
	if uploadW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on W-2 upload, got %d: %s", uploadW.Code, uploadW.Body.String())
	}

	var uploaded contracts.W2Document
	if err := json.Unmarshal(uploadW.Body.Bytes(), &uploaded); err != nil {
		t.Fatalf("failed to parse upload response: %v", err)
	}
	if _, ok := mock.documents[uploaded.ID]; !ok {
		t.Fatalf("expected mirrored /documents entry %q to be created on W-2 upload", uploaded.ID)
	}

	// Delete the W-2 and verify both w2_documents and /documents entries are gone.
	delReq, _ := http.NewRequest(http.MethodDelete, fmt.Sprintf("/api/profile/w2/%s?user_id=user_abc", uploaded.ID), nil)
	delW := httptest.NewRecorder()
	r.ServeHTTP(delW, delReq)
	if delW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on W-2 delete, got %d: %s", delW.Code, delW.Body.String())
	}

	// Check /api/profile/w2 is empty.
	w2Req, _ := http.NewRequest(http.MethodGet, "/api/profile/w2?user_id=user_abc", nil)
	w2W := httptest.NewRecorder()
	r.ServeHTTP(w2W, w2Req)
	var w2List []contracts.W2Document
	if err := json.Unmarshal(w2W.Body.Bytes(), &w2List); err != nil {
		t.Fatalf("failed to unmarshal W-2 list: %v", err)
	}
	if len(w2List) != 0 {
		t.Errorf("expected 0 W-2 records after delete, got %d", len(w2List))
	}

	// Check /api/documents no longer contains the deleted W-2, while keeping unrelated docs.
	docsReq, _ := http.NewRequest(http.MethodGet, "/api/documents?user_id=user_abc", nil)
	docsW := httptest.NewRecorder()
	r.ServeHTTP(docsW, docsReq)
	if docsW.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on GET /api/documents, got %d", docsW.Code)
	}
	var docs []contracts.DocumentItem
	if err := json.Unmarshal(docsW.Body.Bytes(), &docs); err != nil {
		t.Fatalf("failed to unmarshal documents list: %v", err)
	}
	if len(docs) != 1 || docs[0].ID != "doc-keep" {
		t.Fatalf("expected only doc-keep to remain in /documents, got %+v", docs)
	}
}

func TestUploadW2_StripsRawEntitiesAndSanitizesParserError(t *testing.T) {
	mock := newMockStore()
	parser := &documentai.MockW2Parser{
		CustomW2: &contracts.W2Document{
			ID:         "w2-custom-raw",
			TaxYear:    2025,
			Status:     contracts.W2StatusSuccess,
			UploadedAt: "2026-01-01T00:00:00Z",
			RawEntities: map[string]string{
				"unexpected_tin_field": "123-45-6789",
			},
		},
	}
	srv := &Server{Store: mock, DocAIParser: parser}
	r := setupTestRouterWithServer(srv)

	req, err := createW2MultipartUpload("w2_2025.pdf", "user_raw", []byte("%PDF-1.4 body"))
	if err != nil {
		t.Fatalf("createW2MultipartUpload: %v", err)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "raw_entities") || strings.Contains(w.Body.String(), "123-45-6789") {
		t.Fatalf("response unexpectedly included raw_entities: %s", w.Body.String())
	}
	stored, ok := mock.w2Docs["w2-custom-raw"]
	if !ok {
		t.Fatal("expected W-2 doc to be persisted")
	}
	if len(stored.RawEntities) != 0 {
		t.Errorf("expected stored RawEntities to be nil/empty, got %v", stored.RawEntities)
	}

	parser.FailErr = errors.New("rpc error: code = PermissionDenied desc = internal processor secret")
	reqFail, _ := createW2MultipartUpload("w2_2025.pdf", "user_raw", []byte("%PDF-1.4 body"))
	wFail := httptest.NewRecorder()
	r.ServeHTTP(wFail, reqFail)
	if wFail.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", wFail.Code, wFail.Body.String())
	}
	if strings.Contains(wFail.Body.String(), "internal processor secret") {
		t.Fatalf("W-2 upload error leaked raw parser error: %s", wFail.Body.String())
	}
}
