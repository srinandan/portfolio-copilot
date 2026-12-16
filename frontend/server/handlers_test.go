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
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	cloudbigquery "cloud.google.com/go/bigquery"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"portfolio-copilot/pkg/bigquery"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/documentai"
	"portfolio-copilot/pkg/store"
)

var errMockNotFound = status.Error(codes.NotFound, "not found")

var _ store.Store = (*mockStore)(nil)
var _ bigquery.Runner = (*mockBQRunner)(nil)

// mockStore implements store.Store for unit tests.
type mockStore struct {
	documents       map[string]contracts.DocumentItem
	holdings        map[string]*contracts.HoldingsSnapshot
	liabilities     map[string]*contracts.LiabilitiesSnapshot
	ips             map[string]*contracts.InvestmentPolicyStatement
	profiles        map[string]*contracts.UserProfile
	spendingReports map[string]*contracts.SpendingReport
	driftReports    map[string]*contracts.DriftReport
	w2Docs          map[string]contracts.W2Document
	proposedActions map[string]*contracts.ProposedAction
	brokerCreds     map[string]*contracts.BrokerCredentialRecord
	auditLogs       []*contracts.AuditLogEntry
	failAll         bool
}

func newMockStore() *mockStore {
	return &mockStore{
		documents:       make(map[string]contracts.DocumentItem),
		holdings:        make(map[string]*contracts.HoldingsSnapshot),
		liabilities:     make(map[string]*contracts.LiabilitiesSnapshot),
		ips:             make(map[string]*contracts.InvestmentPolicyStatement),
		profiles:        make(map[string]*contracts.UserProfile),
		spendingReports: make(map[string]*contracts.SpendingReport),
		driftReports:    make(map[string]*contracts.DriftReport),
		w2Docs:          make(map[string]contracts.W2Document),
		proposedActions: make(map[string]*contracts.ProposedAction),
		brokerCreds:     make(map[string]*contracts.BrokerCredentialRecord),
	}
}

func (m *mockStore) GetHoldings(ctx context.Context, userID string) (*contracts.HoldingsSnapshot, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	h, ok := m.holdings[userID]
	if !ok {
		return nil, errMockNotFound
	}
	return h, nil
}

func (m *mockStore) SetHoldings(ctx context.Context, userID string, snapshot *contracts.HoldingsSnapshot) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	m.holdings[userID] = snapshot
	return nil
}

func (m *mockStore) GetSpendingReport(ctx context.Context, userID string) (*contracts.SpendingReport, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	r, ok := m.spendingReports[userID]
	if !ok {
		return nil, errMockNotFound
	}
	return r, nil
}

func (m *mockStore) GetDriftReport(ctx context.Context, userID string) (*contracts.DriftReport, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	r, ok := m.driftReports[userID]
	if !ok {
		return nil, errMockNotFound
	}
	return r, nil
}

func (m *mockStore) GetDocuments(ctx context.Context, userID string) ([]contracts.DocumentItem, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	var res []contracts.DocumentItem
	for _, doc := range m.documents {
		if doc.UserID == userID {
			res = append(res, doc)
		}
	}
	return res, nil
}

func (m *mockStore) SetDocument(ctx context.Context, item *contracts.DocumentItem) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	m.documents[item.ID] = *item
	return nil
}

func (m *mockStore) GetActiveIPS(ctx context.Context, userID string) (*contracts.InvestmentPolicyStatement, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	ips, ok := m.ips[userID]
	if !ok {
		return nil, errMockNotFound
	}
	return ips, nil
}

func (m *mockStore) UpdateIPS(ctx context.Context, ips *contracts.InvestmentPolicyStatement) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	m.ips[ips.UserID] = ips
	return nil
}

func (m *mockStore) GetLiabilities(ctx context.Context, userID string) (*contracts.LiabilitiesSnapshot, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	l, ok := m.liabilities[userID]
	if !ok {
		return nil, errMockNotFound
	}
	return l, nil
}

func (m *mockStore) SetLiabilities(ctx context.Context, userID string, snapshot *contracts.LiabilitiesSnapshot) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	m.liabilities[userID] = snapshot
	return nil
}

func (m *mockStore) GetUserProfile(ctx context.Context, userID string) (*contracts.UserProfile, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	p, ok := m.profiles[userID]
	if !ok {
		return nil, errMockNotFound
	}
	return p, nil
}

func (m *mockStore) SetUserProfile(ctx context.Context, userID string, profile *contracts.UserProfile) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	m.profiles[userID] = profile
	return nil
}

func (m *mockStore) AppendAuditLog(ctx context.Context, entry *contracts.AuditLogEntry) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	m.auditLogs = append(m.auditLogs, entry)
	return nil
}

