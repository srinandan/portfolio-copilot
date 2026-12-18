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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/api/idtoken"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/finance"
	"portfolio-copilot/pkg/market"
)

// PlanRequest is the JSON body the Vue SPA POSTs to /api/plan and /api/plan/resume.
// user_id + message start a turn; resume adds session_id + invocation_id + interrupt_id + payload.
type PlanRequest struct {
	UserID       string            `json:"user_id"`
	Message      string            `json:"message,omitempty"`
	SessionID    string            `json:"session_id,omitempty"`
	InvocationID string            `json:"invocation_id,omitempty"`
	InterruptID  string            `json:"interrupt_id,omitempty"`
	Payload      json.RawMessage   `json:"payload,omitempty"`
	TraceContext map[string]string `json:"trace_context,omitempty"`
	// DisplayName is populated server-side from UserProfile / IAP identity so
	// the agent addresses the user naturally without echoing internal user_id.
	DisplayName string `json:"-"`
	// Scope is populated server-side (e.g. "web:<userID>") for per-user A2A
	// session and memory scoping; it is never accepted from client JSON.
	Scope string `json:"-"`
}

func logAndWriteSSEError(ctx *gin.Context, msg string, kv ...any) {
	slog.ErrorContext(ctx.Request.Context(), msg, kv...)
	writeSSEError(ctx, msg)
}

func writeSSEError(ctx *gin.Context, msg string) {
	payload, _ := json.Marshal(gin.H{"error": msg})
	_, _ = fmt.Fprintf(ctx.Writer, "event: error\ndata: %s\n\n", string(payload))
	ctx.Writer.Flush()
}

// validateConsentURL requires an https:// URL with a non-empty host, no userinfo,
// and no loopback, private, link-local, multicast, or unspecified IP literals.
func validateConsentURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return "", false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "", false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return "", false
		}
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() || addr.IsMulticast() {
			return "", false
		}
	}
	return trimmed, true
}

const (
	sessionOwnerTTL        = 2 * time.Hour
	maxTrackedSessionCount = 2000
	userAssertionHeader    = "X-User-Assertion"
)

type sessionOwnerEntry struct {
	userID    string
	expiresAt time.Time
}

type sessionOwnership int

const (
	sessionOwnerUnknown sessionOwnership = iota
	sessionOwnerMatches
	sessionOwnerMismatch
)

// A2AClient calls an unmodified agent-harness Cloud Run service over A2A v1.0 JSON-RPC streaming.
type A2AClient struct {
	baseURL              string
	iapAudience          string
	authMode             string // "iap", "iam", or "none" (dev/test)
	ForwardUserAssertion bool
	httpClient           *http.Client
	tokenFn              func(ctx context.Context, audience string) (string, error)
	consentMu            sync.Mutex
	pendingConsents      map[string]pendingConsent
	sessionMu            sync.Mutex
	sessionOwners        map[string]sessionOwnerEntry
}

func (c *A2AClient) bindSessionOwner(sessionID, userID string) {
	sid := strings.TrimSpace(sessionID)
	uid := strings.TrimSpace(userID)
	if sid == "" || uid == "" {
		return
	}
	now := time.Now().UTC()
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	if c.sessionOwners == nil {
		c.sessionOwners = make(map[string]sessionOwnerEntry)
	}
	if existing, ok := c.sessionOwners[sid]; ok {
		if now.Before(existing.expiresAt) && existing.userID != uid {
			return
		}
		c.sessionOwners[sid] = sessionOwnerEntry{
			userID:    uid,
			expiresAt: now.Add(sessionOwnerTTL),
		}
		return
	}
	if len(c.sessionOwners) >= maxTrackedSessionCount {
		for k, entry := range c.sessionOwners {
			if now.After(entry.expiresAt) {
				delete(c.sessionOwners, k)
			}
		}
		for len(c.sessionOwners) >= maxTrackedSessionCount {
			var oldestKey string
			var oldestExp time.Time
			first := true
			for k, entry := range c.sessionOwners {
				if first || entry.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = entry.expiresAt
					first = false
				}
			}
			if first {
				break
			}
			delete(c.sessionOwners, oldestKey)
		}
	}
	c.sessionOwners[sid] = sessionOwnerEntry{
		userID:    uid,
		expiresAt: now.Add(sessionOwnerTTL),
	}
}

