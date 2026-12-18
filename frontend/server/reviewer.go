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
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/trace"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/mcpserver"
)

var reviewerVerdictFenceRe = regexp.MustCompile("(?s)```reviewer_verdict\\s*(\\{.*?\\})\\s*```")

// NewReviewerClientFromEnv initializes an A2AClient targeting the independent
// portfolio-copilot-reviewer-agent Cloud Run service when REVIEWER_AGENT_URL is set.
func NewReviewerClientFromEnv() *A2AClient {
	reviewerURL := strings.TrimRight(strings.TrimSpace(os.Getenv("REVIEWER_AGENT_URL")), "/")
	if reviewerURL == "" {
		return nil
	}
	authMode := strings.ToLower(strings.TrimSpace(os.Getenv("REVIEWER_AUTH_MODE")))
	if authMode == "" {
		authMode = strings.ToLower(strings.TrimSpace(os.Getenv("AGENT_AUTH_MODE")))
	}
	if authMode == "" {
		authMode = "iap"
	}
	audience := strings.TrimSpace(os.Getenv("REVIEWER_IAP_AUDIENCE"))
	if audience == "" {
		audience = strings.TrimSpace(os.Getenv("AGENT_IAP_AUDIENCE"))
	}
	return &A2AClient{
		baseURL:     reviewerURL,
		iapAudience: audience,
		authMode:    authMode,
		httpClient:  &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport)},
		tokenFn:     defaultIDToken,
	}
}

func isValidReviewerVerdict(v *contracts.ReviewerVerdict) bool {
	return v != nil && strings.TrimSpace(v.VerdictID) != "" && len(v.RuleResults) > 0
}

func extractReviewerVerdict(text string) (*contracts.ReviewerVerdict, bool) {
	matches := reviewerVerdictFenceRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return nil, false
	}
	loc := matches[len(matches)-1]
	var verdict contracts.ReviewerVerdict
	if err := json.Unmarshal([]byte(text[loc[2]:loc[3]]), &verdict); err != nil {
		return nil, false
	}
	if !isValidReviewerVerdict(&verdict) {
		return nil, false
	}
	return &verdict, true
}

func isReviewerVerdictArtifact(name string) bool {
	return name == "" || name == "reviewer_verdict" || name == "structured_output"
}

func decodeReviewerVerdictPart(p a2aWirePart) (*contracts.ReviewerVerdict, bool) {
	raw := bytes.TrimSpace(p.Data)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var verdict contracts.ReviewerVerdict
	if err := json.Unmarshal(raw, &verdict); err != nil {
		return nil, false
	}
	if !isValidReviewerVerdict(&verdict) {
		return nil, false
	}
	return &verdict, true
}