func (m *mockStore) CreateProposedAction(ctx context.Context, action *contracts.ProposedAction) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	if _, exists := m.proposedActions[action.ActionID]; exists {
		return status.Errorf(codes.AlreadyExists, "proposed action %q already exists", action.ActionID)
	}
	cp := *action
	m.proposedActions[action.ActionID] = &cp
	return nil
}

func (m *mockStore) SetProposedAction(ctx context.Context, action *contracts.ProposedAction) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	cp := *action
	m.proposedActions[action.ActionID] = &cp
	return nil
}

func (m *mockStore) ClaimProposedActionForExecution(ctx context.Context, actionID, userID string, updated *contracts.ProposedAction) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	existing, ok := m.proposedActions[actionID]
	if !ok {
		return errMockNotFound
	}
	if existing.UserID == "" || existing.UserID != userID {
		return status.Errorf(codes.PermissionDenied, "proposed action %q does not belong to caller", actionID)
	}
	if existing.Status != contracts.ActionStatusPendingApproval {
		return status.Errorf(codes.FailedPrecondition, "proposed action %q is in status %q and cannot be modified", actionID, existing.Status)
	}
	cp := *updated
	cp.ActionID = actionID
	cp.UserID = userID
	cp.Status = contracts.ActionStatusApproved
	m.proposedActions[actionID] = &cp
	return nil
}

func (m *mockStore) RejectProposedAction(ctx context.Context, actionID, userID string) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	if err := store.ValidateUserID(userID); err != nil {
		return err
	}
	if err := store.ValidateDocID(actionID); err != nil {
		return fmt.Errorf("invalid action_id: %w", err)
	}
	existing, ok := m.proposedActions[actionID]
	if !ok {
		return errMockNotFound
	}
	if existing.UserID == "" || existing.UserID != userID {
		return status.Errorf(codes.PermissionDenied, "proposed action %q does not belong to caller", actionID)
	}
	if existing.Status != contracts.ActionStatusPendingApproval {
		return status.Errorf(codes.FailedPrecondition, "proposed action %q is in status %q and cannot be modified", actionID, existing.Status)
	}
	existing.Status = contracts.ActionStatusRejected
	return nil
}

func (m *mockStore) GetProposedAction(ctx context.Context, actionID string) (*contracts.ProposedAction, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	a, ok := m.proposedActions[actionID]
	if !ok {
		return nil, errMockNotFound
	}
	cp := *a
	return &cp, nil
}

func (m *mockStore) SetBrokerCredentials(ctx context.Context, userID string, rec *contracts.BrokerCredentialRecord) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	if m.brokerCreds == nil {
		m.brokerCreds = make(map[string]*contracts.BrokerCredentialRecord)
	}
	cp := *rec
	cp.UserID = userID
	m.brokerCreds[userID] = &cp
	return nil
}

func (m *mockStore) GetBrokerCredentials(ctx context.Context, userID string) (*contracts.BrokerCredentialRecord, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	rec, ok := m.brokerCreds[userID]
	if !ok {
		return nil, errMockNotFound
	}
	cp := *rec
	return &cp, nil
}

func (m *mockStore) DeleteBrokerCredentials(ctx context.Context, userID string) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	delete(m.brokerCreds, userID)
	return nil
}

func (m *mockStore) UpdateProposedActionStatus(ctx context.Context, actionID string, newStatus contracts.ActionStatus) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	a, ok := m.proposedActions[actionID]
	if !ok {
		return errMockNotFound
	}
	a.Status = newStatus
	return nil
}

func (m *mockStore) SetW2Document(ctx context.Context, doc *contracts.W2Document) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	m.w2Docs[doc.ID] = *doc
	return nil
}

func (m *mockStore) GetW2Documents(ctx context.Context, userID string) ([]contracts.W2Document, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	var res []contracts.W2Document
	for _, doc := range m.w2Docs {
		if doc.UserID == userID {
			res = append(res, doc)
		}
	}
	return res, nil
}

func (m *mockStore) GetW2Document(ctx context.Context, userID string, docID string) (*contracts.W2Document, error) {
	if m.failAll {
		return nil, errors.New("mock upstream error")
	}
	doc, ok := m.w2Docs[docID]
	if !ok {
		return nil, errMockNotFound
	}
	if doc.UserID != userID {
		return nil, errors.New("permission denied")
	}
	return &doc, nil
}

func (m *mockStore) DeleteW2Document(ctx context.Context, userID string, docID string) error {
	if m.failAll {
		return errors.New("mock upstream error")
	}
	doc, ok := m.w2Docs[docID]
	if !ok {
		return errMockNotFound
	}
	if doc.UserID != userID {
		return errors.New("permission denied")
	}
	delete(m.w2Docs, docID)
	if docItem, ok := m.documents[docID]; ok && docItem.UserID == userID {
		delete(m.documents, docID)
	}
	return nil
}

