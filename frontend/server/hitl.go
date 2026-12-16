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
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/finance"
	"portfolio-copilot/pkg/store"
)

type hitlEditChanges struct {
	Quantity      *float64             `json:"quantity,omitempty"`
	Rationale     *string              `json:"rationale,omitempty"`
	OrderType     *contracts.OrderType `json:"order_type,omitempty"`
	LimitPriceUSD *float64             `json:"limit_price_usd,omitempty"`
}

type hitlResumePayload struct {
	Decision      string               `json:"decision"`
	Reason        string               `json:"reason,omitempty"`
	UserID        string               `json:"user_id,omitempty"`
	Quantity      *float64             `json:"quantity,omitempty"`
	Rationale     *string              `json:"rationale,omitempty"`
	OrderType     *contracts.OrderType `json:"order_type,omitempty"`
	LimitPriceUSD *float64             `json:"limit_price_usd,omitempty"`
	Changes       *hitlEditChanges     `json:"changes,omitempty"`
}

// HandlePlanResumeA2A processes human approve / edit / reject decisions strictly in trusted Go
// code, executing approved paper trades via pkg/alpaca and recording immutable audit entries.
func (s *Server) HandlePlanResumeA2A(ctx *gin.Context, req PlanRequest) {
	caller, statusCode, err := s.resolveRequestUser(ctx, req.UserID)
	if err != nil {
		ctx.JSON(statusCode, gin.H{"error": err.Error()})
		return
	}
	if !caller.Authenticated && strings.TrimSpace(req.UserID) == "" {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "user_id required"})
		return
	}
	validUID := caller.UserID
	if s.Store == nil {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "Firestore store is not configured"})
		return
	}

	var decision hitlResumePayload
	if len(req.Payload) > 0 {
		if err := json.Unmarshal(req.Payload, &decision); err != nil {
			ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("invalid resume payload: %v", err)})
			return
		}
	}
	choice := strings.ToLower(strings.TrimSpace(decision.Decision))
	if choice != "approve" && choice != "reject" && choice != "edit" {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("unsupported decision %q", decision.Decision)})
		return
	}

	ctx.Writer.Header().Set("Content-Type", "text/event-stream")
	ctx.Writer.Header().Set("Cache-Control", "no-cache")
	ctx.Writer.Header().Set("Connection", "keep-alive")
	ctx.Writer.Header().Set("X-Accel-Buffering", "no")
	ctx.Writer.Flush()

	reqCtx := ctx.Request.Context()
	action, err := s.Store.GetProposedAction(reqCtx, req.InterruptID)
	if err != nil {
		if store.IsNotFound(err) {
			logAndWriteSSEError(ctx, fmt.Sprintf("proposed action %q not found", req.InterruptID), "action_id", req.InterruptID)
			return
		}
		logAndWriteSSEError(ctx, fmt.Sprintf("failed to load proposed action: %v", err), "action_id", req.InterruptID, "error", err)
		return
	}

	if action.UserID == "" || action.UserID != validUID {
		logAndWriteSSEError(ctx, fmt.Sprintf("proposed action %q does not belong to the authenticated user", action.ActionID),
			"action_id", action.ActionID, "user_id", validUID)
		return
	}

	if action.Status != contracts.ActionStatusPendingApproval {
		logAndWriteSSEError(ctx, fmt.Sprintf("proposed action %q is in status %q and cannot be modified", action.ActionID, action.Status),
			"action_id", action.ActionID, "status", action.Status)
		return
	}

	traceID := trace.SpanContextFromContext(reqCtx).TraceID().String()
	now := time.Now().UTC()

	if choice == "reject" {
		if err := s.Store.RejectProposedAction(reqCtx, action.ActionID, validUID); err != nil {
			logAndWriteSSEError(ctx, fmt.Sprintf("failed to mark action rejected: %v", err), "action_id", action.ActionID, "error", err)
			return
		}
		detail := fmt.Sprintf("Human rejected %s %g %s (%s; trace_id=%s)", action.Side, action.Quantity, action.Ticker, decision.Reason, traceID)
		if err := s.appendHumanAudit(reqCtx, validUID, contracts.AuditEventApprovalRejected, action, detail, now); err != nil {
			logAndWriteSSEError(ctx, fmt.Sprintf("failed to record rejection audit: %v", err), "action_id", action.ActionID, "error", err)
			return
		}
		writeSSEData(ctx, gin.H{
			"session_id": req.SessionID,
			"content":    gin.H{"parts": []gin.H{{"text": fmt.Sprintf("Proposed action %s (%s %g %s) was rejected. No order was placed.", action.ActionID, action.Side, action.Quantity, action.Ticker)}}},
		})
		return
	}

	if action.CreatedAt.IsZero() || now.Sub(action.CreatedAt) > s.pendingActionTTL() {
		logAndWriteSSEError(ctx, fmt.Sprintf("proposed action %q has expired; please generate a new proposal", action.ActionID),
			"action_id", action.ActionID, "user_id", validUID, "created_at", action.CreatedAt)
		return
	}

	if choice == "approve" {
		if action.ReviewOverallPass == nil || !*action.ReviewOverallPass {
			logAndWriteSSEError(ctx, "trade blocked: independent compliance review did not pass; edit or reject this proposal",
				"action_id", action.ActionID, "user_id", validUID)
			return
		}
		if err := s.recomputeActionValuation(reqCtx, action); err != nil {
			logAndWriteSSEError(ctx, fmt.Sprintf("trade blocked: unable to verify order valuation: %v", err),
				"action_id", action.ActionID, "user_id", validUID, "error", err)
			return
		}
	}

	// Apply any user edits (supports both nested changes.* from Vue UI and top-level fields),
	// recompute notional valuation server-side, and re-run full review before execution.
	if choice == "edit" {
		qty := decision.Quantity
		rationale := decision.Rationale
		orderType := decision.OrderType
		limitPrice := decision.LimitPriceUSD
		if decision.Changes != nil {
			if decision.Changes.Quantity != nil {
				qty = decision.Changes.Quantity
			}
			if decision.Changes.Rationale != nil {
				rationale = decision.Changes.Rationale
			}
			if decision.Changes.OrderType != nil {
				orderType = decision.Changes.OrderType
			}
			if decision.Changes.LimitPriceUSD != nil {
				limitPrice = decision.Changes.LimitPriceUSD
			}
		}
		if qty != nil {
			if *qty <= 0 {
				logAndWriteSSEError(ctx, "trade blocked: edited quantity must be positive", "action_id", action.ActionID, "user_id", validUID)
				return
			}
			action.Quantity = *qty
		}
		if rationale != nil && strings.TrimSpace(*rationale) != "" {
			action.Rationale = strings.TrimSpace(*rationale)
		}
		if orderType != nil {
			action.OrderType = *orderType
			if action.OrderType == contracts.OrderTypeMarket {
				action.LimitPriceUSD = nil
			}
		}
		if limitPrice != nil {
			action.LimitPriceUSD = limitPrice
		}
		if err := s.recomputeActionValuation(reqCtx, action); err != nil {
			logAndWriteSSEError(ctx, fmt.Sprintf("trade blocked: unable to verify edited order valuation: %v", err),
				"action_id", action.ActionID, "user_id", validUID, "error", err)
			return
		}
		verdict := s.reviewProposedAction(reqCtx, ctx, validUID, action)
		pass := verdict != nil && verdict.OverallPass
		action.ReviewOverallPass = &pass
		if verdict != nil && verdict.VerdictID != "" {
			vid := verdict.VerdictID
			action.ReviewerVerdictID = &vid
		}
		if !pass {
			logAndWriteSSEError(ctx, fmt.Sprintf("trade blocked by IPS compliance review: %s", formatVerdictFailures(verdict)),
				"action_id", action.ActionID, "user_id", validUID)
			return
		}
	}

	if err := s.verifyIPSCompliance(reqCtx, validUID, action); err != nil {
		logAndWriteSSEError(ctx, fmt.Sprintf("trade blocked by IPS compliance rules: %v", err),
			"action_id", action.ActionID, "user_id", validUID)
		return
	}

	if s.Alpaca == nil {
		logAndWriteSSEError(ctx, "Alpaca paper trading executor is not configured", "action_id", action.ActionID)
		return
	}

	// Resolve per-user BYO Alpaca paper credentials before claiming the action so an
	// unconnected user keeps the drafted trade in pending_approval and can connect in Profile.
	userCreds, err := s.resolveUserAlpacaCredentials(reqCtx, validUID)
	if err != nil {
		logAndWriteSSEError(ctx, err.Error(), "action_id", action.ActionID, "user_id", validUID, "error", err)
		return
	}

	if err := s.Store.ClaimProposedActionForExecution(reqCtx, action.ActionID, validUID, action); err != nil {
		logAndWriteSSEError(ctx, fmt.Sprintf("proposed action %q could not be claimed for execution: %v", action.ActionID, err),
			"action_id", action.ActionID, "user_id", validUID, "error", err)
		return
	}
	action.Status = contracts.ActionStatusApproved

	if err := s.appendHumanAudit(reqCtx, validUID, contracts.AuditEventApprovalGranted, action,
		fmt.Sprintf("Human approved %s %g %s (trace_id=%s)", action.Side, action.Quantity, action.Ticker, traceID), now); err != nil {
		logAndWriteSSEError(ctx, fmt.Sprintf("failed to record approval audit: %v", err), "action_id", action.ActionID, "error", err)
		return
	}

	execRes, err := s.Alpaca.SubmitOrderWithCredentials(reqCtx, action, userCreds)
	if err != nil {
		action.Status = contracts.ActionStatusFailed
		_ = s.Store.SetProposedAction(reqCtx, action)
		_ = s.appendAgentExecutionAudit(reqCtx, validUID, contracts.AuditEventActionFailed, action,
			fmt.Sprintf("Alpaca paper execution failed: %v (trace_id=%s)", err, traceID), time.Now().UTC())
		logAndWriteSSEError(ctx, fmt.Sprintf("paper order execution failed: %v", err), "action_id", action.ActionID, "error", err)
		return
	}

	action.Status = contracts.ActionStatusExecuted
	action.BrokerOrderID = &execRes.BrokerOrderID
	if err := s.Store.SetProposedAction(reqCtx, action); err != nil {
		logAndWriteSSEError(ctx, fmt.Sprintf("order submitted (%s) but failed to persist status: %v", execRes.BrokerOrderID, err),
			"action_id", action.ActionID, "broker_order_id", execRes.BrokerOrderID, "error", err)
		return
	}
	if err := s.appendAgentExecutionAudit(reqCtx, validUID, contracts.AuditEventActionExecuted, action,
		fmt.Sprintf("Executed paper order %s (%s %g %s, status=%s, trace_id=%s)",
			execRes.BrokerOrderID, action.Side, action.Quantity, action.Ticker, execRes.RawStatus, traceID), execRes.SubmittedAt); err != nil {
		logAndWriteSSEError(ctx, fmt.Sprintf("order submitted (%s) but failed to write audit log: %v", execRes.BrokerOrderID, err),
			"action_id", action.ActionID, "error", err)
		return
	}

	writeSSEData(ctx, gin.H{
		"session_id": req.SessionID,
		"content": gin.H{
			"parts": []gin.H{{
				"text": fmt.Sprintf("Approved and submitted paper order for %s %g %s (broker order ID: `%s`, status: `%s`).",
					action.Side, action.Quantity, action.Ticker, execRes.BrokerOrderID, execRes.RawStatus),
			}},
		},
	})
}