// mergeReviewerVerdicts enforces fail-closed defense-in-depth:
//   - Deterministic Go rule evaluations (det) are the unbreakable floor; an LLM
//     verdict can never override a deterministic failure.
//   - An independent Reviewer LLM verdict (remote) can veto a trade (overall_pass=false)
//     or contribute additional qualitative checks (e.g. qualitative_rationale_check).
//   - If remote is nil or remoteErr != nil, the merge fails closed by recording a
//     failed reviewer_service_availability check and forcing overall_pass=false.
func mergeReviewerVerdicts(action *contracts.ProposedAction, det *contracts.ReviewerVerdict, remote *contracts.ReviewerVerdict, remoteErr error) *contracts.ReviewerVerdict {
	now := time.Now().UTC()
	out := &contracts.ReviewerVerdict{
		VerdictID:                uuid.NewString(),
		ActionID:                 action.ActionID,
		IPSVersionCheckedAgainst: action.IPSVersionReferenced,
		OverallPass:              true,
		RequiresHumanApproval:    true,
		ReviewerSkillVersion:     contracts.SkillVersionRef{SkillName: "private-reviewer", SkillVersion: "0.1.0"},
		ReviewedAt:               now,
	}

	seenRules := make(map[string]bool)
	if det != nil {
		out.IPSVersionCheckedAgainst = det.IPSVersionCheckedAgainst
		out.OverallPass = det.OverallPass
		out.RequiresHumanApproval = det.RequiresHumanApproval
		for _, r := range det.RuleResults {
			out.RuleResults = append(out.RuleResults, r)
			seenRules[r.RuleID] = true
		}
	} else {
		// Fail closed if active IPS/holdings could not be loaded for deterministic evaluation.
		detail := "Active IPS or holdings unavailable for deterministic compliance verification"
		out.OverallPass = false
		out.RequiresHumanApproval = true
		out.RuleResults = append(out.RuleResults, contracts.RuleResult{
			RuleID:      "deterministic_ips_floor",
			Description: "Deterministic Go IPS compliance verification",
			Passed:      false,
			Detail:      &detail,
		})
	}

	if remoteErr == nil && remote != nil {
		if !isValidReviewerVerdict(remote) {
			remoteErr = fmt.Errorf("reviewer verdict missing required verdict_id or rule_results")
		} else if action != nil && strings.TrimSpace(action.ActionID) != "" && strings.TrimSpace(remote.ActionID) != strings.TrimSpace(action.ActionID) {
			remoteErr = fmt.Errorf("reviewer verdict action_id %q does not match expected %q", remote.ActionID, action.ActionID)
		}
	}

	if remoteErr != nil || remote == nil {
		detail := "Independent reviewer service unavailable"
		if remoteErr != nil {
			detail = fmt.Sprintf("Independent reviewer error: %v", remoteErr)
		}
		out.OverallPass = false
		out.RequiresHumanApproval = true
		out.RuleResults = append(out.RuleResults, contracts.RuleResult{
			RuleID:      "reviewer_service_availability",
			Description: "Independent Reviewer A2A agent must complete compliance audit",
			Passed:      false,
			Detail:      &detail,
		})
		return out
	}

	for _, rr := range remote.RuleResults {
		if seenRules[rr.RuleID] {
			// If the remote reviewer flagged a deterministic rule that passed in Go, preserve the stricter (false) finding.
			if !rr.Passed {
				for i := range out.RuleResults {
					if out.RuleResults[i].RuleID == rr.RuleID && out.RuleResults[i].Passed {
						out.RuleResults[i] = rr
						out.OverallPass = false
					}
				}
			}
			continue
		}
		out.RuleResults = append(out.RuleResults, rr)
		seenRules[rr.RuleID] = true
		if !rr.Passed {
			out.OverallPass = false
		}
	}

	if !remote.OverallPass {
		out.OverallPass = false
	}
	if remote.RequiresHumanApproval || !out.OverallPass {
		out.RequiresHumanApproval = true
	}
	return out
}

// headerInjectTransport attaches a single HTTP header to a clone of each
// outbound request so concurrent calls never mutate shared http.Client state.
type headerInjectTransport struct {
	base  http.RoundTripper
	name  string
	value string
}

func (t headerInjectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	cloned := req.Clone(req.Context())
	cloned.Header.Set(t.name, t.value)
	return base.RoundTrip(cloned)
}