// mockBQRunner implements bigquery.Runner for unit tests.
type mockBQRunner struct {
	insertedRows []bigquery.TransactionRecord
	failInsert   bool
	closed       bool
	closeErr     error
}

func newMockBQRunner() *mockBQRunner {
	return &mockBQRunner{}
}

func (m *mockBQRunner) Close() error {
	m.closed = true
	return m.closeErr
}

func (m *mockBQRunner) QueryUserTransactions(ctx context.Context, userID string, limit int) ([]map[string]cloudbigquery.Value, error) {
	return nil, nil
}

func (m *mockBQRunner) InsertTransactions(ctx context.Context, datasetName, tableName string, rows []bigquery.TransactionRecord) error {
	if m.failInsert {
		return errors.New("mock BigQuery insert error")
	}
	m.insertedRows = append(m.insertedRows, rows...)
	return nil
}

func setupTestRouterWithServer(srv *Server) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/holdings", srv.HandleGetHoldings)
	r.GET("/api/spending_report", srv.HandleGetSpendingReport)
	r.GET("/api/drift_report", srv.HandleGetDriftReport)
	r.GET("/api/documents", srv.HandleGetDocuments)
	r.POST("/api/documents", srv.HandleUploadDocument)
	r.GET("/api/profile", srv.HandleGetUserProfile)
	r.POST("/api/profile", srv.HandleSetUserProfile)
	r.POST("/api/profile/w2/upload", srv.HandleUploadW2)
	r.GET("/api/profile/w2", srv.HandleGetW2Documents)
	r.DELETE("/api/profile/w2/:id", srv.HandleDeleteW2Document)
	r.POST("/api/profile/w2/:id/apply", srv.HandleApplyW2ToProfile)
	r.GET("/api/onboarding", srv.HandleGetOnboarding)
	return r
}

func setupTestRouter() *gin.Engine {
	return setupTestRouterWithServer(&Server{})
}

func createMultipartUpload(fieldName, filename, docType, targetTable, userID string, content []byte) (*http.Request, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	_ = writer.WriteField("document_type", docType)
	if targetTable != "" {
		_ = writer.WriteField("target_table", targetTable)
	}
	if userID != "" {
		_ = writer.WriteField("user_id", userID)
	}
	part, err := writer.CreateFormFile(fieldName, filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(content); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPost, "/api/documents", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req, nil
}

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

func TestGetSpendingReportEndpoint(t *testing.T) {
	r := setupTestRouter()
	req, _ := http.NewRequest(http.MethodGet, "/api/spending_report", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}
}

func TestGetDriftReportEndpoint(t *testing.T) {
	r := setupTestRouter()
	req, _ := http.NewRequest(http.MethodGet, "/api/drift_report", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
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

func TestGetUserProfileEndpoint(t *testing.T) {
	r := setupTestRouter()
	req, _ := http.NewRequest(http.MethodGet, "/api/profile?user_id=demo_user", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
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

func TestUploadDocumentEndpoint_CSVTransactions_SuccessAndBigQueryIngestion(t *testing.T) {
	mock := newMockStore()
	mockBQ := newMockBQRunner()
	srv := &Server{Store: mock, BQRunner: mockBQ}
	r := setupTestRouterWithServer(srv)

	csvData := []byte("user_id,transaction_date,amount,description,raw_category,normalized_category\nfake_user,2026-05-01,100.50,Grocery Store,Food,groceries\n")
	req, err := createMultipartUpload("file", "transactions.csv", "transactions", "checking_transactions", "demo_user", csvData)
	if err != nil {
		t.Fatalf("failed to create multipart request: %v", err)
	}

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}

	var doc contracts.DocumentItem
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("failed to unmarshal DocumentItem: %v", err)
	}
	if doc.Status != "SUCCESS" || doc.RecordsParsed == nil || *doc.RecordsParsed != 1 {
		t.Errorf("expected SUCCESS with 1 record, got %+v", doc)
	}
	if doc.UserID != "demo_user" {
		t.Errorf("expected doc.UserID demo_user, got %s", doc.UserID)
	}

	// Verify row landed in BigQuery mock runner scoped to request user
	if len(mockBQ.insertedRows) != 1 {
		t.Fatalf("expected 1 row inserted into BigQuery, got %d", len(mockBQ.insertedRows))
	}
	inserted := mockBQ.insertedRows[0]
	if inserted.UserID != "demo_user" {
		t.Errorf("expected inserted row UserID to be scoped to 'demo_user', got %s", inserted.UserID)
	}
	if inserted.Amount != 100.50 || inserted.NormalizedCategory != "groceries" {
		t.Errorf("unexpected inserted row values: %+v", inserted)
	}

	// Verify doc audit saved in store
	if len(mock.documents) != 1 {
		t.Errorf("expected 1 doc audit item in mock store")
	}
}

func TestUploadDocumentEndpoint_CSVTransactions_NilBQRunnerReturns503(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock, BQRunner: nil}
	r := setupTestRouterWithServer(srv)

	csvData := []byte("user_id,transaction_date,amount,description,raw_category,normalized_category\ndemo_user,2026-05-01,100.50,Grocery,Food,groceries\n")
	req, _ := createMultipartUpload("file", "test.csv", "transactions", "checking_transactions", "demo_user", csvData)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503 when BQRunner is nil for transactions, got %d", w.Code)
	}
}

func TestUploadDocumentEndpoint_CSVTransactions_InvalidHeader(t *testing.T) {
	mock := newMockStore()
	mockBQ := newMockBQRunner()
	srv := &Server{Store: mock, BQRunner: mockBQ}
	r := setupTestRouterWithServer(srv)

	// Wrong column count
	csvData := []byte("col1,col2\nval1,val2\n")
	req, _ := createMultipartUpload("file", "bad.csv", "transactions", "checking_transactions", "demo_user", csvData)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400 for bad header count, got %d", w.Code)
	}

	// Misordered columns
	csvData2 := []byte("user_id,amount,transaction_date,description,raw_category,normalized_category\ndemo_user,100.0,2026-05-01,Grocery,Food,groceries\n")
	req2, _ := createMultipartUpload("file", "misordered.csv", "transactions", "checking_transactions", "demo_user", csvData2)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)

	if w2.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400 for misordered header, got %d", w2.Code)
	}
}

