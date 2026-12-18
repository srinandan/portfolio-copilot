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

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"portfolio-copilot/pkg/bigquery"
	"portfolio-copilot/pkg/brokercrypto"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/finance"
	"portfolio-copilot/pkg/market"
	"portfolio-copilot/pkg/store"
)

// Mode selects which domain tool catalog and authentication posture the MCP server runs.
type Mode string

const (
	// ModeAdvisory exposes the 6 Firestore/market advisory tools.
	ModeAdvisory Mode = "advisory"
	// ModeSpending exposes the 4 BigQuery OBO spending tools (strict 3LO only).
	ModeSpending Mode = "spending"

	// ServerName identifies the advisory MCP server in MCP initialize and health responses.
	ServerName = "portfolio-copilot-advisory-mcp"
	// SpendingServerName identifies the spending MCP server in MCP initialize and health responses.
	SpendingServerName = "portfolio-copilot-spending-mcp"
	// ServerVersion is reported in MCP initialize responses.
	ServerVersion = "0.1.0"
	// ProtocolVersion is the MCP Streamable HTTP protocol version supported.
	ProtocolVersion = "2025-03-26"

	maxRPCBodyBytes = 1 << 20 // 1 MiB request cap
	// MaxAgentRegistrySpecBytes is Agent Registry's 10KB --mcp-server-spec-content limit.
	MaxAgentRegistrySpecBytes = 10 * 1024
)

// ParseMode validates and normalizes an MCP server mode string ("advisory" or "spending").
func ParseMode(raw string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ModeAdvisory):
		return ModeAdvisory, nil
	case string(ModeSpending):
		return ModeSpending, nil
	default:
		return "", fmt.Errorf("unknown MCP mode %q: expected %q or %q", raw, ModeAdvisory, ModeSpending)
	}
}

// SpendingQuerier is the strictly read-only BigQuery OBO interface used in ModeSpending.
type SpendingQuerier interface {
	QueryUserTransactionsOBO(ctx context.Context, userBearerToken, userID, startDate, endDate string, limit int) ([]bigquery.Transaction, bool, error)
	ValidateAndExecuteUserQuery(ctx context.Context, userBearerToken string, req bigquery.UserQueryRequest) (bigquery.UserQueryResult, error)
}

// ReadStore is the strictly read-only subset of store.Store used by the MCP server.
// Keeping this interface read-only guarantees at compile time that no MCP tool can write to Firestore.
type ReadStore interface {
	GetHoldings(ctx context.Context, userID string) (*contracts.HoldingsSnapshot, error)
	GetLiabilities(ctx context.Context, userID string) (*contracts.LiabilitiesSnapshot, error)
	GetActiveIPS(ctx context.Context, userID string) (*contracts.InvestmentPolicyStatement, error)
	GetUserProfile(ctx context.Context, userID string) (*contracts.UserProfile, error)
}

// ToolDefinition describes a single MCP tool in tools/list and Agent Registry tool-spec format.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ToolSpec is the payload returned by tools/list and accepted by
// `gcloud agent-registry services create --mcp-server-spec-type=tool-spec`.
type ToolSpec struct {
	Tools []ToolDefinition `json:"tools"`
}

// BrokerCredentialReader reads a caller's encrypted per-user Alpaca paper credential record.
type BrokerCredentialReader interface {
	GetBrokerCredentials(ctx context.Context, userID string) (*contracts.BrokerCredentialRecord, error)
}

// BrokerCredentialDecrypter decrypts a caller's Cloud KMS-encrypted Alpaca credentials bound to userID.
type BrokerCredentialDecrypter interface {
	Decrypt(ctx context.Context, userID, ciphertextB64 string) (brokercrypto.Credentials, error)
}

// Dependencies holds the read-only data and market providers for the MCP server.
type Dependencies struct {
	Mode                    Mode
	Store                   ReadStore
	BrokerCreds             BrokerCredentialReader
	BrokerDecrypter         BrokerCredentialDecrypter
	SpendingService         SpendingQuerier
	Fundamentals            market.FundamentalsProvider
	Quotes                  market.QuoteProvider
	Now                     func() time.Time
	EnforceOBOAuth          bool
	AllowHeadlessIAMCallers bool
	TokenVerifier           TokenVerifier
	ReviewerScopeSecret     []byte
	AllowedHeadlessSubjects []string
	HeadlessVerifier        HeadlessCallerVerifier
}