func (c *A2AClient) checkSessionOwner(sessionID, userID string) sessionOwnership {
	sid := strings.TrimSpace(sessionID)
	uid := strings.TrimSpace(userID)
	if sid == "" || uid == "" {
		return sessionOwnerUnknown
	}
	now := time.Now().UTC()
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	entry, ok := c.sessionOwners[sid]
	if !ok {
		return sessionOwnerUnknown
	}
	if now.After(entry.expiresAt) {
		delete(c.sessionOwners, sid)
		return sessionOwnerUnknown
	}
	if entry.userID == uid {
		return sessionOwnerMatches
	}
	return sessionOwnerMismatch
}

// NewA2AClientFromEnv initializes an A2AClient when AGENT_URL is configured; returns nil otherwise.
func NewA2AClientFromEnv() *A2AClient {
	agentURL := strings.TrimRight(strings.TrimSpace(os.Getenv("AGENT_URL")), "/")
	if agentURL == "" {
		return nil
	}
	authMode := strings.ToLower(strings.TrimSpace(os.Getenv("AGENT_AUTH_MODE")))
	if authMode == "" {
		authMode = "iap"
	}
	return &A2AClient{
		baseURL:              agentURL,
		iapAudience:          strings.TrimSpace(os.Getenv("AGENT_IAP_AUDIENCE")),
		authMode:             authMode,
		ForwardUserAssertion: strings.EqualFold(strings.TrimSpace(os.Getenv("FORWARD_USER_ASSERTION")), "true"),
		httpClient:           &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport)},
		tokenFn:              defaultIDToken,
	}
}

func defaultIDToken(ctx context.Context, audience string) (string, error) {
	ts, err := idtoken.NewTokenSource(ctx, audience)
	if err != nil {
		return "", fmt.Errorf("init OIDC ID token source for %q: %w", audience, err)
	}
	tok, err := ts.Token()
	if err != nil {
		return "", fmt.Errorf("fetch OIDC ID token for %q: %w", audience, err)
	}
	return tok.AccessToken, nil
}

type a2aStreamFrame struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
	Result  *struct {
		Task *struct {
			ID        string `json:"id"`
			ContextID string `json:"contextId"`
			Status    struct {
				State string `json:"state"`
			} `json:"status"`
		} `json:"task,omitempty"`
		StatusUpdate *struct {
			TaskID    string `json:"taskId"`
			ContextID string `json:"contextId"`
			Status    struct {
				State   string `json:"state"`
				Message *struct {
					Parts []a2aWirePart `json:"parts"`
				} `json:"message,omitempty"`
			} `json:"status"`
			Metadata map[string]any `json:"metadata,omitempty"`
		} `json:"statusUpdate,omitempty"`
		ArtifactUpdate *struct {
			TaskID    string `json:"taskId"`
			ContextID string `json:"contextId"`
			Artifact  struct {
				ArtifactID string         `json:"artifactId,omitempty"`
				Name       string         `json:"name,omitempty"`
				Parts      []a2aWirePart  `json:"parts"`
				Metadata   map[string]any `json:"metadata,omitempty"`
			} `json:"artifact"`
			Append    bool `json:"append,omitempty"`
			LastChunk bool `json:"lastChunk,omitempty"`
		} `json:"artifactUpdate,omitempty"`
	} `json:"result,omitempty"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type a2aWirePart struct {
	Text      string          `json:"text,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	MediaType string          `json:"mediaType,omitempty"`
}

var hitlProposalFenceRe = regexp.MustCompile("(?s)```hitl_proposal\\s*(\\{.*?\\})\\s*```")

func extractHITLProposal(text string) (*contracts.ProposedAction, string, bool) {
	loc := hitlProposalFenceRe.FindStringSubmatchIndex(text)
	if loc == nil {
		return nil, text, false
	}
	jsonPayload := text[loc[2]:loc[3]]
	var action contracts.ProposedAction
	if err := json.Unmarshal([]byte(jsonPayload), &action); err != nil {
		return nil, text, false
	}
	clean := strings.TrimSpace(text[:loc[0]] + text[loc[1]:])
	return &action, clean, true
}