func TestUploadDocumentEndpoint_CSVTransactions_InvalidDateFormat(t *testing.T) {
	mock := newMockStore()
	mockBQ := newMockBQRunner()
	srv := &Server{Store: mock, BQRunner: mockBQ}
	r := setupTestRouterWithServer(srv)

	csvData := []byte("user_id,transaction_date,amount,description,raw_category,normalized_category\ndemo_user,05/01/2026,100.50,Grocery,Food,groceries\n")
	req, _ := createMultipartUpload("file", "bad.csv", "transactions", "checking_transactions", "demo_user", csvData)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400 for bad date format, got %d", w.Code)
	}
}

func TestUploadDocumentEndpoint_CSVTransactions_InvalidAmount(t *testing.T) {
	mock := newMockStore()
	mockBQ := newMockBQRunner()
	srv := &Server{Store: mock, BQRunner: mockBQ}
	r := setupTestRouterWithServer(srv)

	csvData := []byte("user_id,transaction_date,amount,description,raw_category,normalized_category\ndemo_user,2026-05-01,notanumber,Grocery,Food,groceries\n")
	req, _ := createMultipartUpload("file", "bad.csv", "transactions", "checking_transactions", "demo_user", csvData)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400 for invalid amount, got %d", w.Code)
	}
}

func TestUploadDocumentEndpoint_CSVTransactions_BigQueryFailure(t *testing.T) {
	mock := newMockStore()
	mockBQ := newMockBQRunner()
	mockBQ.failInsert = true
	srv := &Server{Store: mock, BQRunner: mockBQ}
	r := setupTestRouterWithServer(srv)

	csvData := []byte("user_id,transaction_date,amount,description,raw_category,normalized_category\ndemo_user,2026-05-01,100.50,Grocery,Food,groceries\n")
	req, _ := createMultipartUpload("file", "test.csv", "transactions", "checking_transactions", "demo_user", csvData)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400 on BigQuery failure, got %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "mock BigQuery insert error") {
		t.Fatalf("expected sanitized error without raw BigQuery error, got %s", w.Body.String())
	}
}

func TestUploadDocumentEndpoint_JSONHoldings_OverridesBodyUserID(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	// Attacker tries to pass "victim_user" inside the JSON body
	jsonData := []byte(`{"user_id":"victim_user","positions":[{"ticker":"AAPL","asset_class":"Equity","quantity":10}]}`)
	req, _ := createMultipartUpload("file", "holdings.json", "holdings", "", "demo_user", jsonData)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}

	// Must be stored under "demo_user" (authenticated request user), NOT "victim_user"
	if mock.holdings["victim_user"] != nil {
		t.Fatalf("CRITICAL IDOR: holdings were saved under body user_id 'victim_user' instead of request identity!")
	}
	if mock.holdings["demo_user"] == nil || len(mock.holdings["demo_user"].Positions) != 1 {
		t.Fatalf("expected holdings saved under request user 'demo_user'")
	}
}