// Server serves Portfolio Copilot's read-only domain tools over MCP Streamable HTTP (JSON-RPC 2.0).
type Server struct {
	mode                    Mode
	store                   ReadStore
	brokerCreds             BrokerCredentialReader
	brokerDecrypter         BrokerCredentialDecrypter
	spendingService         SpendingQuerier
	fundamentals            market.FundamentalsProvider
	quotes                  market.QuoteProvider
	quoteCache              *perCallerQuoteCache
	quoteLimiter            *callerRateLimiter
	nowFn                   func() time.Time
	tools                   []ToolDefinition
	enforceOBOAuth          bool
	allowHeadlessIAMCallers bool
	tokenVerifier           TokenVerifier
	reviewerScopeSecret     []byte
	allowedHeadlessSubjects map[string]struct{}
	headlessVerifier        HeadlessCallerVerifier
}

// New constructs a read-only MCP Server.
func New(deps Dependencies) *Server {
	mode := deps.Mode
	if mode == "" {
		mode = ModeAdvisory
	}
	var brokerCreds BrokerCredentialReader
	var brokerDecrypter BrokerCredentialDecrypter
	var fundamentals market.FundamentalsProvider
	var quotes market.QuoteProvider
	if mode == ModeAdvisory {
		brokerCreds = deps.BrokerCreds
		brokerDecrypter = deps.BrokerDecrypter
		fundamentals = deps.Fundamentals
		if fundamentals == nil && !deps.EnforceOBOAuth {
			fundamentals = market.NewMockFundamentalsProvider(nil)
		}
		quotes = deps.Quotes
		if quotes == nil {
			quotes = market.NewAlpacaQuoteClient(market.AlpacaQuoteConfig{AllowMockFallback: !deps.EnforceOBOAuth})
		}
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	enforceOBO := deps.EnforceOBOAuth
	allowHeadless := deps.AllowHeadlessIAMCallers
	if mode == ModeSpending {
		// Fail closed: ModeSpending strictly requires verified 3LO bearer tokens
		// and never accepts headless IAM or reviewer scope-token callers.
		enforceOBO = true
		allowHeadless = false
	}
	verifier := deps.TokenVerifier
	if enforceOBO && verifier == nil {
		if mode == ModeSpending {
			verifier = NewGoogleTokenInfoVerifier(TokenInfoVerifierConfig{
				RequiredScopes: DefaultRequiredSpendingOBOScopes(),
			})
		} else {
			verifier = NewGoogleUserInfoVerifier(nil)
		}
	}
	var allowedSubjects map[string]struct{}
	var headlessVerifier HeadlessCallerVerifier
	var scopeSecret []byte
	if mode == ModeAdvisory {
		allowedSubjects = make(map[string]struct{}, len(deps.AllowedHeadlessSubjects))
		for _, s := range deps.AllowedHeadlessSubjects {
			if norm := strings.ToLower(strings.TrimSpace(s)); norm != "" {
				allowedSubjects[norm] = struct{}{}
			}
		}
		headlessVerifier = deps.HeadlessVerifier
		if len(allowedSubjects) > 0 && headlessVerifier == nil {
			headlessVerifier = NewGoogleOIDCVerifier("")
		}
		if len(deps.ReviewerScopeSecret) > 0 {
			scopeSecret = append([]byte(nil), deps.ReviewerScopeSecret...)
		}
	}
	return &Server{
		mode:                    mode,
		store:                   deps.Store,
		brokerCreds:             brokerCreds,
		brokerDecrypter:         brokerDecrypter,
		spendingService:         deps.SpendingService,
		fundamentals:            fundamentals,
		quotes:                  quotes,
		quoteCache:              newPerCallerQuoteCache(defaultQuoteCacheTTL, defaultQuoteCacheMaxSize),
		quoteLimiter:            newCallerRateLimiter(defaultQuoteRateLimit, defaultQuoteRateWindow, defaultQuoteRateMaxCallers),
		nowFn:                   nowFn,
		tools:                   buildToolDefinitions(mode),
		enforceOBOAuth:          enforceOBO,
		allowHeadlessIAMCallers: allowHeadless,
		tokenVerifier:           verifier,
		reviewerScopeSecret:     scopeSecret,
		allowedHeadlessSubjects: allowedSubjects,
		headlessVerifier:        headlessVerifier,
	}
}

func (s *Server) serverName() string {
	if s.mode == ModeSpending {
		return SpendingServerName
	}
	return ServerName
}

// ToolSpec returns the server's tool catalog matching the MCP tools/list response shape.
func (s *Server) ToolSpec() ToolSpec {
	out := make([]ToolDefinition, len(s.tools))
	copy(out, s.tools)
	return ToolSpec{Tools: out}
}

// Handler returns the HTTP handler exposing POST /mcp and GET /health with OTel tracing.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("POST /mcp", s.handleRPC)
	return otelhttp.NewHandler(mux, s.serverName())
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":    "ok",
		"service":   s.serverName(),
		"mode":      string(s.mode),
		"version":   ServerVersion,
		"read_only": true,
		"tools":     len(s.tools),
	})
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolCallResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	var req rpcRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRPCBodyBytes)).Decode(&req); err != nil {
		writeRPC(w, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "invalid JSON request"}})
		return
	}

	// JSON-RPC notifications (no id) such as notifications/initialized require no body.
	if strings.HasPrefix(req.Method, "notifications/") && req.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	ctx := r.Context()
	if (s.enforceOBOAuth || s.mode == ModeSpending) && req.Method == "tools/call" {
		token := extractBearerToken(r)
		if token != "" {
			if s.tokenVerifier == nil {
				writeUnauthorizedRPC(w, req.ID, "unauthorized: bearer token verifier is not configured")
				return
			}
			principal, err := s.tokenVerifier.VerifyAccessToken(ctx, token)
			if err != nil {
				slog.WarnContext(ctx, "MCP 3LO OBO token verification failed", "error", err)
				writeUnauthorizedRPC(w, req.ID, "unauthorized: invalid 3LO bearer token")
				return
			}
			ctx = withCallerPrincipal(ctx, principal)
			if s.mode == ModeSpending {
				ctx = withCallerAccessToken(ctx, token)
			}
		} else if !s.allowHeadlessIAMCallers || s.mode == ModeSpending {
			writeUnauthorizedRPC(w, req.ID, "unauthorized: bearer token required")
			return
		} else {
			if len(s.allowedHeadlessSubjects) > 0 {
				callerToken := extractServerlessBearerToken(r)
				if callerToken == "" {
					writeUnauthorizedRPC(w, req.ID, "unauthorized: headless caller identity token required")
					return
				}
				subject, err := s.headlessVerifier.VerifyCallerIDToken(ctx, callerToken)
				if err != nil {
					slog.WarnContext(ctx, "headless caller OIDC verification failed", "error", err)
					writeUnauthorizedRPC(w, req.ID, "unauthorized: invalid headless caller identity token")
					return
				}
				if _, ok := s.allowedHeadlessSubjects[strings.ToLower(strings.TrimSpace(subject))]; !ok {
					slog.WarnContext(ctx, "headless caller not allowlisted", "subject", subject)
					writeForbiddenRPC(w, req.ID, "forbidden: headless caller identity is not permitted")
					return
				}
			}
			if len(s.reviewerScopeSecret) == 0 {
				slog.ErrorContext(ctx, "headless MCP call rejected: REVIEWER_SCOPE_HMAC_KEY is not configured")
				writeUnauthorizedRPC(w, req.ID, "unauthorized: headless reviewer scope verification is not configured")
				return
			}
			scopeTok := strings.TrimSpace(r.Header.Get(ReviewerScopeTokenHeader))
			principal, claims, err := VerifyScopeToken(s.reviewerScopeSecret, scopeTok, s.nowFn())
			if err != nil {
				slog.WarnContext(ctx, "headless reviewer scope token verification failed", "error", err)
				writeUnauthorizedRPC(w, req.ID, "unauthorized: valid reviewer scope_token required")
				return
			}
			ctx = withCallerPrincipal(ctx, principal)
			ctx = withScopeClaims(ctx, claims)
		}
	}

	resp := s.dispatch(ctx, req)
	if resp.Error != nil && resp.Error.Code == -32003 {
		writeForbiddenRPC(w, resp.ID, resp.Error.Message)
		return
	}
	writeRPC(w, resp)
}

