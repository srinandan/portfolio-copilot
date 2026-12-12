package finance

import (
	"fmt"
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
	total := portfolioTotalValue(inp.Holdings)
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
			currentVal = p.MarketValueUSD
			break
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

// RuleAllocationBandDirection rejects buys into already over-allocated asset classes
// and sells from already under-allocated asset classes.
func RuleAllocationBandDirection(inp ReviewInput) contracts.RuleResult {
	const id = "allocation_band_direction"
	const desc = "Trade must move asset class toward IPS target band, not away"
	assetClass := ""
	if pos := findPosition(inp.Holdings, inp.Action.Ticker); pos != nil {
		assetClass = pos.AssetClass
	} else {
		assetClass = inferAssetClassForTicker(inp.Action.Ticker)
	}
	if assetClass == "" {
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
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      true,
			Detail:      strPtr(fmt.Sprintf("Asset class %s isn't in IPS bands; direction rule not applicable.", assetClass)),
		}
	}
	if inp.Action.Side == contracts.ActionSideBuy && band.CurrentPercent > band.MaxPercent {
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      false,
			Detail:      strPtr(fmt.Sprintf("Cannot BUY into %s which is already over-allocated at %.2f%% (max %g%%)", assetClass, band.CurrentPercent, band.MaxPercent)),
		}
	}
	if inp.Action.Side == contracts.ActionSideSell && band.CurrentPercent < band.MinPercent {
		return contracts.RuleResult{
			RuleID:      id,
			Description: desc,
			Passed:      false,
			Detail:      strPtr(fmt.Sprintf("Cannot SELL from %s which is already under-allocated at %.2f%% (min %g%%)", assetClass, band.CurrentPercent, band.MinPercent)),
		}
	}
	return contracts.RuleResult{RuleID: id, Description: desc, Passed: true}
}

func inferAssetClassForTicker(ticker string) string {
	sector := MockSector(ticker)
	switch sector {
	case "Unknown":
		return ""
	case "Fixed Income":
		return "Fixed Income"
	case "International Equity", "Emerging Markets":
		return "Equities (Intl)"
	default:
		return "US Equity"
	}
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
		total := portfolioTotalValue(inp.Holdings)
		if total > 0 && (tradeVal/total*100.0) > *inp.IPS.ApprovalRequiredAbovePercent {
			return true
		}
	}
	return false
}
