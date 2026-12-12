package finance

import (
	"log/slog"
	"math"
	"strings"
	"time"

	"portfolio-copilot/pkg/contracts"
)

var cashAssetClassSynonyms = map[string]bool{
	"cash":               true,
	"cash reserves":      true,
	"cash_reserves":      true,
	"cash equivalents":   true,
	"cash_equivalents":   true,
	"cash & equivalents": true,
	"cash/equiv":         true,
	"money market":       true,
	"money_market":       true,
}

var equityAssetClassSynonyms = map[string]bool{
	"equity":                 true,
	"equities":               true,
	"us equity":              true,
	"us equities":            true,
	"equities (us & global)": true,
	"equities (us)":          true,
	"equities (intl)":        true,
	"stocks":                 true,
	"stock":                  true,
}

var bondAssetClassSynonyms = map[string]bool{
	"bond":                 true,
	"bonds":                true,
	"fixed income":         true,
	"fixed_income":         true,
	"fixed income (bonds)": true,
}

func isCashAssetClass(name string) bool {
	return cashAssetClassSynonyms[strings.ToLower(strings.TrimSpace(name))]
}

// canonicalAssetClass maps common brokerage/IPS display labels to a canonical
// asset-class bucket so holdings labeled "Equity" or "Bonds" align with IPS
// bands labeled "Equities (US & Global)" or "Fixed Income (Bonds)".
func canonicalAssetClass(name string) string {
	norm := strings.ToLower(strings.TrimSpace(name))
	switch {
	case cashAssetClassSynonyms[norm]:
		return "cash"
	case equityAssetClassSynonyms[norm]:
		return "equity"
	case bondAssetClassSynonyms[norm]:
		return "bonds"
	default:
		return norm
	}
}

// buildIPSBandResolver builds an exact-first, unambiguous-canonical-fallback
// lookup from position asset class names to the IPS's declared band labels.
// When an IPS defines multiple bands in the same canonical bucket (for example,
// separate "Equities (US)" and "Equities (Intl)" bands), canonical fallback is
// disabled for that bucket so positions are never assigned ambiguously.
func buildIPSBandResolver(bands []contracts.AllocationBand) func(string) (string, bool) {
	exact := make(map[string]string, len(bands))
	canonical := make(map[string]string, len(bands))
	canonicalCount := make(map[string]int, len(bands))
	for _, alloc := range bands {
		exact[strings.ToLower(strings.TrimSpace(alloc.AssetClass))] = alloc.AssetClass
		canon := canonicalAssetClass(alloc.AssetClass)
		canonical[canon] = alloc.AssetClass
		canonicalCount[canon]++
	}
	return func(assetClass string) (string, bool) {
		norm := strings.ToLower(strings.TrimSpace(assetClass))
		if target, ok := exact[norm]; ok {
			return target, true
		}
		canon := canonicalAssetClass(assetClass)
		if canonicalCount[canon] == 1 {
			return canonical[canon], true
		}
		return "", false
	}
}

