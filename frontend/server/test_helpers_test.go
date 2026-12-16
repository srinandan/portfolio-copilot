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
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	cloudbigquery "cloud.google.com/go/bigquery"
	"github.com/gin-gonic/gin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"portfolio-copilot/pkg/alpaca"
	"portfolio-copilot/pkg/bigquery"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/market"
	"portfolio-copilot/pkg/store"
)

var errMockNotFound = status.Error(codes.NotFound, "not found")

var _ store.Store = (*mockStore)(nil)
var _ bigquery.Runner = (*mockBQRunner)(nil)
var _ market.QuoteProvider = (*staticQuoteProvider)(nil)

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

type staticQuoteProvider struct {
	prices map[string]float64
	err    error
}

func (f *staticQuoteProvider) GetQuote(_ context.Context, ticker string) (float64, error) {
	if f.err != nil {
		return 0, f.err
	}
	if p, ok := f.prices[strings.ToUpper(strings.TrimSpace(ticker))]; ok {
		return p, nil
	}
	return 100.0, nil
}

func defaultTestQuotes() market.QuoteProvider {
	return &staticQuoteProvider{
		prices: map[string]float64{
			"BND":  72.0,
			"VTI":  275.0,
			"AAPL": 200.0,
			"NVDA": 130.0,
			"GME":  25.0,
		},
	}
}

type fakeAlpacaExecutor struct {
	calls       []*contracts.ProposedAction
	creds       []alpaca.Credentials
	res         *alpaca.ExecutionResult
	err         error
	verifyAcct  *alpaca.AccountInfo
	verifyErr   error
	verifyCalls []alpaca.Credentials
}

func (f *fakeAlpacaExecutor) SubmitOrder(ctx context.Context, action *contracts.ProposedAction) (*alpaca.ExecutionResult, error) {
	return f.SubmitOrderWithCredentials(ctx, action, alpaca.Credentials{})
}

func (f *fakeAlpacaExecutor) SubmitOrderWithCredentials(ctx context.Context, action *contracts.ProposedAction, creds alpaca.Credentials) (*alpaca.ExecutionResult, error) {
	cp := *action
	f.calls = append(f.calls, &cp)
	f.creds = append(f.creds, creds)
	if f.err != nil {
		return nil, f.err
	}
	if f.res != nil {
		return f.res, nil
	}
	return &alpaca.ExecutionResult{
		BrokerOrderID: "alpaca-ord-999",
		SubmittedAt:   time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC),
		ClientOrderID: action.ActionID,
		RawStatus:     "accepted",
	}, nil
}

func (f *fakeAlpacaExecutor) VerifyCredentials(ctx context.Context, creds alpaca.Credentials) (*alpaca.AccountInfo, error) {
	f.verifyCalls = append(f.verifyCalls, creds)
	if f.verifyErr != nil {
		return nil, f.verifyErr
	}
	if f.verifyAcct != nil {
		return f.verifyAcct, nil
	}
	return &alpaca.AccountInfo{
		ID:            "acct-paper-1",
		AccountNumber: "PA3X9999",
		Status:        "ACTIVE",
		Currency:      "USD",
	}, nil
}

func seedUserBrokerCreds(ms *mockStore, userID, keyID, secret string) {
	enc, err := newTestBrokerCipher().Encrypt(context.Background(), userID, alpaca.Credentials{
		APIKeyID:  keyID,
		APISecret: secret,
	})
	if err != nil {
		panic(err)
	}
	ms.brokerCreds[userID] = &contracts.BrokerCredentialRecord{
		UserID:           userID,
		Provider:         contracts.BrokerProviderAlpacaPaper,
		EncryptedPayload: enc,
		KeyHint:          alpaca.MaskAPIKeyID(keyID),
		AccountNumber:    "PA3X9999",
		AccountStatus:    "ACTIVE",
		UpdatedAt:        time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC),
	}
}

func seedComplianceStore(ms *mockStore) {
	price := 72.0
	val := 3600.0
	cash := 15000.0
	ms.ips["demo_user"] = &contracts.InvestmentPolicyStatement{
		IPSID:            "ips_demo_001",
		UserID:           "demo_user",
		Version:          1,
		Status:           contracts.IPSStatusActive,
		EffectiveDate:    "2026-01-01",
		RiskTolerance:    contracts.RiskToleranceModerate,
		TimeHorizonYears: 15,
		TargetAllocation: []contracts.AllocationBand{
			{AssetClass: "Equity", TargetPercent: 60, MinPercent: 50, MaxPercent: 65},
			{AssetClass: "Bonds", TargetPercent: 30, MinPercent: 25, MaxPercent: 35},
			{AssetClass: "Cash", TargetPercent: 10, MinPercent: 5, MaxPercent: 15},
		},
		Constraints: contracts.Constraints{
			ExcludedTickers:           []string{"GME"},
			ConcentrationLimitPercent: 25,
		},
	}
	ms.holdings["demo_user"] = &contracts.HoldingsSnapshot{
		UserID: "demo_user",
		Positions: []contracts.Position{
			{Ticker: "VTI", AssetClass: "Equity", Quantity: 200, MarketValueUSD: 67500},
			{Ticker: "BND", AssetClass: "Bonds", Quantity: 243, MarketValueUSD: 17500},
		},
		CashUSD: &cash,
	}
	reviewPass := true
	verdictID := "verdict-seed-1"
	ms.proposedActions["act_1"] = &contracts.ProposedAction{
		ActionID:             "act_1",
		UserID:               "demo_user",
		SessionID:            "sess-1",
		Type:                 contracts.ActionTypeTrade,
		Status:               contracts.ActionStatusPendingApproval,
		ReviewOverallPass:    &reviewPass,
		ReviewerVerdictID:    &verdictID,
		Ticker:               "BND",
		Side:                 contracts.ActionSideBuy,
		Quantity:             50,
		OrderType:            contracts.OrderTypeMarket,
		EstimatedPriceUSD:    &price,
		EstimatedValueUSD:    &val,
		Rationale:            "Rebalance bonds into band",
		IPSVersionReferenced: contracts.IPSVersionRef{IPSID: "ips_demo_001", Version: 1},
		ProposedBySkillVersion: contracts.SkillVersionRef{
			SkillName:    "action-drafting",
			SkillVersion: "0.1.0",
		},
		CreatedAt: time.Now().UTC(),
	}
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

func newTestResumeRouter(srv *Server) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/plan/resume", func(c *gin.Context) {
		var req PlanRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		srv.HandlePlanResumeA2A(c, req)
	})
	return r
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