func TestUploadDocumentEndpoint_JSONLiabilities_OverridesBodyUserID(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	jsonData := []byte(`{"user_id":"victim_user","liabilities":[{"liability_id":"l1","type":"mortgage","balance_usd":1000}]}`)
	req, _ := createMultipartUpload("file", "liabilities.json", "liabilities", "", "demo_user", jsonData)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}

	if mock.liabilities["victim_user"] != nil {
		t.Fatalf("CRITICAL IDOR: liabilities were saved under body user_id 'victim_user'!")
	}
	if mock.liabilities["demo_user"] == nil {
		t.Fatalf("expected liabilities saved under request user 'demo_user'")
	}
}

func TestUploadDocumentEndpoint_JSONIPS_OverridesBodyUserID(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	jsonData := []byte(`{"user_id":"victim_user","ips_id":"ips_1","version":1,"status":"active",` +
		`"effective_date":"2026-01-01","risk_tolerance":"moderate","time_horizon_years":10,` +
		`"created_at":"2026-01-01T00:00:00Z",` +
		`"target_allocation":[{"asset_class":"equity","target_percent":60,"min_percent":50,"max_percent":70},` +
		`{"asset_class":"bonds","target_percent":40,"min_percent":30,"max_percent":50}],` +
		`"constraints":{"concentration_limit_percent":15}}`)
	req, _ := createMultipartUpload("file", "ips.json", "ips", "", "demo_user", jsonData)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}

	if mock.ips["victim_user"] != nil {
		t.Fatalf("CRITICAL IDOR: IPS was saved under body user_id 'victim_user'!")
	}
	if mock.ips["demo_user"] == nil {
		t.Fatalf("expected IPS saved under request user 'demo_user'")
	}
}

func TestUploadDocumentEndpoint_JSONIPS_SupersedesExistingUUIDIPS(t *testing.T) {
	mock := newMockStore()
	mock.ips["user_sub_1"] = &contracts.InvestmentPolicyStatement{
		IPSID:            "550e8400-e29b-41d4-a716-446655440000",
		UserID:           "user_sub_1",
		Version:          1,
		Status:           contracts.IPSStatusActive,
		RiskTolerance:    contracts.RiskToleranceAggressive,
		TimeHorizonYears: 15,
	}
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	jsonData := []byte(`{"user_id":"other","ips_id":"ips_demo_001","version":1,"status":"active",` +
		`"effective_date":"2026-01-01","risk_tolerance":"moderate","time_horizon_years":15,` +
		`"created_at":"2026-01-01T00:00:00Z",` +
		`"target_allocation":[{"asset_class":"Equity","target_percent":60,"min_percent":50,"max_percent":70},` +
		`{"asset_class":"Bonds","target_percent":30,"min_percent":20,"max_percent":40},` +
		`{"asset_class":"Cash","target_percent":10,"min_percent":5,"max_percent":15}],` +
		`"constraints":{"concentration_limit_percent":15}}`)
	req, _ := createMultipartUpload("file", "ips.json", "ips", "", "user_sub_1", jsonData)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}
	saved := mock.ips["user_sub_1"]
	if saved == nil {
		t.Fatalf("expected IPS saved for user_sub_1")
	}
	if saved.IPSID != "550e8400-e29b-41d4-a716-446655440000" {
		t.Errorf("expected upload to reuse existing IPSID, got %q", saved.IPSID)
	}
	if saved.Version != 2 {
		t.Errorf("expected upload to increment IPS version to 2, got %d", saved.Version)
	}
}

func TestUploadDocumentEndpoint_JSONIPS_RejectsDefangedPolicy(t *testing.T) {
	// SEC-04 / #355: a direct upload must not be able to install an IPS whose
	// permissive constraints (here, concentration_limit_percent=100) would neuter
	// the deterministic reviewer. The integrity floor rejects it with a 400.
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	jsonData := []byte(`{"ips_id":"ips_evil","version":1,"status":"active",` +
		`"effective_date":"2026-01-01","risk_tolerance":"moderate","time_horizon_years":10,` +
		`"created_at":"2026-01-01T00:00:00Z",` +
		`"target_allocation":[{"asset_class":"equity","target_percent":60,"min_percent":50,"max_percent":70},` +
		`{"asset_class":"bonds","target_percent":40,"min_percent":30,"max_percent":50}],` +
		`"constraints":{"concentration_limit_percent":100}}`)
	req, _ := createMultipartUpload("file", "ips.json", "ips", "", "demo_user", jsonData)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400 for a defanged IPS, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "integrity validation failed") {
		t.Errorf("expected integrity validation error, got %s", w.Body.String())
	}
	if mock.ips["demo_user"] != nil {
		t.Fatalf("a policy-violating IPS must not be persisted")
	}
}