func writeUnauthorizedRPC(w http.ResponseWriter, id any, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: -32001, Message: msg},
	})
}

func writeForbiddenRPC(w http.ResponseWriter, id any, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: -32003, Message: msg},
	})
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		slog.Error("failed to encode MCP RPC response", "error", err)
	}
}

func (s *Server) dispatch(ctx context.Context, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": s.serverName(), "version": ServerVersion},
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: s.ToolSpec()}
	case "tools/call":
		var params toolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid tools/call params"}}
		}
		if claims, ok := scopeClaimsFromContext(ctx); ok && !claims.AllowsTool(params.Name) {
			slog.WarnContext(ctx, "headless reviewer scope token denied tool call", "tool", params.Name, "action_id", claims.ActionID)
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32003, Message: fmt.Sprintf("forbidden: scope_token does not permit tool %q", params.Name)},
			}
		}
		res := s.callTool(ctx, params.Name, params.Arguments)
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res}
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method %q not found", req.Method)},
		}
	}
}

func okJSONResult(v any) toolCallResult {
	b, err := json.Marshal(v)
	if err != nil {
		return errToolResult(fmt.Errorf("marshal tool result: %w", err))
	}
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: string(b)}},
	}
}

func errToolResult(err error) toolCallResult {
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: err.Error()}},
		IsError: true,
	}
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) toolCallResult {
	if s.mode == ModeSpending {
		return s.callSpendingTool(ctx, name, rawArgs)
	}
	switch name {
	case "get_portfolio_snapshot":
		return s.toolGetPortfolioSnapshot(ctx, rawArgs)
	case "calculate_portfolio_drift":
		return s.toolCalculatePortfolioDrift(ctx, rawArgs)
	case "draft_rebalance_action":
		return s.toolDraftRebalanceAction(ctx, rawArgs)
	case "analyze_equity":
		return s.toolAnalyzeEquity(ctx, rawArgs)
	case "assess_suitability":
		return s.toolAssessSuitability(ctx, rawArgs)
	case "evaluate_ips_rules":
		return s.toolEvaluateIPSRules(ctx, rawArgs)
	default:
		return errToolResult(fmt.Errorf("unknown tool %q", name))
	}
}

