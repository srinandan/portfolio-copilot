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
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/contracts"
	"portfolio-copilot/pkg/finance"
	"portfolio-copilot/pkg/store"
)

// OnboardingRequest is the wizard's collected state as posted by the frontend.
type OnboardingRequest struct {
	UserID                       string          `json:"user_id"`
	Result                       json.RawMessage `json:"result"`
	Trigger                      string          `json:"trigger,omitempty"`
	ApprovalRequiredAboveUSD     *float64        `json:"approval_required_above_usd,omitempty"`
	ApprovalRequiredAbovePercent *float64        `json:"approval_required_above_percent,omitempty"`
}

// HandleApplyOnboarding validates and persists a wizard-collected GoalsOnboardingResult
// directly to Firestore (active IPS version, liabilities snapshot, and audit log) in Go.
func (s *Server) HandleApplyOnboarding(ctx *gin.Context) {
	var req OnboardingRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if len(req.Result) == 0 {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "result is required"})
		return
	}

	var result contracts.GoalsOnboardingResult
	if err := json.Unmarshal(req.Result, &result); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("invalid result payload: %v", err)})
		return
	}

	userID := req.UserID
	if userID == "" {
		userID = result.UserID
	}
	caller, statusCode, err := s.resolveRequestUser(ctx, userID)
	if err != nil {
		ctx.JSON(statusCode, gin.H{"error": err.Error()})
		return
	}
	if !caller.Authenticated && result.UserID != "" && result.UserID != caller.UserID {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "user_id mismatch between request and result"})
		return
	}
	validUID := caller.UserID
	result.UserID = validUID

	if s.Store == nil {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "Firestore store is not configured"})
		return
	}

	reqCtx := ctx.Request.Context()
	existingIPS, err := s.Store.GetActiveIPS(reqCtx, validUID)
	if err != nil && !store.IsNotFound(err) {
		slog.ErrorContext(reqCtx, "failed to load active IPS for onboarding", "user_id", validUID, "error", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to check existing IPS"})
		return
	}
	if store.IsNotFound(err) {
		existingIPS = nil
	}

	artifacts, err := finance.BuildOnboardingArtifacts(
		&result,
		existingIPS,
		req.ApprovalRequiredAboveUSD,
		req.ApprovalRequiredAbovePercent,
		time.Now().UTC(),
	)
	if err != nil {
		ctx.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "detail": err.Error()})
		return
	}

	if err := s.Store.UpdateIPS(reqCtx, artifacts.IPS); err != nil {
		slog.ErrorContext(reqCtx, "failed to persist IPS", "user_id", validUID, "error", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "apply_failed: failed to persist IPS"})
		return
	}
	if artifacts.AuditEntry != nil && artifacts.AuditEntry.RelatedIPSVersion != nil {
		artifacts.AuditEntry.RelatedIPSVersion.Version = artifacts.IPS.Version
	}
	if err := s.Store.SetLiabilities(reqCtx, validUID, artifacts.Liabilities); err != nil {
		slog.ErrorContext(reqCtx, "failed to persist liabilities", "user_id", validUID, "error", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "apply_failed: failed to persist liabilities"})
		return
	}
	if err := s.Store.AppendAuditLog(reqCtx, artifacts.AuditEntry); err != nil {
		slog.ErrorContext(reqCtx, "failed to append onboarding audit log", "user_id", validUID, "error", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "apply_failed: failed to record audit log"})
		return
	}

	ctx.JSON(http.StatusOK, gin.H{
		"status":            "applied",
		"ips_id":            artifacts.IPS.IPSID,
		"version":           artifacts.IPS.Version,
		"liabilities_count": len(artifacts.Liabilities.Liabilities),
	})
}
