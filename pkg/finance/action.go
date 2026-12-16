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

// KnownSectorMap maps well-known tickers to their sector for deterministic constraint checks.
var KnownSectorMap = map[string]string{
	"XOM":  "Energy",
	"CVX":  "Energy",
	"JPM":  "Financials",
	"GS":   "Financials",
	"AAPL": "Technology",
	"MSFT": "Technology",
	"TSLA": "Consumer Cyclical",
	"NVDA": "Technology",
	"VOO":  "Broad Market",
	"SPY":  "Broad Market",
	"VTI":  "Broad Market",
	"IVV":  "Broad Market",
	"QQQ":  "Technology",
	"VXUS": "International Equity",
	"VEA":  "International Equity",
	"VWO":  "Emerging Markets",
	"BND":  "Fixed Income",
	"AGG":  "Fixed Income",
	"TLT":  "Fixed Income",
}

// MockQuote returns deterministic prices for offline testing and fallback.
func MockQuote(ticker string) float64 {
	switch strings.ToUpper(ticker) {
	case "AAPL":
		return 150.0
	case "TSLA":
		return 200.0
	case "NVDA":
		return 100.0
	default:
		return 100.0
	}
}

// MockSector returns a ticker's sector from KnownSectorMap or "Unknown".
func MockSector(ticker string) string {
	if s, ok := KnownSectorMap[strings.ToUpper(ticker)]; ok {
		return s
	}
	return "Unknown"
}

// RequestedTrade specifies an explicit user-requested order for drafting.
type RequestedTrade struct {
	Ticker   string               `json:"ticker"`
	Side     contracts.ActionSide `json:"side"`
	Quantity float64              `json:"quantity"`
}

// DraftAction holds the deterministic trade details computed before wrapping into a ProposedAction.
type DraftAction struct {
	Ticker            string               `json:"ticker"`
	Side              contracts.ActionSide `json:"side"`
	Quantity          float64              `json:"quantity"`
	OrderType         contracts.OrderType  `json:"order_type"`
	EstimatedPriceUSD float64              `json:"estimated_price_usd"`
	EstimatedValueUSD float64              `json:"estimated_value_usd"`
	Rationale         string               `json:"rationale"`
}

// CalculateDraftAction computes a compliant rebalance or user-requested draft trade.
// Returns (nil, nil) if no action is warranted. Returns an error if constraints are violated
// or no single position can cover a required rebalance trim.
func CalculateDraftAction(
	drift *contracts.DriftReport,
	requested *RequestedTrade,
	holdings *contracts.HoldingsSnapshot,
	ips *contracts.InvestmentPolicyStatement,
	quoteFn func(string) float64,
	sectorFn func(string) string,
) (*DraftAction, error) {
	if quoteFn == nil {
		quoteFn = MockQuote
	}
	if sectorFn == nil {
		sectorFn = MockSector
	}

	rebalanceRecommended := drift != nil && drift.RebalanceRecommended
	if !rebalanceRecommended && requested == nil {
		return nil, nil
	}

	totalValue, _, _, _ := computeReconciledTotals(holdings)
	if totalValue <= 0 {
		return nil, nil
	}

	var draft *DraftAction
	isDirect := requested != nil
	if isDirect {
		var err error
		draft, err = buildDirectDraft(requested, quoteFn)
		if err != nil {
			return nil, err
		}
	} else {
		var err error
		draft, err = buildDriftTrimDraft(holdings, ips, totalValue, quoteFn)
		if err != nil || draft == nil {
			return nil, err
		}
	}

	if err := checkDraftConstraints(draft, isDirect, holdings, ips, totalValue, sectorFn); err != nil {
		return nil, err
	}
	return draft, nil
}

func buildDirectDraft(req *RequestedTrade, quoteFn func(string) float64) (*DraftAction, error) {
	side := contracts.ActionSide(strings.ToLower(string(req.Side)))
	if side != contracts.ActionSideBuy && side != contracts.ActionSideSell {
		return nil, fmt.Errorf("invalid trade side: %q", req.Side)
	}
	qty := req.Quantity
	if qty <= 0 {
		qty = 1.0
	}
	price := quoteFn(req.Ticker)
	if price <= 0 {
		return nil, fmt.Errorf("invalid quote price (%g) for %s", price, req.Ticker)
	}
	return &DraftAction{
		Ticker:            req.Ticker,
		Side:              side,
		Quantity:          qty,
		OrderType:         contracts.OrderTypeMarket,
		EstimatedPriceUSD: price,
		EstimatedValueUSD: qty * price,
		Rationale:         fmt.Sprintf("User requested to %s %g shares of %s", side, qty, req.Ticker),
	}, nil
}