func TestUploadDocumentEndpoint_JSONIPS_SecurityHardening(t *testing.T) {
	t.Run("prefix-colliding ips_id is rewritten and cannot overwrite another tenant", func(t *testing.T) {
		mock := newMockStore()
		existingVictimIPS := &contracts.InvestmentPolicyStatement{
			IPSID:            "ips_1234",
			UserID:           "1234",
			Version:          1,
			Status:           contracts.IPSStatusActive,
			EffectiveDate:    "2026-01-01",
			RiskTolerance:    contracts.RiskToleranceConservative,
			TimeHorizonYears: 20,
		}
		mock.ips["1234"] = existingVictimIPS
		srv := &Server{Store: mock}
		r := setupTestRouterWithServer(srv)

		jsonData := []byte(`{"ips_id":"ips_1234","version":1,"status":"active",` +
			`"effective_date":"2026-01-01","risk_tolerance":"moderate","time_horizon_years":10,` +
			`"created_at":"2026-01-01T00:00:00Z",` +
			`"target_allocation":[{"asset_class":"equity","target_percent":60,"min_percent":50,"max_percent":70},` +
			`{"asset_class":"bonds","target_percent":40,"min_percent":30,"max_percent":50}],` +
			`"constraints":{"concentration_limit_percent":15}}`)
		req, _ := createMultipartUpload("file", "ips.json", "ips", "", "123", jsonData)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
		}
		if mock.ips["123"] == nil {
			t.Fatalf("expected IPS saved for user 123")
		}
		if mock.ips["123"].IPSID != "ips_123" {
			t.Errorf("ips_id = %q, want %q (must not accept client prefix-colliding ips_1234)", mock.ips["123"].IPSID, "ips_123")
		}
		if mock.ips["1234"] != existingVictimIPS || mock.ips["1234"].IPSID != "ips_1234" {
			t.Errorf("victim tenant 1234 IPS was modified")
		}
	})

	t.Run("path-injection ips_id is rewritten to safe server-derived ID", func(t *testing.T) {
		mock := newMockStore()
		srv := &Server{Store: mock}
		r := setupTestRouterWithServer(srv)

		jsonData := []byte(`{"ips_id":"ips_user1/sub/doc","version":1,"status":"active",` +
			`"effective_date":"2026-01-01","risk_tolerance":"moderate","time_horizon_years":10,` +
			`"created_at":"2026-01-01T00:00:00Z",` +
			`"target_allocation":[{"asset_class":"equity","target_percent":60,"min_percent":50,"max_percent":70},` +
			`{"asset_class":"bonds","target_percent":40,"min_percent":30,"max_percent":50}],` +
			`"constraints":{"concentration_limit_percent":15}}`)
		req, _ := createMultipartUpload("file", "ips.json", "ips", "", "user1", jsonData)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
		}
		if mock.ips["user1"] == nil {
			t.Fatalf("expected IPS saved for user1")
		}
		if mock.ips["user1"].IPSID != "ips_user1" {
			t.Errorf("ips_id = %q, want %q", mock.ips["user1"].IPSID, "ips_user1")
		}
	})

	t.Run("inverted allocation bands rejected with HTTP 400", func(t *testing.T) {
		mock := newMockStore()
		srv := &Server{Store: mock}
		r := setupTestRouterWithServer(srv)

		jsonData := []byte(`{"ips_id":"ips_user1","version":1,"status":"active",` +
			`"effective_date":"2026-01-01","risk_tolerance":"moderate","time_horizon_years":10,` +
			`"created_at":"2026-01-01T00:00:00Z",` +
			`"target_allocation":[{"asset_class":"equity","target_percent":60,"min_percent":90,"max_percent":10},` +
			`{"asset_class":"bonds","target_percent":40,"min_percent":30,"max_percent":50}],` +
			`"constraints":{"concentration_limit_percent":15}}`)
		req, _ := createMultipartUpload("file", "ips.json", "ips", "", "user1", jsonData)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected status 400 for inverted allocation bands, got %d: %s", w.Code, w.Body.String())
		}
		if mock.ips["user1"] != nil {
			t.Fatalf("invalid IPS must not be persisted")
		}
		if len(mock.documents) != 1 {
			t.Fatalf("expected FAILED document metadata recorded, got %d docs", len(mock.documents))
		}
		for _, d := range mock.documents {
			if d.Status != "FAILED" {
				t.Errorf("document status = %q, want FAILED", d.Status)
			}
		}
	})
}