func formatAsOf(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func portfolioTotalValue(holdings *contracts.HoldingsSnapshot) float64 {
	if holdings.TotalValueUSD != nil {
		return *holdings.TotalValueUSD
	}
	var sum float64
	for _, p := range holdings.Positions {
		sum += p.MarketValueUSD
	}
	if holdings.CashUSD != nil {
		sum += *holdings.CashUSD
	}
	return sum
}

// CalculateDrift computes portfolio allocation drift against an active InvestmentPolicyStatement.
func CalculateDrift(holdings *contracts.HoldingsSnapshot, ips *contracts.InvestmentPolicyStatement) contracts.DriftReport {
	asOf := formatAsOf(holdings.AsOf)

	var cashAmount float64
	if holdings.CashUSD != nil {
		cashAmount = *holdings.CashUSD
	}
	var cashInPositions float64
	var positionsTotal float64
	for _, p := range holdings.Positions {
		positionsTotal += p.MarketValueUSD
		if isCashAssetClass(p.AssetClass) {
			cashInPositions += p.MarketValueUSD
		}
	}

	// Reconcile cash to avoid double-counting when cash appears in both positions and cash_usd.
	netCash := cashAmount
	if cashInPositions > 0 {
		netCash = math.Max(0.0, cashAmount-cashInPositions)
	}
	computedTotal := positionsTotal + netCash

	totalValue := computedTotal
	if holdings.TotalValueUSD != nil {
		reported := *holdings.TotalValueUSD
		denom := math.Max(math.Max(reported, computedTotal), 1.0)
		if math.Abs(reported-computedTotal) > 0.001*denom {
			slog.Warn("holdings total_value_usd disagrees with computed sum; using computed total",
				"reported", reported, "computed", computedTotal)
		} else {
			totalValue = reported
		}
	}

	if totalValue == 0 {
		entries := make([]contracts.DriftBandItem, 0, len(ips.TargetAllocation))
		for _, alloc := range ips.TargetAllocation {
			inBand := alloc.MinPercent <= 0.0 && 0.0 <= alloc.MaxPercent
			var driftAmount float64
			if !inBand && alloc.MinPercent > 0 {
				driftAmount = alloc.MinPercent
			}
			entries = append(entries, contracts.DriftBandItem{
				AssetClass:         alloc.AssetClass,
				CurrentPercent:     0.0,
				TargetPercent:      alloc.TargetPercent,
				MinPercent:         alloc.MinPercent,
				MaxPercent:         alloc.MaxPercent,
				InBand:             inBand,
				DriftAmountPercent: driftAmount,
			})
		}
		return contracts.DriftReport{
			UserID:               holdings.UserID,
			AsOf:                 asOf,
			Bands:                entries,
			UnclassifiedValueUSD: 0.0,
			RebalanceRecommended: false,
			HasActiveIPS:         true,
		}
	}

	resolveBand := buildIPSBandResolver(ips.TargetAllocation)

	valueByClass := make(map[string]float64, len(holdings.Positions)+1)
	for _, p := range holdings.Positions {
		if targetBand, ok := resolveBand(p.AssetClass); ok {
			valueByClass[targetBand] += p.MarketValueUSD
		} else {
			valueByClass[p.AssetClass] += p.MarketValueUSD
		}
	}

	cashMapped := false
	if netCash > 0 {
		for _, alloc := range ips.TargetAllocation {
			if isCashAssetClass(alloc.AssetClass) {
				valueByClass[alloc.AssetClass] += netCash
				cashMapped = true
				break
			}
		}
	}

	var unclassified float64
	if !cashMapped && netCash > 0 {
		unclassified += netCash
	}

	ipsClasses := make(map[string]bool, len(ips.TargetAllocation))
	for _, alloc := range ips.TargetAllocation {
		ipsClasses[alloc.AssetClass] = true
	}

	var driftThreshold *float64
	if ips.RebalancingRules != nil && ips.RebalancingRules.DriftThresholdPercent != nil {
		driftThreshold = ips.RebalancingRules.DriftThresholdPercent
	}

	entries := make([]contracts.DriftBandItem, 0, len(ips.TargetAllocation))
	rebalanceRecommended := false
	for _, alloc := range ips.TargetAllocation {
		val := valueByClass[alloc.AssetClass]
		currentPct := (val / totalValue) * 100.0
		inBand := alloc.MinPercent <= currentPct && currentPct <= alloc.MaxPercent
		var driftAmount float64
		if !inBand {
			if currentPct < alloc.MinPercent {
				driftAmount = math.Max(0.0, alloc.MinPercent-currentPct)
			} else {
				driftAmount = math.Max(0.0, currentPct-alloc.MaxPercent)
			}
		}
		if driftThreshold != nil && driftAmount >= *driftThreshold {
			rebalanceRecommended = true
		}
		entries = append(entries, contracts.DriftBandItem{
			AssetClass:         alloc.AssetClass,
			CurrentPercent:     currentPct,
			TargetPercent:      alloc.TargetPercent,
			MinPercent:         alloc.MinPercent,
			MaxPercent:         alloc.MaxPercent,
			InBand:             inBand,
			DriftAmountPercent: driftAmount,
		})
	}

	for ac, val := range valueByClass {
		if !ipsClasses[ac] {
			unclassified += val
		}
	}

	return contracts.DriftReport{
		UserID:               holdings.UserID,
		AsOf:                 asOf,
		Bands:                entries,
		UnclassifiedValueUSD: unclassified,
		RebalanceRecommended: rebalanceRecommended,
		HasActiveIPS:         true,
	}
}