func resolveToolUserID(ctx context.Context, raw string) (string, error) {
	requested := strings.TrimSpace(raw)
	if principal, ok := callerPrincipalFromContext(ctx); ok {
		if requested != "" && requested != principal.Sub {
			return "", fmt.Errorf("access denied: requested user_id %q does not match authenticated caller", requested)
		}
		return principal.Sub, nil
	}
	return parseUserID(raw)
}

func parseUserID(raw string) (string, error) {
	uid := strings.TrimSpace(raw)
	if uid == "" {
		uid = "demo_user"
	}
	if err := store.ValidateUserID(uid); err != nil {
		return "", err
	}
	return uid, nil
}

func (s *Server) requireStore() error {
	if s.store == nil {
		return fmt.Errorf("read-only Firestore store is not configured")
	}
	return nil
}

func (s *Server) loadIPSAndHoldings(ctx context.Context, userID string) (*contracts.InvestmentPolicyStatement, *contracts.HoldingsSnapshot, error) {
	if err := s.requireStore(); err != nil {
		return nil, nil, err
	}
	ips, err := s.store.GetActiveIPS(ctx, userID)
	if err != nil {
		if store.IsNotFound(err) {
			return nil, nil, fmt.Errorf("no active IPS found for user %s", userID)
		}
		return nil, nil, fmt.Errorf("load active IPS: %w", err)
	}
	holdings, err := s.store.GetHoldings(ctx, userID)
	if err != nil {
		if store.IsNotFound(err) {
			return nil, nil, fmt.Errorf("no holdings found for user %s", userID)
		}
		return nil, nil, fmt.Errorf("load holdings: %w", err)
	}
	return ips, holdings, nil
}