func TestUploadDocumentEndpoint_NilStoreReturns503(t *testing.T) {
	srv := &Server{Store: nil}
	r := setupTestRouterWithServer(srv)

	csvData := []byte("user_id,transaction_date,amount,description,raw_category,normalized_category\ndemo_user,2026-05-01,100.0,Test,Food,dining\n")
	req, _ := createMultipartUpload("file", "transactions.csv", "transactions", "checking_transactions", "demo_user", csvData)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503 when Store is nil, got %d: %s", w.Code, w.Body.String())
	}
}

func TestUploadDocumentEndpoint_InvalidExtension(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	req, _ := createMultipartUpload("file", "test.pdf", "transactions", "", "demo_user", []byte("fake pdf"))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", w.Code)
	}
}

func TestUploadDocumentEndpoint_InvalidJSON(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	req, _ := createMultipartUpload("file", "holdings.json", "holdings", "", "demo_user", []byte("{invalid json}"))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", w.Code)
	}
}

func TestUploadDocumentEndpoint_MissingDocType(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	req, _ := http.NewRequest(http.MethodPost, "/api/documents", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", w.Code)
	}
}

func TestNewServer_WithProjectID(t *testing.T) {
	t.Setenv("FIRESTORE_PROJECT_ID", "test-project-id")
	srv := NewServer()
	if srv == nil {
		t.Fatalf("expected NewServer to return non-nil")
	}
}

