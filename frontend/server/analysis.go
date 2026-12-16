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
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/finance"
	"portfolio-copilot/pkg/market"
	"portfolio-copilot/pkg/store"
)

// EquityAnalysisRequest is the body the frontend POSTs to /api/analysis/equity.
type EquityAnalysisRequest struct {
	Ticker string `json:"ticker"`
	UserID string `json:"user_id,omitempty"`
}

// HandleAnalyzeEquity runs synchronous, deterministic single-equity advisory analysis
// (DCF valuation + IPS suitability) directly in Go via pkg/market and pkg/finance.
// Advisory only: never drafts or executes a trade.
func (s *Server) HandleAnalyzeEquity(ctx *gin.Context) {
	var req EquityAnalysisRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ticker := strings.ToUpper(strings.TrimSpace(req.Ticker))
	if ticker == "" {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "ticker is required"})
		return
	}
	userID := req.UserID
	if userID == "" {
		userID = ctx.DefaultQuery("user_id", "demo_user")
	}
	caller, statusCode, err := s.resolveRequestUser(ctx, userID)
	if err != nil {
		ctx.JSON(statusCode, gin.H{"error": err.Error()})
		return
	}
	validUID := caller.UserID

	if s.Store == nil {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "Firestore store is not configured"})
		return
	}

	reqCtx := ctx.Request.Context()
	fundamentalsProv := s.Fundamentals
	if fundamentalsProv == nil {
		if s.RequireIAP {
			ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "equity fundamentals provider is not configured"})
			return
		}
		fundamentalsProv = market.NewMockFundamentalsProvider(nil)
	}
	snapshot, err := fundamentalsProv.GetFundamentals(reqCtx, ticker)
	if err != nil {
		slog.WarnContext(reqCtx, "failed to retrieve equity fundamentals", "user_id", validUID, "ticker", ticker, "error", err)
		msg := fmt.Sprintf("Could not retrieve fundamentals for %s", ticker)
		ctx.JSON(http.StatusUnprocessableEntity, gin.H{"detail": msg, "error": msg})
		return
	}
	if snapshot.LatestPriceUSD == nil && s.Quotes != nil {
		price, qErr := s.fetchAuthoritativeQuote(reqCtx, validUID, ticker)
		if qErr != nil {
			slog.WarnContext(reqCtx, "no live quote available; DCF verdict will be unknown", "ticker", ticker, "error", qErr)
		} else {
			cp := *snapshot
			cp.LatestPriceUSD = &price
			snapshot = &cp
		}
	}

	assessment := finance.AssessEquity(snapshot, finance.DefaultAssumptions())

	ips, err := s.Store.GetActiveIPS(reqCtx, validUID)
	if err != nil {
		if store.IsNotFound(err) {
			msg := fmt.Sprintf("No active IPS found for user %s; complete goals onboarding first.", validUID)
			ctx.JSON(http.StatusUnprocessableEntity, gin.H{"detail": msg, "error": msg})
			return
		}
		slog.ErrorContext(reqCtx, "failed to load active IPS for equity analysis", "user_id", validUID, "error", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load active IPS"})
		return
	}

	holdings, err := s.Store.GetHoldings(reqCtx, validUID)
	if err != nil {
		if store.IsNotFound(err) {
			msg := fmt.Sprintf("No holdings found for user %s.", validUID)
			ctx.JSON(http.StatusUnprocessableEntity, gin.H{"detail": msg, "error": msg})
			return
		}
		slog.ErrorContext(reqCtx, "failed to load holdings for equity analysis", "user_id", validUID, "error", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load holdings"})
		return
	}

	drift := finance.CalculateDrift(holdings, ips)
	recommendation := finance.Recommend(&assessment, ips, holdings, &drift)

	ctx.JSON(http.StatusOK, gin.H{
		"ticker":         assessment.Ticker,
		"assessment":     assessment,
		"recommendation": recommendation,
	})
}