func (c *A2AClient) invokeReviewer(ctx context.Context, userID string, action *contracts.ProposedAction, scopeToken string) (*contracts.ReviewerVerdict, string, error) {
	actionJSON, err := json.Marshal(action)
	if err != nil {
		return nil, "", fmt.Errorf("marshal proposed action: %w", err)
	}
	prompt := fmt.Sprintf(
		"Audit this drafted ProposedAction for user_id=%s against their active IPS and holdings using portfolio_copilot_advisory_mcp, then emit the canonical ReviewerVerdict using emit_structured_output:\n\n%s",
		userID, string(actionJSON),
	)

	callClient := c
	if trimmedToken := strings.TrimSpace(scopeToken); trimmedToken != "" {
		var wrappedClient http.Client
		if c.httpClient != nil {
			wrappedClient = *c.httpClient
		}
		wrappedClient.Transport = headerInjectTransport{
			base:  wrappedClient.Transport,
			name:  mcpserver.ReviewerScopeTokenHeader,
			value: trimmedToken,
		}
		// Construct a fresh client with only stateless request fields (avoids
		// copying mutexes and keeps ForwardUserAssertion false).
		callClient = &A2AClient{
			baseURL:     c.baseURL,
			iapAudience: c.iapAudience,
			authMode:    c.authMode,
			httpClient:  &wrappedClient,
			tokenFn:     c.tokenFn,
		}
	}

	resp, err := callClient.sendStreamingMessage(ctx, PlanRequest{UserID: userID, Message: prompt})
	if err != nil {
		return nil, "", fmt.Errorf("reviewer A2A call failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		slog.ErrorContext(ctx, "reviewer returned error status",
			"status", resp.StatusCode, "body", strings.TrimSpace(string(body)))
		return nil, "", fmt.Errorf("reviewer returned HTTP %d", resp.StatusCode)
	}

	var (
		taskID            string
		finalText         strings.Builder
		structuredVerdict *contracts.ReviewerVerdict
	)
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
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
			return nil, taskID, fmt.Errorf("reviewer RPC error (%d): %s", frame.Error.Code, frame.Error.Message)
		}
		if frame.Result == nil {
			continue
		}
		if t := frame.Result.Task; t != nil && t.ID != "" {
			taskID = t.ID
		}
		if au := frame.Result.ArtifactUpdate; au != nil {
			if au.TaskID != "" {
				taskID = au.TaskID
			}
			for _, p := range au.Artifact.Parts {
				if isReviewerVerdictArtifact(au.Artifact.Name) && len(bytes.TrimSpace(p.Data)) > 0 {
					if v, ok := decodeReviewerVerdictPart(p); ok {
						structuredVerdict = v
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
			switch su.Status.State {
			case "TASK_STATE_FAILED", "TASK_STATE_CANCELED", "TASK_STATE_REJECTED":
				msg := su.Status.State
				if su.Status.Message != nil && len(su.Status.Message.Parts) > 0 && su.Status.Message.Parts[0].Text != "" {
					msg = su.Status.Message.Parts[0].Text
				}
				if code, ok := su.Metadata["error_code"].(string); ok && strings.TrimSpace(code) != "" {
					return nil, taskID, fmt.Errorf("reviewer ended with %s: %s", strings.TrimSpace(code), msg)
				}
				return nil, taskID, fmt.Errorf("reviewer ended with %s", msg)
			case "TASK_STATE_COMPLETED":
				if su.Status.Message != nil {
					for _, p := range su.Status.Message.Parts {
						if structuredVerdict == nil && len(bytes.TrimSpace(p.Data)) > 0 {
							if v, ok := decodeReviewerVerdictPart(p); ok {
								structuredVerdict = v
							}
						}
						if finalText.Len() == 0 && p.Text != "" {
							finalText.WriteString(p.Text)
						}
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, taskID, fmt.Errorf("read reviewer stream: %w", err)
	}

	if structuredVerdict != nil {
		return structuredVerdict, taskID, nil
	}
	verdict, ok := extractReviewerVerdict(finalText.String())
	if !ok {
		return nil, taskID, fmt.Errorf("reviewer response missing valid reviewer_verdict structured DataPart or JSON block")
	}
	return verdict, taskID, nil
}

// reviewProposedAction runs deterministic Go IPS verification and, when
// REVIEWER_AGENT_URL is configured, invokes the independent portfolio-copilot-reviewer-agent
// over A2A v1.0, merging verdicts fail-closed and recording REVIEW_COMPLETED in Firestore.
func (s *Server) reviewProposedAction(ctx context.Context, ginCtx *gin.Context, userID string, action *contracts.ProposedAction) *contracts.ReviewerVerdict {
	det := s.buildDeterministicVerdict(ctx, userID, action)
	if s.Reviewer == nil {
		if s.RequireIAP {
			slog.ErrorContext(ctx, "independent reviewer URL is not configured in IAP mode; failing closed", "action_id", action.ActionID)
			merged := mergeReviewerVerdicts(action, det, nil, fmt.Errorf("independent reviewer service is not configured"))
			s.appendReviewAudit(ctx, userID, action, merged, "")
			return merged
		}
		if det == nil {
			detail := "Active IPS or holdings unavailable for deterministic compliance verification"
			det = &contracts.ReviewerVerdict{
				VerdictID:                uuid.NewString(),
				ActionID:                 action.ActionID,
				IPSVersionCheckedAgainst: action.IPSVersionReferenced,
				OverallPass:              false,
				RequiresHumanApproval:    true,
				ReviewerSkillVersion:     contracts.SkillVersionRef{SkillName: "deterministic-ips-floor", SkillVersion: "0.1.0"},
				ReviewedAt:               time.Now().UTC(),
				RuleResults: []contracts.RuleResult{{
					RuleID:      "deterministic_ips_floor",
					Description: "Deterministic Go IPS compliance verification",
					Passed:      false,
					Detail:      &detail,
				}},
			}
		}
		s.appendReviewAudit(ctx, userID, action, det, "deterministic-only")
		return det
	}

	if ginCtx != nil {
		writeSSEData(ginCtx, gin.H{
			"kind":   "progress",
			"stage":  "reviewer",
			"status": "running",
			"label":  "Independent Reviewer auditing trade against IPS",
		})
	}

	var scopeToken string
	if s.RequireIAP && len(s.ReviewerScopeKey) == 0 {
		slog.ErrorContext(ctx, "reviewer scope signing key missing in IAP mode; failing closed", "action_id", action.ActionID)
		merged := mergeReviewerVerdicts(action, det, nil, fmt.Errorf("reviewer scope signing key is not configured"))
		s.appendReviewAudit(ctx, userID, action, merged, "")
		return merged
	}
	if len(s.ReviewerScopeKey) > 0 {
		tok, tokErr := mcpserver.MintScopeToken(s.ReviewerScopeKey, userID, action.ActionID, mcpserver.ReviewerAllowedTools, 0, time.Now().UTC())
		if tokErr != nil {
			slog.WarnContext(ctx, "failed to mint reviewer scope token; failing closed", "action_id", action.ActionID, "error", tokErr)
			merged := mergeReviewerVerdicts(action, det, nil, fmt.Errorf("mint reviewer scope token: %w", tokErr))
			s.appendReviewAudit(ctx, userID, action, merged, "")
			return merged
		}
		scopeToken = tok
	}

	remote, reviewerTaskID, err := s.Reviewer.invokeReviewer(ctx, userID, action, scopeToken)
	if err == nil && remote != nil && strings.TrimSpace(action.ActionID) != "" && strings.TrimSpace(remote.ActionID) != strings.TrimSpace(action.ActionID) {
		err = fmt.Errorf("reviewer verdict action_id %q does not match expected %q", remote.ActionID, action.ActionID)
	}
	if err != nil {
		slog.WarnContext(ctx, "independent reviewer failed; failing closed", "action_id", action.ActionID, "error", err)
	}
	merged := mergeReviewerVerdicts(action, det, remote, err)

	if ginCtx != nil {
		writeSSEData(ginCtx, gin.H{
			"kind":   "progress",
			"stage":  "reviewer",
			"status": "done",
			"label":  "Independent Reviewer completed",
		})
	}

	s.appendReviewAudit(ctx, userID, action, merged, reviewerTaskID)
	return merged
}

func formatVerdictFailures(v *contracts.ReviewerVerdict) string {
	if v == nil {
		return "independent review unavailable"
	}
	var failed []string
	for _, r := range v.RuleResults {
		if !r.Passed {
			msg := r.RuleID
			if r.Detail != nil && strings.TrimSpace(*r.Detail) != "" {
				msg += ": " + strings.TrimSpace(*r.Detail)
			}
			failed = append(failed, msg)
		}
	}
	if len(failed) == 0 {
		return "independent reviewer vetoed this trade"
	}
	return strings.Join(failed, "; ")
}

func (s *Server) appendReviewAudit(ctx context.Context, userID string, action *contracts.ProposedAction, verdict *contracts.ReviewerVerdict, reviewerTaskID string) {
	if s.Store == nil || verdict == nil {
		return
	}
	traceID := trace.SpanContextFromContext(ctx).TraceID().String()
	skillName := "private-reviewer"
	skillVer := "0.1.0"
	actionID := action.ActionID
	detail := fmt.Sprintf("Review completed for %s %g %s (overall_pass=%t, reviewer_task_id=%s, trace_id=%s)",
		action.Side, action.Quantity, action.Ticker, verdict.OverallPass, reviewerTaskID, traceID)
	entry := &contracts.AuditLogEntry{
		LogID:             uuid.NewString(),
		EventType:         contracts.AuditEventReviewCompleted,
		Timestamp:         time.Now().UTC(),
		Actor:             contracts.ActorRef{Type: contracts.ActorTypeAgent, UserID: &userID, SkillName: &skillName, SkillVersion: &skillVer},
		RelatedActionID:   &actionID,
		RelatedIPSVersion: &action.IPSVersionReferenced,
		Detail:            &detail,
	}
	if err := s.Store.AppendAuditLog(ctx, entry); err != nil {
		slog.WarnContext(ctx, "failed to append review_completed audit log", "action_id", action.ActionID, "error", err)
	}
}