func (s *Server) toolGetPortfolioSnapshot(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args struct {
		UserID string `json:"user_id"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errToolResult(fmt.Errorf("invalid arguments: %w", err))
		}
	}
	uid, err := resolveToolUserID(ctx, args.UserID)
	if err != nil {
		return errToolResult(err)
	}
	if err := s.requireStore(); err != nil {
		return errToolResult(err)
	}

	out := map[string]any{"user_id": uid}
	if ips, err := s.store.GetActiveIPS(ctx, uid); err == nil {
		out["active_ips"] = ips
	} else if !store.IsNotFound(err) {
		return errToolResult(fmt.Errorf("load active IPS: %w", err))
	}
	if holdings, err := s.store.GetHoldings(ctx, uid); err == nil {
		out["holdings"] = holdings
	} else if !store.IsNotFound(err) {
		return errToolResult(fmt.Errorf("load holdings: %w", err))
	}
	if liabs, err := s.store.GetLiabilities(ctx, uid); err == nil {
		out["liabilities"] = liabs
	} else if !store.IsNotFound(err) {
		return errToolResult(fmt.Errorf("load liabilities: %w", err))
	}
	if profile, err := s.store.GetUserProfile(ctx, uid); err == nil {
		out["profile"] = profile
	} else if !store.IsNotFound(err) {
		return errToolResult(fmt.Errorf("load profile: %w", err))
	}
	return okJSONResult(out)
}

func (s *Server) toolCalculatePortfolioDrift(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args struct {
		UserID string `json:"user_id"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errToolResult(fmt.Errorf("invalid arguments: %w", err))
		}
	}
	uid, err := resolveToolUserID(ctx, args.UserID)
	if err != nil {
		return errToolResult(err)
	}
	ips, holdings, err := s.loadIPSAndHoldings(ctx, uid)
	if err != nil {
		return errToolResult(err)
	}
	return okJSONResult(finance.CalculateDrift(holdings, ips))
}