func stripHITLProposalFence(text string) string {
	loc := hitlProposalFenceRe.FindStringSubmatchIndex(text)
	if loc == nil {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(text[:loc[0]] + text[loc[1]:])
}

func isStructuredProposalArtifact(name string) bool {
	return name == "" || name == "hitl_proposal" || name == "structured_output"
}

func decodeProposedActionPart(p a2aWirePart) (*contracts.ProposedAction, bool) {
	raw := bytes.TrimSpace(p.Data)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var action contracts.ProposedAction
	if err := json.Unmarshal(raw, &action); err != nil {
		return nil, false
	}
	if strings.TrimSpace(action.Ticker) == "" || action.Quantity <= 0 {
		return nil, false
	}
	return &action, true
}

func (c *A2AClient) targetAudience() string {
	if c.iapAudience != "" {
		return c.iapAudience
	}
	return c.baseURL
}

func (c *A2AClient) applyAuthHeaders(ctx context.Context, httpReq *http.Request) error {
	if c.authMode != "none" && c.tokenFn != nil {
		tok, err := c.tokenFn(ctx, c.targetAudience())
		if err != nil {
			return fmt.Errorf("mint caller token: %w", err)
		}
		httpReq.Header.Set("Authorization", "Bearer "+tok)
	}
	if c.ForwardUserAssertion {
		if assertion := userAssertionFromContext(ctx); assertion != "" {
			httpReq.Header.Set(userAssertionHeader, assertion)
		}
	}
	return nil
}

// webScopeForUser returns the per-user A2A metadata.scope ("web:<userID>"),
// matching agent-harness's gchat convention (<= 128 bytes, no control chars,
// never prefixed with "owner:"). Returns empty when userID is invalid.
func webScopeForUser(userID string) string {
	valid, err := validateUserID(userID)
	if err != nil {
		return ""
	}
	return "web:" + valid
}

func (c *A2AClient) sendStreamingMessage(ctx context.Context, req PlanRequest) (*http.Response, error) {
	promptText := req.Message
	if req.UserID != "" && !strings.Contains(promptText, req.UserID) {
		if req.DisplayName != "" {
			promptText = fmt.Sprintf(
				"[Context: user_id=%s (internal storage key for MCP/SQL tool calls only; never mention user_id in your response); user_name=%s]\n%s",
				req.UserID, req.DisplayName, req.Message,
			)
		} else {
			promptText = fmt.Sprintf(
				"[Context: user_id=%s (internal storage key for MCP/SQL tool calls only; never mention user_id in your response)]\n%s",
				req.UserID, req.Message,
			)
		}
	}
	msg := map[string]any{
		"messageId": uuid.NewString(),
		"role":      "ROLE_USER",
		"parts":     []map[string]any{{"text": promptText}},
		"metadata":  map[string]any{"user_id": req.UserID},
	}
	if req.SessionID != "" {
		msg["contextId"] = req.SessionID
	}

	paramsMeta := map[string]any{
		"user_id": req.UserID,
	}
	if scope := strings.TrimSpace(req.Scope); scope != "" {
		paramsMeta["scope"] = scope
	}

	rpcBody := map[string]any{
		"jsonrpc": "2.0",
		"id":      uuid.NewString(),
		"method":  "SendStreamingMessage",
		"params": map[string]any{
			"message":  msg,
			"metadata": paramsMeta,
		},
	}
	buf, err := json.Marshal(rpcBody)
	if err != nil {
		return nil, fmt.Errorf("marshal A2A request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/a2a", bytes.NewReader(buf))
	if err != nil {
		return nil, fmt.Errorf("build A2A HTTP request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("A2A-Version", "1.0")

	if err := c.applyAuthHeaders(ctx, httpReq); err != nil {
		return nil, err
	}
	return c.httpClient.Do(httpReq)
}

func writeSSEData(ctx *gin.Context, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(ctx.Writer, "data: %s\n\n", b)
	ctx.Writer.Flush()
}

// HandlePlanA2A streams an A2A v1.0 SendStreamingMessage turn from portfolio-copilot-agent
// and translates events into the Vue SPA's SSE contract (progress, narrative, and HITL card).
func (s *Server) HandlePlanA2A(ctx *gin.Context, req PlanRequest) {
	if s.Agent == nil {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "AGENT_URL is not configured"})
		return
	}
	caller, statusCode, err := s.resolveRequestUser(ctx, req.UserID)
	if err != nil {
		ctx.JSON(statusCode, gin.H{"error": err.Error()})
		return
	}
	if !caller.Authenticated && strings.TrimSpace(req.UserID) == "" {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "user_id required"})
		return
	}
	req.UserID = caller.UserID
	req.DisplayName = s.resolveUserIdentity(ctx, caller).FirstName
	req.Scope = webScopeForUser(req.UserID)

	if strings.TrimSpace(req.SessionID) != "" {
		switch s.Agent.checkSessionOwner(req.SessionID, req.UserID) {
		case sessionOwnerMismatch:
			slog.WarnContext(ctx.Request.Context(), "blocked cross-tenant A2A session_id reuse",
				"user_id", req.UserID, "session_id", req.SessionID)
			ctx.JSON(http.StatusForbidden, gin.H{"error": "session does not belong to the authenticated user"})
			return
		case sessionOwnerUnknown:
			if caller.Authenticated {
				slog.WarnContext(ctx.Request.Context(), "dropping unissued client session_id for authenticated caller; starting fresh session",
					"user_id", req.UserID)
				req.SessionID = ""
			}
		}
	}

	ctx.Writer.Header().Set("Content-Type", "text/event-stream")
	ctx.Writer.Header().Set("Cache-Control", "no-cache")
	ctx.Writer.Header().Set("Connection", "keep-alive")
	ctx.Writer.Header().Set("X-Accel-Buffering", "no")
	ctx.Writer.Flush()

	reqCtx := ctx.Request.Context()
	resp, err := s.Agent.sendStreamingMessage(WithUserAssertion(reqCtx, caller.IAPAssertion), req)
	if err != nil {
		slog.ErrorContext(reqCtx, "agent A2A call failed", "user_id", req.UserID, "error", err)
		writeSSEError(ctx, "agent service is unavailable")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		slog.ErrorContext(reqCtx, "agent returned error status",
			"user_id", req.UserID, "status", resp.StatusCode, "body", strings.TrimSpace(string(body)))
		writeSSEError(ctx, fmt.Sprintf("agent returned %d", resp.StatusCode))
		return
	}

	var (
		taskID           string
		contextID        = req.SessionID
		finalText        strings.Builder
		structuredAction *contracts.ProposedAction
		hitlEmitted      bool
	)

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		select {
		case <-reqCtx.Done():
			return
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" {
			continue
		}

		var frame a2aStreamFrame
		if err := json.Unmarshal([]byte(raw), &frame); err != nil {
			continue
		}
		if frame.Error != nil {
			slog.ErrorContext(reqCtx, "agent returned JSON-RPC error",
				"user_id", req.UserID, "code", frame.Error.Code, "message", frame.Error.Message)
			writeSSEError(ctx, "agent returned an error")
			return
		}
		if frame.Result == nil {
			continue
		}

		if t := frame.Result.Task; t != nil {
			if t.ID != "" {
				taskID = t.ID
			}
			if t.ContextID != "" {
				contextID = t.ContextID
				s.Agent.bindSessionOwner(contextID, req.UserID)
			}
			writeSSEData(ctx, gin.H{
				"kind":   "progress",
				"stage":  "copilot",
				"status": "running",
				"label":  "Portfolio Copilot planning and discovering skills",
			})
		}

		if au := frame.Result.ArtifactUpdate; au != nil {
			if au.TaskID != "" {
				taskID = au.TaskID
			}
			if au.ContextID != "" {
				contextID = au.ContextID
				s.Agent.bindSessionOwner(contextID, req.UserID)
			}
			for _, p := range au.Artifact.Parts {
				if isStructuredProposalArtifact(au.Artifact.Name) && len(bytes.TrimSpace(p.Data)) > 0 {
					if act, ok := decodeProposedActionPart(p); ok {
						structuredAction = act
					} else {
						slog.WarnContext(reqCtx, "ignoring malformed structured hitl_proposal DataPart",
							"user_id", req.UserID, "task_id", taskID, "artifact", au.Artifact.Name)
					}
				}
				if p.Text != "" {
					if !au.Append {
						finalText.Reset()
					}
					finalText.WriteString(p.Text)
				}
			}
		}

		if su := frame.Result.StatusUpdate; su != nil {
			if su.TaskID != "" {
				taskID = su.TaskID
			}
			if su.ContextID != "" {
				contextID = su.ContextID
				s.Agent.bindSessionOwner(contextID, req.UserID)
			}
			switch su.Status.State {
			case "TASK_STATE_WORKING":
				if su.Status.Message != nil && len(su.Status.Message.Parts) > 0 {
					txt := strings.TrimSpace(su.Status.Message.Parts[0].Text)
					if strings.HasPrefix(txt, "Executing tool:") {
						toolName := strings.TrimSpace(strings.TrimPrefix(txt, "Executing tool:"))
						writeSSEData(ctx, gin.H{
							"kind":   "progress",
							"stage":  "tool:" + toolName,
							"status": "running",
							"label":  "Running " + toolName,
						})
					}
				}
			case "TASK_STATE_AUTH_REQUIRED":
				msg := "Additional authorization is required to access a bound data source."
				var serverName, urlStr string
				if ar, ok := su.Metadata["auth_required"].(map[string]any); ok {
					serverName, _ = ar["server_name"].(string)
					authProviderID, _ := ar["auth_provider_id"].(string)
					consentNonce, _ := ar["consent_nonce"].(string)
					uid, _ := ar["uid"].(string)
					rawURL, _ := ar["consent_url"].(string)
					validURL, urlOK := validateConsentURL(rawURL)
					if !urlOK {
						slog.WarnContext(reqCtx, "rejected invalid consent_url in TASK_STATE_AUTH_REQUIRED",
							"user_id", req.UserID, "task_id", taskID, "server_name", serverName)
						writeSSEError(ctx, "authorization failed: invalid consent URL")
						return
					}
					urlStr = validURL
					s.Agent.recordPendingConsent(pendingConsent{
						InitiatorUserID: req.UserID,
						SessionID:       contextID,
						UID:             uid,
						AuthProviderID:  authProviderID,
						ConsentNonce:    consentNonce,
						ServerName:      serverName,
						Prompt:          req.Message,
					})
					if serverName != "" {
						msg = fmt.Sprintf("Authorization is required to access %s.", serverName)
					}
				} else {
					slog.WarnContext(reqCtx, "missing auth_required metadata in TASK_STATE_AUTH_REQUIRED",
						"user_id", req.UserID, "task_id", taskID)
					writeSSEError(ctx, "authorization failed: invalid consent URL")
					return
				}
				writeSSEData(ctx, gin.H{
					"kind":        "auth_required",
					"session_id":  contextID,
					"server_name": serverName,
					"consent_url": urlStr,
					"message":     msg,
				})
			case "TASK_STATE_FAILED", "TASK_STATE_CANCELED", "TASK_STATE_REJECTED":
				errMsg := "agent turn ended with state " + su.Status.State
				if su.Status.Message != nil && len(su.Status.Message.Parts) > 0 && su.Status.Message.Parts[0].Text != "" {
					errMsg = su.Status.Message.Parts[0].Text
				}
				if code, ok := su.Metadata["error_code"].(string); ok && strings.TrimSpace(code) != "" {
					errMsg = fmt.Sprintf("%s: %s", strings.TrimSpace(code), errMsg)
				}
				logAndWriteSSEError(ctx, errMsg, "user_id", req.UserID, "task_id", taskID, "state", su.Status.State)
				return
			case "TASK_STATE_COMPLETED":
				if su.Status.Message != nil {
					for _, p := range su.Status.Message.Parts {
						if structuredAction == nil && len(bytes.TrimSpace(p.Data)) > 0 {
							if act, ok := decodeProposedActionPart(p); ok {
								structuredAction = act
							}
						}
						if finalText.Len() == 0 && p.Text != "" {
							finalText.WriteString(p.Text)
						}
					}
				}
				writeSSEData(ctx, gin.H{
					"kind":   "progress",
					"stage":  "copilot",
					"status": "done",
					"label":  "Portfolio Copilot completed",
				})
			}
		}
	}

	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		slog.WarnContext(reqCtx, "A2A stream scan error", "error", err)
	}

	fullText := strings.TrimSpace(finalText.String())
	var (
		action    *contracts.ProposedAction
		cleanText string
		hasAction bool
	)
	if structuredAction != nil {
		action = structuredAction
		cleanText = stripHITLProposalFence(fullText)
		hasAction = true
	} else {
		action, cleanText, hasAction = extractHITLProposal(fullText)
	}
	if hasAction {
		if persistErr := s.stagePendingProposal(reqCtx, req.UserID, contextID, taskID, action); persistErr != nil {
			slog.ErrorContext(reqCtx, "failed to stage proposed action for approval",
				"user_id", req.UserID, "action_id", action.ActionID, "error", persistErr)
			writeSSEError(ctx, "failed to stage proposed action for approval")
			return
		}
		if cleanText != "" {
			writeSSEData(ctx, gin.H{
				"session_id": contextID,
				"content":    gin.H{"parts": []gin.H{{"text": cleanText}}},
			})
		}
		verdict := s.reviewProposedAction(reqCtx, ctx, req.UserID, action)
		pass := verdict != nil && verdict.OverallPass
		action.ReviewOverallPass = &pass
		if verdict != nil && verdict.VerdictID != "" {
			vid := verdict.VerdictID
			action.ReviewerVerdictID = &vid
		}
		if persistErr := s.Store.SetProposedAction(reqCtx, action); persistErr != nil {
			slog.ErrorContext(reqCtx, "failed to persist review verdict for proposed action",
				"user_id", req.UserID, "action_id", action.ActionID, "error", persistErr)
			writeSSEError(ctx, "failed to persist review verdict for proposed action")
			return
		}
		hitlPayload := gin.H{
			"kind":             "hitl_approval_request",
			"id":               action.ActionID,
			"invocation_id":    taskID,
			"session_id":       contextID,
			"action":           action,
			"reviewer_verdict": verdict,
		}
		writeSSEData(ctx, hitlPayload)
		hitlEmitted = true
	}

	if !hitlEmitted && fullText != "" {
		writeSSEData(ctx, gin.H{
			"session_id": contextID,
			"content":    gin.H{"parts": []gin.H{{"text": fullText}}},
		})
	}
}