func buildDriftTrimDraft(
	holdings *contracts.HoldingsSnapshot,
	ips *contracts.InvestmentPolicyStatement,
	totalValue float64,
	quoteFn func(string) float64,
) (*DraftAction, error) {
	resolveBand := buildIPSBandResolver(ips.TargetAllocation)

	acValues := make(map[string]float64, len(holdings.Positions))
	for _, p := range holdings.Positions {
		if targetBand, ok := resolveBand(p.AssetClass); ok {
			acValues[targetBand] += p.MarketValueUSD
		} else {
			acValues[p.AssetClass] += p.MarketValueUSD
		}
	}

	var overAC string
	var trimUSD, targetPct float64
	for _, alloc := range ips.TargetAllocation {
		val := acValues[alloc.AssetClass]
		pct := (val / totalValue) * 100.0
		if pct > alloc.MaxPercent {
			overAC = alloc.AssetClass
			targetPct = alloc.TargetPercent
			trimUSD = val - (targetPct/100.0)*totalValue
			break
		}
	}
	if overAC == "" || trimUSD <= 0 {
		return nil, nil
	}

	var largest *contracts.Position
	for i := range holdings.Positions {
		p := &holdings.Positions[i]
		targetBand, ok := resolveBand(p.AssetClass)
		if ok && targetBand == overAC && (largest == nil || p.MarketValueUSD > largest.MarketValueUSD) {
			largest = p
		}
	}
	if largest == nil {
		return nil, nil
	}

	price := quoteFn(largest.Ticker)
	if price <= 0 {
		return nil, fmt.Errorf("invalid quote price (%g) for %s", price, largest.Ticker)
	}
	qtyToSell := trimUSD / price
	if qtyToSell > largest.Quantity {
		return nil, fmt.Errorf(
			"no single position in %s has enough market value to complete the trim to target_percent: trim needed $%.2f, largest available (%s) $%.2f",
			overAC, trimUSD, largest.Ticker, largest.MarketValueUSD,
		)
	}

	roundedQty := math.Round(qtyToSell*100) / 100
	return &DraftAction{
		Ticker:            largest.Ticker,
		Side:              contracts.ActionSideSell,
		Quantity:          qtyToSell,
		OrderType:         contracts.OrderTypeMarket,
		EstimatedPriceUSD: price,
		EstimatedValueUSD: trimUSD,
		Rationale:         fmt.Sprintf("Trimming %s by %g shares to bring %s back to exactly %g%%", largest.Ticker, roundedQty, overAC, targetPct),
	}, nil
}

func checkDraftConstraints(
	draft *DraftAction,
	isDirect bool,
	holdings *contracts.HoldingsSnapshot,
	ips *contracts.InvestmentPolicyStatement,
	totalValue float64,
	sectorFn func(string) string,
) error {
	for _, ex := range ips.Constraints.ExcludedTickers {
		if strings.EqualFold(ex, draft.Ticker) {
			return fmt.Errorf("drafting failed: %s is in excluded_tickers", draft.Ticker)
		}
	}

	if len(ips.Constraints.ExcludedSectors) > 0 {
		sector := sectorFn(draft.Ticker)
		if sector == "Unknown" {
			return fmt.Errorf("drafting failed: cannot classify sector for %s with active excluded_sectors constraint", draft.Ticker)
		}
		for _, ex := range ips.Constraints.ExcludedSectors {
			if strings.EqualFold(ex, sector) {
				return fmt.Errorf("drafting failed: %s is in excluded_sectors (%s)", draft.Ticker, sector)
			}
		}
	}

	var currentVal float64
	for _, p := range holdings.Positions {
		if strings.EqualFold(p.Ticker, draft.Ticker) {
			currentVal += p.MarketValueUSD
		}
	}

	limit := ips.Constraints.ConcentrationLimitPercent
	switch {
	case draft.Side == contracts.ActionSideBuy:
		newPct := ((currentVal + draft.EstimatedValueUSD) / totalValue) * 100.0
		if newPct > limit {
			return fmt.Errorf("drafting failed: buying %s would push position to %.2f%%, exceeding concentration limit of %g%%", draft.Ticker, newPct, limit)
		}
	case isDirect && draft.Side == contracts.ActionSideSell:
		newVal := math.Max(0.0, currentVal-draft.EstimatedValueUSD)
		newPct := (newVal / totalValue) * 100.0
		if newPct > limit {
			return fmt.Errorf("drafting failed: trade in %s results in position concentration of %.2f%%, exceeding concentration limit of %g%%", draft.Ticker, newPct, limit)
		}
	}
	return nil
}
