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

var usEquityAssetClassSynonyms = map[string]bool{
	"us equity":         true,
	"us_equity":         true,
	"us equities":       true,
	"u.s. equity":       true,
	"u.s. equities":     true,
	"equities (us)":     true,
	"domestic equity":   true,
	"domestic equities": true,
	"us stocks":         true,
}

var intlEquityAssetClassSynonyms = map[string]bool{
	"equities (intl)":        true,
	"intl equity":            true,
	"intl equities":          true,
	"international equity":   true,
	"international_equity":   true,
	"international equities": true,
	"non-us equity":          true,
	"foreign equity":         true,
	"emerging markets":       true,
	"emerging_markets":       true,
}

var globalEquityAssetClassSynonyms = map[string]bool{
	"equity":                 true,
	"equities":               true,
	"equities (us & global)": true,
	"global equity":          true,
	"global equities":        true,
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

// canonicalAssetClass maps common brokerage/IPS display labels to a specific
// canonical bucket, keeping US equity and international equity distinct so
// split IPS bands ("Equities (US)" vs "Equities (Intl)") match unambiguously.
func canonicalAssetClass(name string) string {
	norm := strings.ToLower(strings.TrimSpace(name))
	switch {
	case cashAssetClassSynonyms[norm]:
		return "cash"
	case usEquityAssetClassSynonyms[norm]:
		return "equity_us"
	case intlEquityAssetClassSynonyms[norm]:
		return "equity_intl"
	case globalEquityAssetClassSynonyms[norm]:
		return "equity"
	case bondAssetClassSynonyms[norm]:
		return "bonds"
	default:
		return norm
	}
}

// broadAssetClass collapses equity sub-buckets into "equity" for fallback
// matching when an IPS defines a single combined equity band (e.g. "Equity"
// or "Equities (US & Global)").
func broadAssetClass(canon string) string {
	switch canon {
	case "equity_us", "equity_intl", "equity":
		return "equity"
	default:
		return canon
	}
}

// buildBandNameResolver builds an exact-first, specific-canonical-second,
// unambiguous-broad-canonical-third lookup from asset class labels to declared
// band names. When an IPS defines separate "Equities (US)" and "Equities (Intl)"
// bands, US and international labels resolve unambiguously to their respective
// bands while generic "Equity" remains unmatched instead of collapsing both.
func buildBandNameResolver(names []string) func(string) (string, bool) {
	exact := make(map[string]string, len(names))
	specific := make(map[string]string, len(names))
	specificCount := make(map[string]int, len(names))
	broad := make(map[string]string, len(names))
	broadCount := make(map[string]int, len(names))
	for _, name := range names {
		exact[strings.ToLower(strings.TrimSpace(name))] = name
		spec := canonicalAssetClass(name)
		specific[spec] = name
		specificCount[spec]++
		br := broadAssetClass(spec)
		broad[br] = name
		broadCount[br]++
	}
	return func(assetClass string) (string, bool) {
		norm := strings.ToLower(strings.TrimSpace(assetClass))
		if target, ok := exact[norm]; ok {
			return target, true
		}
		spec := canonicalAssetClass(assetClass)
		if specificCount[spec] == 1 {
			return specific[spec], true
		}
		br := broadAssetClass(spec)
		if broadCount[br] == 1 {
			return broad[br], true
		}
		return "", false
	}
}

// buildIPSBandResolver builds a band lookup from position asset class names to
// the IPS's declared band labels.
func buildIPSBandResolver(bands []contracts.AllocationBand) func(string) (string, bool) {
	names := make([]string, len(bands))
	for i, alloc := range bands {
		names[i] = alloc.AssetClass
	}
	return buildBandNameResolver(names)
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

func computeReconciledTotals(holdings *contracts.HoldingsSnapshot) (totalValue, netCash, computedTotal float64, mismatched bool) {
	var cashAmount float64
	if holdings.CashUSD != nil {
		cashAmount = *holdings.CashUSD
	}
	var cashInPositions, positionsTotal float64
	for _, p := range holdings.Positions {
		positionsTotal += p.MarketValueUSD
		if isCashAssetClass(p.AssetClass) {
			cashInPositions += p.MarketValueUSD
		}
	}

	// Reconcile cash to avoid double-counting when cash appears in both positions and cash_usd.
	netCash = cashAmount
	if cashInPositions > 0 {
		netCash = math.Max(0.0, cashAmount-cashInPositions)
	}
	computedTotal = positionsTotal + netCash

	totalValue = computedTotal
	if holdings.TotalValueUSD != nil {
		reported := *holdings.TotalValueUSD
		denom := math.Max(math.Max(reported, computedTotal), 1.0)
		if math.Abs(reported-computedTotal) > 0.001*denom {
			mismatched = true
		} else {
			totalValue = reported
		}
	}
	return totalValue, netCash, computedTotal, mismatched
}

// CalculateDrift computes portfolio allocation drift against an active InvestmentPolicyStatement.
func CalculateDrift(holdings *contracts.HoldingsSnapshot, ips *contracts.InvestmentPolicyStatement) contracts.DriftReport {
	asOf := formatAsOf(holdings.AsOf)

	totalValue, netCash, computedTotal, mismatched := computeReconciledTotals(holdings)
	if mismatched {
		slog.Warn("holdings total_value_usd disagrees with computed sum; using computed total",
			"reported", *holdings.TotalValueUSD, "computed", computedTotal)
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
