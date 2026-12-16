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

package finance

import (
	"fmt"
	"math"
	"strings"

	"portfolio-copilot/pkg/contracts"
)

// ReviewInput groups the action, active IPS, and current holdings evaluated by deterministic IPS rules.
type ReviewInput struct {
	Action   *contracts.ProposedAction
	IPS      *contracts.InvestmentPolicyStatement
	Holdings *contracts.HoldingsSnapshot
}

func strPtr(s string) *string { return &s }

// RuleExcludedTicker verifies the action's ticker is not on IPS constraints.excluded_tickers.
func RuleExcludedTicker(inp ReviewInput) contracts.RuleResult {
	const id = "excluded_ticker"
	const desc = "Ticker must not be in IPS constraints.excluded_tickers"
	for _, ex := range inp.IPS.Constraints.ExcludedTickers {
		if strings.EqualFold(ex, inp.Action.Ticker) {
			return contracts.RuleResult{
				RuleID:      id,
				Description: desc,
				Passed:      false,
				Detail:      strPtr(fmt.Sprintf("%s is in excluded_tickers", inp.Action.Ticker)),
			}
		}
	}
	return contracts.RuleResult{RuleID: id, Description: desc, Passed: true}
}

// RuleExcludedSector verifies the ticker's sector is not on IPS constraints.excluded_sectors.
// Fails closed when excluded_sectors is non-empty and the ticker's sector is Unknown.
func RuleExcludedSector(inp ReviewInput) contracts.RuleResult {
	const id = "excluded_sector"
	const desc = "Sector must not be in IPS constraints.excluded_sectors"
	if len(inp.IPS.Constraints.ExcludedSectors) == 0 {
		return contracts.RuleResult{RuleID: id, Description: desc, Passed: true}
	}
	sector := MockSector(inp.Action.Ticker)
	if sector == "Unknown" {
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      false,
			Detail:      strPtr(fmt.Sprintf("Cannot classify sector for %s; IPS defines excluded_sectors so trade requires manual verification", inp.Action.Ticker)),
		}
	}
	for _, ex := range inp.IPS.Constraints.ExcludedSectors {
		if strings.EqualFold(ex, sector) {
			return contracts.RuleResult{
				RuleID:      id,
				Description: desc,
				Passed:      false,
				Detail:      strPtr(fmt.Sprintf("%s is in excluded sector %s", inp.Action.Ticker, sector)),
			}
		}
	}
	return contracts.RuleResult{RuleID: id, Description: desc, Passed: true}
}

// RuleConcentrationLimit verifies that a BUY will not push a single position above
// IPS constraints.concentration_limit_percent. SELLs always pass because they reduce exposure.
func RuleConcentrationLimit(inp ReviewInput) contracts.RuleResult {
	const id = "concentration_limit"
	const desc = "Resulting position must be at/below concentration_limit_percent"
	total, _, _, _ := computeReconciledTotals(inp.Holdings)
	if total <= 0 {
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      false,
			Detail:      strPtr("Portfolio total value is 0; cannot evaluate concentration."),
		}
	}
	if inp.Action.Side != contracts.ActionSideBuy {
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      true,
			Detail:      strPtr(fmt.Sprintf("%s sell reduces the position; concentration ceiling applies to buys only.", inp.Action.Ticker)),
		}
	}

	var currentVal float64
	for _, p := range inp.Holdings.Positions {
		if strings.EqualFold(p.Ticker, inp.Action.Ticker) {
			currentVal += p.MarketValueUSD
		}
	}
	if inp.Action.EstimatedValueUSD == nil || *inp.Action.EstimatedValueUSD <= 0 {
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      false,
			Detail:      strPtr("Missing or non-positive estimated_value_usd; cannot evaluate concentration."),
		}
	}
	tradeVal := *inp.Action.EstimatedValueUSD
	pct := ((currentVal + tradeVal) / total) * 100.0
	limit := inp.IPS.Constraints.ConcentrationLimitPercent
	if pct > limit {
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      false,
			Detail:      strPtr(fmt.Sprintf("Resulting %s position would be %.2f%% (limit %g%%)", inp.Action.Ticker, pct, limit)),
		}
	}
	return contracts.RuleResult{RuleID: id, Description: desc, Passed: true}
}