func (s *Server) pendingActionTTL() time.Duration {
	if s != nil && s.PendingActionTTL > 0 {
		return s.PendingActionTTL
	}
	return contracts.DefaultPendingActionTTL
}

func (s *Server) verifyIPSCompliance(ctx context.Context, userID string, action *contracts.ProposedAction) error {
	ips, err := s.Store.GetActiveIPS(ctx, userID)
	if err != nil {
		return fmt.Errorf("load active IPS: %w", err)
	}
	holdings, err := s.Store.GetHoldings(ctx, userID)
	if err != nil {
		return fmt.Errorf("load holdings: %w", err)
	}
	results := finance.CheckAllRules(finance.ReviewInput{Action: action, IPS: ips, Holdings: holdings})
	var failed []string
	for _, r := range results {
		if !r.Passed {
			msg := r.RuleID
			if r.Detail != nil {
				msg += ": " + *r.Detail
			}
			failed = append(failed, msg)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s", strings.Join(failed, "; "))
	}
	return nil
}

func (s *Server) appendHumanAudit(ctx context.Context, userID string, ev contracts.AuditEventType, action *contracts.ProposedAction, detail string, ts time.Time) error {
	actionID := action.ActionID
	return s.Store.AppendAuditLog(ctx, &contracts.AuditLogEntry{
		LogID:             uuid.NewString(),
		EventType:         ev,
		Timestamp:         ts,
		Actor:             contracts.ActorRef{Type: contracts.ActorTypeHuman, UserID: &userID},
		RelatedActionID:   &actionID,
		RelatedIPSVersion: &action.IPSVersionReferenced,
		Detail:            &detail,
	})
}

func (s *Server) appendAgentExecutionAudit(ctx context.Context, userID string, ev contracts.AuditEventType, action *contracts.ProposedAction, detail string, ts time.Time) error {
	actionID := action.ActionID
	skillName := "bff-execution-gate"
	skillVer := "0.1.0"
	return s.Store.AppendAuditLog(ctx, &contracts.AuditLogEntry{
		LogID:             uuid.NewString(),
		EventType:         ev,
		Timestamp:         ts,
		Actor:             contracts.ActorRef{Type: contracts.ActorTypeAgent, UserID: &userID, SkillName: &skillName, SkillVersion: &skillVer},
		RelatedActionID:   &actionID,
		RelatedIPSVersion: &action.IPSVersionReferenced,
		Detail:            &detail,
	})
}