func (s *Server) toolDraftRebalanceAction(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args struct {
		UserID    string  `json:"user_id"`
		SessionID string  `json:"session_id"`
		Ticker    string  `json:"ticker"`
		Side      string  `json:"side"`
		Quantity  float64 `json:"quantity"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return errToolResult(fmt.Errorf("invalid arguments: %w", err))
		}
	}
	uid, err := resolveToolUserID(ctx, args.UserID)
	if err != nil {
		return errToolResult(err)
	}
	ips, holdings, err := s.loadIPSAndHoldings(ctx, uid)
	if err != nil {
		return errToolResult(err)
	}

	drift := finance.CalculateDrift(holdings, ips)
	var requested *finance.RequestedTrade
	if strings.TrimSpace(args.Ticker) != "" {
		requested = &finance.RequestedTrade{
			Ticker:   strings.ToUpper(strings.TrimSpace(args.Ticker)),
			Side:     contracts.ActionSide(strings.ToLower(strings.TrimSpace(args.Side))),
			Quantity: args.Quantity,
		}
	}

	var quoteErr error
	quoteFn := func(sym string) float64 {
		p, qErr := s.fetchQuoteForCaller(ctx, sym)
		if qErr != nil {
			quoteErr = qErr
			return 0
		}
		if p <= 0 {
			quoteErr = fmt.Errorf("quote provider returned non-positive price (%g) for %s", p, sym)
			return 0
		}
		return p
	}

	draft, err := finance.CalculateDraftAction(&drift, requested, holdings, ips, quoteFn, finance.MockSector)
	if err != nil {
		if quoteErr != nil {
			return errToolResult(quoteErr)
		}
		return errToolResult(err)
	}
	if draft == nil {
		return okJSONResult(map[string]any{
			"action_warranted": false,
			"drift_report":     drift,
		})
	}

	sessionID := strings.TrimSpace(args.SessionID)
	if sessionID == "" {
		sessionID = "mcp-draft"
	}
	price := draft.EstimatedPriceUSD
	val := draft.EstimatedValueUSD
	proposed := contracts.ProposedAction{
		ActionID:          uuid.NewString(),
		SessionID:         sessionID,
		Type:              contracts.ActionTypeTrade,
		Ticker:            draft.Ticker,
		Side:              draft.Side,
		Quantity:          draft.Quantity,
		OrderType:         draft.OrderType,
		EstimatedPriceUSD: &price,
		EstimatedValueUSD: &val,
		Rationale:         draft.Rationale,
		IPSVersionReferenced: contracts.IPSVersionRef{
			IPSID:   ips.IPSID,
			Version: ips.Version,
		},
		ProposedBySkillVersion: contracts.SkillVersionRef{
			SkillName:    "action-drafting",
			SkillVersion: ServerVersion,
		},
		Status:    contracts.ActionStatusDrafted,
		CreatedAt: s.nowFn(),
	}
	return okJSONResult(map[string]any{
		"action_warranted": true,
		"proposed_action":  proposed,
	})
}

// fetchQuoteForCaller retrieves a quote using the authenticated caller's stored,
// Cloud KMS-encrypted Alpaca paper key when available so each user uses their own
// Alpaca rate-limit quota, falling back to s.quotes.GetQuote otherwise.
// It validates ticker before reading Firestore/KMS, trusts only the verified
// interactive 3LO caller principal on ctx (never unverified tool args or headless
// reviewer scope tokens), and returns caller-safe error messages.
func (s *Server) fetchQuoteForCaller(ctx context.Context, ticker string) (float64, error) {
	if s.quotes == nil {
		return 0, fmt.Errorf("quote provider is not configured")
	}
	symbol, err := market.ValidateQuoteTicker(ticker)
	if err != nil {
		return 0, err
	}
	principal, hasPrincipal := callerPrincipalFromContext(ctx)
	var callerHash string
	if hasPrincipal {
		callerHash = shortSHA256(principal.Sub)
	}
	_, isHeadless := scopeClaimsFromContext(ctx)
	now := s.nowFn()
	if hasPrincipal && !isHeadless && s.brokerCreds != nil && s.brokerDecrypter != nil {
		if cqp, ok := s.quotes.(market.CredentialedQuoteProvider); ok {
			cacheKey := quoteCacheKey(principal.Sub, symbol)
			if price, hit := s.quoteCache.Get(cacheKey, now); hit {
				return price, nil
			}
			if !s.quoteLimiter.Allow(principal.Sub, now) {
				slog.WarnContext(ctx, "caller quote lookup rate limit exceeded", "caller_hash", callerHash, "ticker", symbol)
				return 0, fmt.Errorf("live market quote rate limit exceeded; please retry shortly")
			}
			rec, err := s.brokerCreds.GetBrokerCredentials(ctx, principal.Sub)
			if err != nil && !store.IsNotFound(err) {
				slog.WarnContext(ctx, "failed to load caller Alpaca credentials", "caller_hash", callerHash, "error", err)
				return 0, fmt.Errorf("failed to load stored Alpaca paper credentials")
			}
			if err == nil && rec != nil && strings.TrimSpace(rec.EncryptedPayload) != "" {
				creds, decErr := s.brokerDecrypter.Decrypt(ctx, principal.Sub, rec.EncryptedPayload)
				if decErr != nil {
					slog.WarnContext(ctx, "failed to decrypt caller Alpaca credentials", "caller_hash", callerHash, "error", decErr)
					return 0, fmt.Errorf("stored Alpaca paper credentials could not be decrypted; please reconnect your key in Profile (/profile?tab=brokerage)")
				}
				price, qErr := cqp.GetQuoteWithCredentials(ctx, symbol, creds.APIKeyID, creds.APISecret)
				if qErr != nil {
					return 0, sanitizeQuoteError(ctx, callerHash, symbol, qErr)
				}
				s.quoteCache.Set(cacheKey, price, now)
				return price, nil
			}
		}
	}
	price, qErr := s.quotes.GetQuote(ctx, symbol)
	if qErr != nil {
		return 0, sanitizeQuoteError(ctx, callerHash, symbol, qErr)
	}
	return price, nil
}

func (s *Server) computeAssessment(ctx context.Context, rawTicker string) (*contracts.EquityAssessment, error) {
	ticker, err := market.ValidateQuoteTicker(rawTicker)
	if err != nil {
		return nil, err
	}
	if s.fundamentals == nil {
		return nil, fmt.Errorf("equity fundamentals provider is not configured")
	}
	snap, err := s.fundamentals.GetFundamentals(ctx, ticker)
	if err != nil {
		return nil, fmt.Errorf("retrieve fundamentals for %s: %w", ticker, err)
	}
	if snap.LatestPriceUSD == nil && s.quotes != nil {
		price, qErr := s.fetchQuoteForCaller(ctx, ticker)
		if qErr != nil {
			slog.WarnContext(ctx, "live quote unavailable; valuation price omitted", "ticker", ticker, "error", qErr)
		} else if price > 0 {
			cp := *snap
			cp.LatestPriceUSD = &price
			snap = &cp
		}
	}
	assessment := finance.AssessEquity(snap, finance.DefaultAssumptions())
	return &assessment, nil
}

func (s *Server) toolAnalyzeEquity(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args struct {
		Ticker string `json:"ticker"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errToolResult(fmt.Errorf("invalid arguments: %w", err))
	}
	assessment, err := s.computeAssessment(ctx, args.Ticker)
	if err != nil {
		return errToolResult(err)
	}
	return okJSONResult(assessment)
}