// RuleAllocationBandDirection rejects buys into already over-allocated asset classes,
// sells from already under-allocated asset classes, and trades whose projected
// post-trade weight would breach the IPS [MinPercent, MaxPercent] band.
func RuleAllocationBandDirection(inp ReviewInput) contracts.RuleResult {
	const id = "allocation_band_direction"
	const desc = "Trade must move asset class toward IPS target band, not away"
	pos := findPosition(inp.Holdings, inp.Action.Ticker)
	assetClass := ""
	if pos != nil && strings.TrimSpace(pos.AssetClass) != "" {
		assetClass = pos.AssetClass
	} else {
		assetClass = inferAssetClassForTicker(inp.Action.Ticker)
	}
	if assetClass == "" {
		if inp.Action.Side == contracts.ActionSideBuy {
			return contracts.RuleResult{
				RuleID:      id,
				Description: desc,
				Passed:      false,
				Detail:      strPtr(fmt.Sprintf("Cannot classify asset class for %s; allocation band direction fails closed for unclassified buys.", inp.Action.Ticker)),
			}
		}
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      true,
			Detail:      strPtr(fmt.Sprintf("%s is a new position with unclassified asset class; direction rule not applicable.", inp.Action.Ticker)),
		}
	}
	drift := CalculateDrift(inp.Holdings, inp.IPS)
	band := findDriftBand(&drift, assetClass)
	if band == nil {
		if len(inp.IPS.TargetAllocation) > 0 && inp.Action.Side == contracts.ActionSideBuy {
			return contracts.RuleResult{
				RuleID:      id,
				Description: desc,
				Passed:      false,
				Detail:      strPtr(fmt.Sprintf("Asset class %s is not in IPS target allocation bands; allocation band direction fails closed for unclassified buys.", assetClass)),
			}
		}
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      true,
			Detail:      strPtr(fmt.Sprintf("Asset class %s isn't in IPS bands; direction rule not applicable.", assetClass)),
		}
	}
	total, _, _, _ := computeReconciledTotals(inp.Holdings)
	tradeVal := estimatedTradeValueUSD(inp.Action, pos)
	if msg := bandDirectionViolation(band, inp.Action.Side, tradeVal, total); msg != "" {
		return contracts.RuleResult{RuleID: id, Description: desc, Passed: false, Detail: strPtr(msg)}
	}
	return contracts.RuleResult{RuleID: id, Description: desc, Passed: true}
}

func bandDirectionViolation(band *contracts.DriftBandItem, side contracts.ActionSide, tradeVal, total float64) string {
	const bandEps = 1e-9
	switch side {
	case contracts.ActionSideBuy:
		if band.CurrentPercent > band.MaxPercent {
			return fmt.Sprintf("Cannot BUY into %s which is already over-allocated at %.2f%% (max %g%%)", band.AssetClass, band.CurrentPercent, band.MaxPercent)
		}
		if total > 0 && tradeVal > 0 {
			projected := band.CurrentPercent + (tradeVal/total)*100.0
			if projected > band.MaxPercent+bandEps {
				return fmt.Sprintf("Cannot BUY into %s: projected allocation %.2f%% exceeds max %g%% (current %.2f%%)", band.AssetClass, projected, band.MaxPercent, band.CurrentPercent)
			}
		}
	case contracts.ActionSideSell:
		if band.CurrentPercent < band.MinPercent {
			return fmt.Sprintf("Cannot SELL from %s which is already under-allocated at %.2f%% (min %g%%)", band.AssetClass, band.CurrentPercent, band.MinPercent)
		}
		if total > 0 && tradeVal > 0 {
			projected := math.Max(0.0, band.CurrentPercent-(tradeVal/total)*100.0)
			if projected < band.MinPercent-bandEps {
				return fmt.Sprintf("Cannot SELL from %s: projected allocation %.2f%% falls below min %g%% (current %.2f%%)", band.AssetClass, projected, band.MinPercent, band.CurrentPercent)
			}
		}
	}
	return ""
}

