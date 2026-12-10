package finance

import (
	"log/slog"
	"math"
	"strings"
	"time"

	"portfolio-copilot/pkg/contracts"
)

var cashAssetClassSynonyms = map[string]bool{
	"cash":             true,
	"cash reserves":    true,
	"cash_reserves":    true,
	"cash equivalents": true,
	"cash_equivalents": true,
}

func isCashAssetClass(name string) bool {
	return cashAssetClassSynonyms[strings.ToLower(strings.TrimSpace(name))]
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

	valueByClass := make(map[string]float64, len(holdings.Positions)+1)
	for _, p := range holdings.Positions {
		valueByClass[p.AssetClass] += p.MarketValueUSD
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