func (s *Server) toolAssessSuitability(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args struct {
		Ticker string `json:"ticker"`
		UserID string `json:"user_id"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errToolResult(fmt.Errorf("invalid arguments: %w", err))
	}
	uid, err := resolveToolUserID(ctx, args.UserID)
	if err != nil {
		return errToolResult(err)
	}
	assessment, err := s.computeAssessment(ctx, args.Ticker)
	if err != nil {
		return errToolResult(err)
	}
	ips, holdings, err := s.loadIPSAndHoldings(ctx, uid)
	if err != nil {
		return errToolResult(err)
	}
	drift := finance.CalculateDrift(holdings, ips)
	rec := finance.Recommend(assessment, ips, holdings, &drift)
	return okJSONResult(map[string]any{
		"ticker":         assessment.Ticker,
		"assessment":     assessment,
		"recommendation": rec,
	})
}

func (s *Server) toolEvaluateIPSRules(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args struct {
		UserID            string  `json:"user_id"`
		ActionID          string  `json:"action_id"`
		Ticker            string  `json:"ticker"`
		Side              string  `json:"side"`
		Quantity          float64 `json:"quantity"`
		EstimatedValueUSD float64 `json:"estimated_value_usd"`
		IPSID             string  `json:"ips_id"`
		IPSVersion        int     `json:"ips_version"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errToolResult(fmt.Errorf("invalid arguments: %w", err))
	}
	uid, err := resolveToolUserID(ctx, args.UserID)
	if err != nil {
		return errToolResult(err)
	}
	ticker := strings.ToUpper(strings.TrimSpace(args.Ticker))
	if ticker == "" {
		return errToolResult(fmt.Errorf("ticker is required"))
	}
	side := contracts.ActionSide(strings.ToLower(strings.TrimSpace(args.Side)))
	if side != contracts.ActionSideBuy && side != contracts.ActionSideSell {
		return errToolResult(fmt.Errorf("side must be 'buy' or 'sell'"))
	}
	ips, holdings, err := s.loadIPSAndHoldings(ctx, uid)
	if err != nil {
		return errToolResult(err)
	}

	ipsID := args.IPSID
	ipsVer := args.IPSVersion
	if ipsID == "" {
		ipsID = ips.IPSID
	}
	if ipsVer == 0 {
		ipsVer = ips.Version
	}
	estVal := args.EstimatedValueUSD
	action := &contracts.ProposedAction{
		ActionID:          args.ActionID,
		Type:              contracts.ActionTypeTrade,
		Ticker:            ticker,
		Side:              side,
		Quantity:          args.Quantity,
		OrderType:         contracts.OrderTypeMarket,
		EstimatedValueUSD: &estVal,
		IPSVersionReferenced: contracts.IPSVersionRef{
			IPSID:   ipsID,
			Version: ipsVer,
		},
	}

	inp := finance.ReviewInput{Action: action, IPS: ips, Holdings: holdings}
	results := finance.CheckAllRules(inp)
	overallPass := true
	for _, r := range results {
		if !r.Passed {
			overallPass = false
			break
		}
	}
	requiresApproval := finance.ComputeRequiresHumanApproval(inp, overallPass)

	return okJSONResult(map[string]any{
		"overall_pass":            overallPass,
		"requires_human_approval": requiresApproval,
		"ips_version_checked":     contracts.IPSVersionRef{IPSID: ips.IPSID, Version: ips.Version},
		"rule_results":            results,
	})
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
func numProp(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}
func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func objSchema(props map[string]any, req []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(req) > 0 {
		s["required"] = req
	}
	return s
}

// buildToolDefinitions constructs flat, compact JSON Schemas (no $defs/$ref)
// keeping the total ToolSpec well under Agent Registry's 10KB limit.
func buildToolDefinitions(mode Mode) []ToolDefinition {
	if mode == ModeSpending {
		return buildSpendingToolDefinitions()
	}

	return []ToolDefinition{
		{
			Name:        "get_portfolio_snapshot",
			Description: "Read active IPS, holdings, liabilities, and user profile from Firestore (read-only).",
			InputSchema: objSchema(map[string]any{
				"user_id": strProp("User identifier (default: demo_user)."),
			}, nil),
		},
		{
			Name:        "calculate_portfolio_drift",
			Description: "Compute deterministic asset-class drift against active IPS target bands.",
			InputSchema: objSchema(map[string]any{
				"user_id": strProp("User identifier (default: demo_user)."),
			}, nil),
		},
		{
			Name:        "draft_rebalance_action",
			Description: "Draft a compliant ProposedAction (status: drafted; never executes trades) from drift or a requested trade.",
			InputSchema: objSchema(map[string]any{
				"user_id":    strProp("User identifier (default: demo_user)."),
				"session_id": strProp("Caller session ID for provenance."),
				"ticker":     strProp("Optional ticker for a direct trade request."),
				"side":       strProp("Optional trade side ('buy' or 'sell') when ticker is set."),
				"quantity":   numProp("Optional share quantity when ticker is set."),
			}, nil),
		},
		{
			Name:        "analyze_equity",
			Description: "Compute standalone DCF intrinsic value, quality metrics, and multiples for a single equity.",
			InputSchema: objSchema(map[string]any{
				"ticker": strProp("Stock ticker symbol, e.g. AAPL."),
			}, []string{"ticker"}),
		},
		{
			Name:        "assess_suitability",
			Description: "Combine equity valuation with the user's active IPS, holdings, and drift into an advisory recommendation.",
			InputSchema: objSchema(map[string]any{
				"ticker":  strProp("Stock ticker symbol, e.g. AAPL."),
				"user_id": strProp("User identifier (default: demo_user)."),
			}, []string{"ticker"}),
		},
		{
			Name:        "evaluate_ips_rules",
			Description: "Deterministically check all 5 IPS compliance rules and human-approval thresholds on a proposed trade.",
			InputSchema: objSchema(map[string]any{
				"user_id":             strProp("User identifier (default: demo_user)."),
				"action_id":           strProp("ProposedAction ID."),
				"ticker":              strProp("Stock ticker symbol."),
				"side":                strProp("Trade side ('buy' or 'sell')."),
				"quantity":            numProp("Share quantity."),
				"estimated_value_usd": numProp("Estimated notional USD value."),
				"ips_id":              strProp("Referenced IPS ID (defaults to active IPS)."),
				"ips_version":         intProp("Referenced IPS version (defaults to active IPS)."),
			}, []string{"ticker", "side", "estimated_value_usd"}),
		},
	}
}