func estimatedTradeValueUSD(action *contracts.ProposedAction, pos *contracts.Position) float64 {
	if action.EstimatedValueUSD != nil && *action.EstimatedValueUSD > 0 {
		return *action.EstimatedValueUSD
	}
	if action.Quantity > 0 {
		if action.EstimatedPriceUSD != nil && *action.EstimatedPriceUSD > 0 {
			return action.Quantity * *action.EstimatedPriceUSD
		}
		if action.LimitPriceUSD != nil && *action.LimitPriceUSD > 0 {
			return action.Quantity * *action.LimitPriceUSD
		}
		if pos != nil && pos.Quantity > 0 && pos.MarketValueUSD > 0 {
			return action.Quantity * (pos.MarketValueUSD / pos.Quantity)
		}
	}
	return 0
}

func inferAssetClassForTicker(ticker string) string {
	sym := strings.ToUpper(strings.TrimSpace(ticker))
	if sym == "" {
		return ""
	}
	sector := MockSector(sym)
	switch sector {
	case "Fixed Income":
		return "Fixed Income"
	case "International Equity", "Emerging Markets":
		return "Equities (Intl)"
	case "Unknown":
		if isEquityLikeTicker(sym) {
			return "US Equity"
		}
		return ""
	default:
		return "US Equity"
	}
}

// isEquityLikeTicker reports whether an upper-cased, trimmed symbol matches a
// standard US equity/ETF ticker (1-5 ASCII letters with an optional 1-2 letter
// share-class suffix such as BRK.B or BRK-B).
func isEquityLikeTicker(sym string) bool {
	if sym == "" || strings.Contains(sym, "/") {
		return false
	}
	base, suffix, hasSep := sym, "", false
	if idx := strings.IndexAny(sym, ".-"); idx >= 0 {
		base, suffix, hasSep = sym[:idx], sym[idx+1:], true
	}
	if len(base) < 1 || len(base) > 5 || !isAllASCIIUpper(base) {
		return false
	}
	if hasSep && (len(suffix) < 1 || len(suffix) > 2 || !isAllASCIIUpper(suffix)) {
		return false
	}
	return true
}

func isAllASCIIUpper(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return len(s) > 0
}

// RuleIPSVersionCurrent verifies ProposedAction references the active IPS ID and version.
func RuleIPSVersionCurrent(inp ReviewInput) contracts.RuleResult {
	const id = "ips_version_current"
	const desc = "ProposedAction must reference the currently active IPS version"
	ref := inp.Action.IPSVersionReferenced
	if ref.IPSID != inp.IPS.IPSID || ref.Version != inp.IPS.Version {
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      false,
			Detail:      strPtr(fmt.Sprintf("Action referenced IPS %s v%d, but current active is %s v%d", ref.IPSID, ref.Version, inp.IPS.IPSID, inp.IPS.Version)),
		}
	}
	return contracts.RuleResult{RuleID: id, Description: desc, Passed: true}
}

var allRules = []func(ReviewInput) contracts.RuleResult{
	RuleExcludedTicker,
	RuleExcludedSector,
	RuleConcentrationLimit,
	RuleAllocationBandDirection,
	RuleIPSVersionCurrent,
}

// CheckAllRules executes every deterministic IPS rule in stable order.
func CheckAllRules(inp ReviewInput) []contracts.RuleResult {
	results := make([]contracts.RuleResult, 0, len(allRules))
	for _, fn := range allRules {
		results = append(results, fn(inp))
	}
	return results
}

// ComputeRequiresHumanApproval returns true if overallPass is false or the trade exceeds
// the IPS dollar or portfolio-percentage approval thresholds.
func ComputeRequiresHumanApproval(inp ReviewInput, overallPass bool) bool {
	if !overallPass {
		return true
	}
	var tradeVal float64
	if inp.Action.EstimatedValueUSD != nil {
		tradeVal = *inp.Action.EstimatedValueUSD
	}
	if inp.IPS.ApprovalRequiredAboveUSD != nil && tradeVal > *inp.IPS.ApprovalRequiredAboveUSD {
		return true
	}
	if inp.IPS.ApprovalRequiredAbovePercent != nil {
		total, _, _, _ := computeReconciledTotals(inp.Holdings)
		if total > 0 && (tradeVal/total*100.0) > *inp.IPS.ApprovalRequiredAbovePercent {
			return true
		}
	}
	return false
}