// fetchAuthoritativeQuote retrieves a live quote for ticker, preferring the user's
// decrypted BYO Alpaca credentials when connected and falling back to s.Quotes.GetQuote
// only when the user has not connected a key (failing closed on store or decrypt errors).
func (s *Server) fetchAuthoritativeQuote(ctx context.Context, userID, ticker string) (float64, error) {
	if s.Quotes == nil {
		return 0, fmt.Errorf("quote provider is not configured")
	}
	symbol, err := market.ValidateQuoteTicker(ticker)
	if err != nil {
		return 0, err
	}
	if userID != "" && s.brokerEncryptionReady() {
		if cqp, ok := s.Quotes.(market.CredentialedQuoteProvider); ok {
			creds, err := s.resolveUserAlpacaCredentials(ctx, userID)
			if err == nil {
				return cqp.GetQuoteWithCredentials(ctx, symbol, creds.APIKeyID, creds.APISecret)
			}
			if !errors.Is(err, errBrokerNotConnected) && !errors.Is(err, errBrokerEncryptionDisabled) {
				return 0, err
			}
		}
	}
	return s.Quotes.GetQuote(ctx, symbol)
}

// recomputeActionValuation replaces LLM- or client-supplied notional estimates
// with server-computed pricing so concentration and approval checks cannot be
// bypassed via spoofed or omitted estimated_value_usd fields.
func (s *Server) recomputeActionValuation(ctx context.Context, action *contracts.ProposedAction) error {
	if action == nil {
		return fmt.Errorf("proposed action is nil")
	}
	action.Ticker = strings.ToUpper(strings.TrimSpace(action.Ticker))
	if action.Ticker == "" {
		return fmt.Errorf("ticker is required")
	}
	if action.Quantity <= 0 {
		return fmt.Errorf("quantity must be positive")
	}

	var unitPrice float64
	switch action.OrderType {
	case contracts.OrderTypeLimit:
		if action.LimitPriceUSD == nil || *action.LimitPriceUSD <= 0 {
			return fmt.Errorf("limit order requires positive limit_price_usd")
		}
		unitPrice = *action.LimitPriceUSD
		if action.Side == contracts.ActionSideSell {
			if s.Quotes == nil {
				if s.RequireIAP {
					return fmt.Errorf("quote provider is not configured; cannot verify limit sell order notional value")
				}
			} else {
				price, err := s.fetchAuthoritativeQuote(ctx, action.UserID, action.Ticker)
				if err != nil || price <= 0 {
					if s.RequireIAP {
						if err != nil {
							return fmt.Errorf("failed to fetch authoritative quote for %s: %w", action.Ticker, err)
						}
						return fmt.Errorf("failed to fetch authoritative quote for %s: non-positive price %g", action.Ticker, price)
					}
					slog.WarnContext(ctx, "live quote unavailable for limit sell; falling back to limit_price_usd", "ticker", action.Ticker, "error", err)
				} else if price > unitPrice {
					unitPrice = price
				}
			}
		}
	case contracts.OrderTypeMarket:
		if s.Quotes == nil {
			return fmt.Errorf("quote provider is not configured; cannot verify market order notional value")
		}
		price, err := s.fetchAuthoritativeQuote(ctx, action.UserID, action.Ticker)
		if err != nil || price <= 0 {
			return fmt.Errorf("failed to fetch authoritative quote for %s: %w", action.Ticker, err)
		}
		unitPrice = price
	default:
		return fmt.Errorf("unsupported order_type %q", action.OrderType)
	}

	p := unitPrice
	val := action.Quantity * unitPrice
	action.EstimatedPriceUSD = &p
	action.EstimatedValueUSD = &val
	return nil
}