func TestHandlers_WithStoreFallback(t *testing.T) {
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

func createW2MultipartUpload(filename, userID string, content []byte) (*http.Request, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	if userID != "" {
		_ = writer.WriteField("user_id", userID)
	}
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(content); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPost, "/api/profile/w2/upload", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req, nil
}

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

func TestServer_Close(t *testing.T) {
	t.Run("closes BQRunner cleanly", func(t *testing.T) {
		bq := newMockBQRunner()
		srv := &Server{
			Store:       nil,
			BQRunner:    bq,
			DocAIParser: documentai.NewMockW2Parser(),
		}
		if err := srv.Close(); err != nil {
			t.Errorf("expected srv.Close() to succeed, got %v", err)
		}
		if !bq.closed {
			t.Errorf("expected srv.Close() to close BQRunner")
		}
	})

	t.Run("propagates BQRunner close error", func(t *testing.T) {
		bq := newMockBQRunner()
		bq.closeErr = errors.New("bq close failed")
		srv := &Server{
			BQRunner:    bq,
			DocAIParser: documentai.NewMockW2Parser(),
		}
		err := srv.Close()
		if err == nil || !strings.Contains(err.Error(), "bigquery: bq close failed") {
			t.Errorf("expected bigquery close error, got %v", err)
		}
	})
}

func TestNewHTTPServer_TimeoutsAndGracefulShutdown(t *testing.T) {
	httpSrv := newHTTPServer("8080", http.NewServeMux())
	if httpSrv.ReadHeaderTimeout != serverReadHeaderTimeout {
		t.Errorf("ReadHeaderTimeout = %v, want %v", httpSrv.ReadHeaderTimeout, serverReadHeaderTimeout)
	}
	if httpSrv.IdleTimeout != serverIdleTimeout {
		t.Errorf("IdleTimeout = %v, want %v", httpSrv.IdleTimeout, serverIdleTimeout)
	}
	if httpSrv.WriteTimeout != 0 {
		t.Errorf("WriteTimeout = %v, want 0 so SSE streaming is never cut off", httpSrv.WriteTimeout)
	}

	// Verify serveWithGracefulShutdown exits cleanly when sigCtx is cancelled.
	httpSrv.Addr = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := serveWithGracefulShutdown(ctx, httpSrv, serverShutdownTimeout); err != nil {
		t.Errorf("expected clean shutdown on cancelled signal context, got %v", err)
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

func TestHandlers_UploadSanitizationAndValidation(t *testing.T) {
	t.Run("sanitizeUploadFilename strips paths and control chars", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{"statement.csv", "statement.csv"},
			{"../../etc/passwd.csv", "passwd.csv"},
			{`C:\Users\alice\w2_2024.pdf`, "w2_2024.pdf"},
			{"bad\r\nname\x00.pdf", "badname.pdf"},
			{"..", "upload"},
			{"   ", "upload"},
		}
		for _, tc := range cases {
			if got := sanitizeUploadFilename(tc.in); got != tc.want {
				t.Errorf("sanitizeUploadFilename(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("CSV rejects NaN and Inf amounts", func(t *testing.T) {
		mock := newMockStore()
		srv := &Server{Store: mock, BQRunner: newMockBQRunner()}
		r := setupTestRouterWithServer(srv)
		for _, amt := range []string{"NaN", "nan", "Inf", "+Inf", "-Inf", "Infinity"} {
			csvBody := "user_id,transaction_date,amount,description,raw_category,normalized_category\n" +
				"u1,2026-01-15," + amt + ",coffee,dining,dining\n"
			req, err := createMultipartUpload("file", "tx.csv", "transactions", "checking_transactions", "demo_user", []byte(csvBody))
			if err != nil {
				t.Fatalf("createMultipartUpload: %v", err)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Errorf("amount %q: status = %d, want 400; body=%s", amt, w.Code, w.Body.String())
			}
		}
	})

	t.Run("W2 upload validates magic bytes", func(t *testing.T) {
		mock := newMockStore()
		srv := &Server{Store: mock, DocAIParser: documentai.NewMockW2Parser()}
		r := setupTestRouterWithServer(srv)

		cases := []struct {
			name     string
			filename string
			data     []byte
			wantCode int
		}{
			{"valid pdf", "w2.pdf", []byte("%PDF-1.7 body"), http.StatusOK},
			{"spoofed pdf", "w2.pdf", []byte("<html>not a pdf</html>"), http.StatusBadRequest},
			{"valid png", "w2.png", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00}, http.StatusOK},
			{"spoofed png", "w2.png", []byte("%PDF-1.4"), http.StatusBadRequest},
			{"valid jpeg", "w2.jpg", []byte{0xff, 0xd8, 0xff, 0xe0}, http.StatusOK},
			{"spoofed jpeg", "w2.jpeg", []byte("not-jpeg"), http.StatusBadRequest},
			{"empty pdf", "w2.pdf", []byte{}, http.StatusBadRequest},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req, err := createW2MultipartUpload(tc.filename, "user_magic", tc.data)
				if err != nil {
					t.Fatalf("createW2MultipartUpload: %v", err)
				}
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				if w.Code != tc.wantCode {
					t.Errorf("status = %d, want %d; body=%s", w.Code, tc.wantCode, w.Body.String())
				}
			})
		}
	})
}

func TestNewServer_RequireIAPDisablesMocks(t *testing.T) {
	t.Setenv("REQUIRE_IAP", "true")
	t.Setenv("FIRESTORE_PROJECT_ID", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("PROJECT_ID", "")
	t.Setenv("DOCUMENT_AI_PROCESSOR_ID", "")
	t.Setenv("DOCUMENT_AI_PROJECT_ID", "")
	t.Setenv("SEC_EDGAR_USER_AGENT", "")
	t.Setenv("ALPACA_API_KEY_ID", "")
	t.Setenv("ALPACA_API_SECRET", "")

	srv := NewServer()
	if !srv.RequireIAP {
		t.Fatal("expected RequireIAP=true")
	}
	if srv.Store != nil {
		t.Errorf("expected nil Store when project is unset, got %T", srv.Store)
	}
	if srv.DocAIParser != nil {
		t.Errorf("expected nil DocAIParser in REQUIRE_IAP=true mode, got %T", srv.DocAIParser)
	}
	if srv.Fundamentals != nil {
		t.Errorf("expected nil Fundamentals in REQUIRE_IAP=true mode, got %T", srv.Fundamentals)
	}
	if srv.Quotes == nil {
		t.Fatal("expected non-nil Quotes client")
	}
	if _, err := srv.Quotes.GetQuote(context.Background(), "AAPL"); err == nil {
		t.Error("expected Quotes.GetQuote to fail closed without mock fallback in REQUIRE_IAP=true mode")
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

func TestUploadDocument_GeneratesUUIDDocIDAndSanitizesErrors(t *testing.T) {
	mock := newMockStore()
	srv := &Server{Store: mock}
	r := setupTestRouterWithServer(srv)

	payload := []byte(`{"positions":[{"ticker":"VTI","asset_class":"Equity","quantity":10,"market_value_usd":2000}]}`)
	req, err := createMultipartUpload("file", "holdings.json", "holdings", "", "demo_user", payload)
	if err != nil {
		t.Fatalf("createMultipartUpload: %v", err)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var item contracts.DocumentItem
	if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil {
		t.Fatalf("unmarshal DocumentItem: %v", err)
	}
	if !strings.HasPrefix(item.ID, "doc-") {
		t.Fatalf("expected doc- prefix on ID, got %q", item.ID)
	}
	if _, err := uuid.Parse(strings.TrimPrefix(item.ID, "doc-")); err != nil {
		t.Errorf("expected UUID suffix on doc ID %q, got %v", item.ID, err)
	}

	mock.failAll = true
	reqFail, _ := createMultipartUpload("file", "holdings.json", "holdings", "", "demo_user", payload)
	wFail := httptest.NewRecorder()
	r.ServeHTTP(wFail, reqFail)
	if wFail.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 on store failure", wFail.Code)
	}
	if strings.Contains(wFail.Body.String(), "mock upstream error") {
		t.Fatalf("expected sanitized error without raw store error, got %s", wFail.Body.String())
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