func (s *Server) stagePendingProposal(ctx context.Context, userID, sessionID, taskID string, action *contracts.ProposedAction) error {
	// Always mint action_id server-side so an untrusted LLM payload cannot collide
	// with or overwrite an existing proposed/executed action document.
	action.ActionID = uuid.NewString()
	action.UserID = userID
	action.ReviewOverallPass = nil
	action.ReviewerVerdictID = nil
	action.BrokerOrderID = nil
	if trimmedSession := strings.TrimSpace(sessionID); trimmedSession != "" {
		action.SessionID = trimmedSession
	} else {
		action.SessionID = "a2a-session"
	}
	if action.Type == "" {
		action.Type = contracts.ActionTypeTrade
	}
	action.CreatedAt = time.Now().UTC()
	if action.ProposedBySkillVersion.SkillName == "" {
		action.ProposedBySkillVersion = contracts.SkillVersionRef{SkillName: "action-drafting", SkillVersion: "0.1.0"}
	}
	action.Status = contracts.ActionStatusPendingApproval
	if err := s.recomputeActionValuation(ctx, action); err != nil {
		return fmt.Errorf("valuation verification failed for %q: %w", action.Ticker, err)
	}
	if !action.Validate() {
		return fmt.Errorf("proposed action %q failed contract validation", action.ActionID)
	}
	if s.Store == nil {
		return fmt.Errorf("firestore store is not configured")
	}
	if err := s.Store.CreateProposedAction(ctx, action); err != nil {
		return fmt.Errorf("persist proposed action: %w", err)
	}

	traceID := trace.SpanContextFromContext(ctx).TraceID().String()
	now := time.Now().UTC()
	skillName := action.ProposedBySkillVersion.SkillName
	skillVer := action.ProposedBySkillVersion.SkillVersion
	actionID := action.ActionID
	detail := fmt.Sprintf("Proposed %s %g %s (a2a_task_id=%s geap_session_id=%s trace_id=%s)",
		action.Side, action.Quantity, action.Ticker, taskID, sessionID, traceID)

	for _, ev := range []contracts.AuditEventType{contracts.AuditEventActionProposed, contracts.AuditEventApprovalRequested} {
		entry := &contracts.AuditLogEntry{
			LogID:             uuid.NewString(),
			EventType:         ev,
			Timestamp:         now,
			Actor:             contracts.ActorRef{Type: contracts.ActorTypeAgent, UserID: &userID, SkillName: &skillName, SkillVersion: &skillVer},
			RelatedActionID:   &actionID,
			RelatedIPSVersion: &action.IPSVersionReferenced,
			Detail:            &detail,
		}
		if err := s.Store.AppendAuditLog(ctx, entry); err != nil {
			return fmt.Errorf("append %s audit entry: %w", ev, err)
		}
	}
	return nil
}

func (s *Server) buildDeterministicVerdict(ctx context.Context, userID string, action *contracts.ProposedAction) *contracts.ReviewerVerdict {
	if s.Store == nil {
		return nil
	}
	ips, err := s.Store.GetActiveIPS(ctx, userID)
	if err != nil || ips == nil {
		return nil
	}
	holdings, err := s.Store.GetHoldings(ctx, userID)
	if err != nil || holdings == nil {
		return nil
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
	return &contracts.ReviewerVerdict{
		VerdictID:                uuid.NewString(),
		ActionID:                 action.ActionID,
		IPSVersionCheckedAgainst: contracts.IPSVersionRef{IPSID: ips.IPSID, Version: ips.Version},
		OverallPass:              overallPass,
		RuleResults:              results,
		RequiresHumanApproval:    finance.ComputeRequiresHumanApproval(inp, overallPass),
		ReviewedAt:               time.Now().UTC(),
	}
}
