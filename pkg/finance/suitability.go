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
	"strings"
	"time"

	"portfolio-copilot/pkg/contracts"
)

const (
	defaultEquityAssetClass = "Equity"
	strongUpsidePct         = 30.0
)

var suitabilityDisclaimers = []string{
	"Advisory only and not investment advice; you make the final decision.",
	"This does not place a trade — any order still goes through review and your approval.",
}

func confidenceIndex(level contracts.ConfidenceLevel) int {
	switch level {
	case contracts.ConfidenceLow:
		return 0
	case contracts.ConfidenceMedium:
		return 1
	case contracts.ConfidenceHigh:
		return 2
	default:
		return 0
	}
}

func confidenceAt(idx int) contracts.ConfidenceLevel {
	if idx <= 0 {
		return contracts.ConfidenceLow
	}
	if idx == 1 {
		return contracts.ConfidenceMedium
	}
	return contracts.ConfidenceHigh
}

func stepDownConfidence(level contracts.ConfidenceLevel, by int) contracts.ConfidenceLevel {
	return confidenceAt(confidenceIndex(level) - by)
}

func capConfidence(level, ceiling contracts.ConfidenceLevel) contracts.ConfidenceLevel {
	if confidenceIndex(level) <= confidenceIndex(ceiling) {
		return level
	}
	return ceiling
}

func boolPtr(b bool) *bool { return &b }

func findPosition(holdings *contracts.HoldingsSnapshot, ticker string) *contracts.Position {
	for i := range holdings.Positions {
		if strings.EqualFold(holdings.Positions[i].Ticker, ticker) {
			return &holdings.Positions[i]
		}
	}
	return nil
}

func findDriftBand(drift *contracts.DriftReport, assetClass string) *contracts.DriftBandItem {
	if drift == nil {
		return nil
	}
	names := make([]string, len(drift.Bands))
	for i, b := range drift.Bands {
		names[i] = b.AssetClass
	}
	target, ok := buildBandNameResolver(names)(assetClass)
	if !ok {
		return nil
	}
	for i := range drift.Bands {
		if drift.Bands[i].AssetClass == target {
			return &drift.Bands[i]
		}
	}
	return nil
}

// Recommend produces an advisory EquityRecommendation combining a standalone EquityAssessment
// with the user's IPS, holdings, and optional DriftReport.
func Recommend(
	assessment *contracts.EquityAssessment,
	ips *contracts.InvestmentPolicyStatement,
	holdings *contracts.HoldingsSnapshot,
	drift *contracts.DriftReport,
) contracts.EquityRecommendation {
	ticker := strings.ToUpper(assessment.Ticker)
	verdict := assessment.ValuationVerdict
	var upside *float64
	if assessment.DCF != nil {
		upside = assessment.DCF.UpsidePct
	}
	risk := ips.RiskTolerance

	pos := findPosition(holdings, ticker)
	held := pos != nil
	total, _, _, _ := computeReconciledTotals(holdings)
	var currentWeight float64
	if held && total > 0 {
		currentWeight = (pos.MarketValueUSD / total) * 100.0
	}
	concLimit := ips.Constraints.ConcentrationLimitPercent
	headroom := concLimit - currentWeight
	atOrOverLimit := currentWeight >= concLimit

	assetClass := defaultEquityAssetClass
	if held {
		assetClass = pos.AssetClass
	}
	band := findDriftBand(drift, assetClass)
	overAllocated := band != nil && band.CurrentPercent > band.MaxPercent
	underAllocated := band != nil && band.CurrentPercent < band.TargetPercent

	excluded := false
	for _, ex := range ips.Constraints.ExcludedTickers {
		if strings.EqualFold(ex, ticker) {
			excluded = true
			break
		}
	}

	factors := make([]contracts.SuitabilityFactor, 0, 5)
	valDetail := fmt.Sprintf("Standalone valuation verdict is %s", verdict)
	if upside != nil {
		valDetail += fmt.Sprintf(" (%.0f%% DCF upside)", *upside)
	}
	var valFav *bool
	switch verdict {
	case contracts.ValuationVerdictUndervalued:
		valFav = boolPtr(true)
	case contracts.ValuationVerdictOvervalued:
		valFav = boolPtr(false)
	}
	factors = append(factors, contracts.SuitabilityFactor{
		Name:      "valuation",
		Detail:    valDetail,
		Favorable: valFav,
	})

	if held {
		factors = append(factors, contracts.SuitabilityFactor{
			Name:      "concentration",
			Detail:    fmt.Sprintf("You already hold %s at %.1f%% of the portfolio (limit %.0f%%, headroom %.1f%%).", ticker, currentWeight, concLimit, headroom),
			Favorable: boolPtr(!atOrOverLimit),
		})
	} else {
		factors = append(factors, contracts.SuitabilityFactor{
			Name:      "concentration",
			Detail:    fmt.Sprintf("Not currently held; a new position would sit under the %.0f%% limit.", concLimit),
			Favorable: boolPtr(true),
		})
	}

	if band != nil {
		allocFav := underAllocated && !overAllocated
		factors = append(factors, contracts.SuitabilityFactor{
			Name:      "allocation_room",
			Detail:    fmt.Sprintf("%s is at %.1f%% vs target %.1f%% (band %.0f-%.0f%%).", assetClass, band.CurrentPercent, band.TargetPercent, band.MinPercent, band.MaxPercent),
			Favorable: boolPtr(allocFav),
		})
	}

	var riskFav *bool
	if risk != contracts.RiskToleranceModerate {
		riskFav = boolPtr(risk == contracts.RiskToleranceAggressive)
	}
	factors = append(factors, contracts.SuitabilityFactor{
		Name:      "risk_tolerance",
		Detail:    fmt.Sprintf("IPS risk tolerance is %s; single-name concentration adds idiosyncratic risk.", risk),
		Favorable: riskFav,
	})

	conviction := assessment.Confidence
	var direction contracts.RecommendationDirection
	switch {
	case excluded:
		direction = contracts.RecommendationAvoid
		conviction = contracts.ConfidenceHigh
		factors = append(factors, contracts.SuitabilityFactor{
			Name:      "exclusion",
			Detail:    fmt.Sprintf("%s is on the IPS excluded list.", ticker),
			Favorable: boolPtr(false),
		})
	case verdict == contracts.ValuationVerdictOvervalued:
		if held {
			direction = contracts.RecommendationTrim
		} else {
			direction = contracts.RecommendationAvoid
		}
	case verdict == contracts.ValuationVerdictUndervalued:
		if atOrOverLimit || overAllocated {
			direction = contracts.RecommendationHold
			conviction = stepDownConfidence(conviction, 1)
		} else {
			if held {
				direction = contracts.RecommendationAdd
			} else {
				direction = contracts.RecommendationBuy
			}
			if risk == contracts.RiskToleranceConservative {
				conviction = capConfidence(conviction, contracts.ConfidenceMedium)
			} else if risk == contracts.RiskToleranceAggressive && upside != nil && *upside >= strongUpsidePct && underAllocated {
				conviction = contracts.ConfidenceHigh
			}
		}
	case verdict == contracts.ValuationVerdictFairlyValued:
		direction = contracts.RecommendationHold
	default:
		direction = contracts.RecommendationHold
		conviction = contracts.ConfidenceLow
	}

	keyRisks := make([]string, len(assessment.KeyRisks))
	copy(keyRisks, assessment.KeyRisks)
	if (direction == contracts.RecommendationBuy || direction == contracts.RecommendationAdd) && headroom < (concLimit/2.0) {
		keyRisks = append(keyRisks, fmt.Sprintf("Adding would use much of your remaining concentration headroom (%.1f%% to the %.0f%% limit).", headroom, concLimit))
	}
	if verdict == contracts.ValuationVerdictUnknown {
		keyRisks = append(keyRisks, "Valuation could not be computed from available data; treat this as low-confidence.")
	}

	disclaimers := make([]string, len(suitabilityDisclaimers))
	copy(disclaimers, suitabilityDisclaimers)

	return contracts.EquityRecommendation{
		Ticker:                ticker,
		AsOf:                  time.Now().UTC(),
		Direction:             direction,
		Conviction:            conviction,
		Rationale:             buildSuitabilityRationale(ticker, verdict, upside, held, currentWeight, direction, risk),
		ValuationVerdict:      verdict,
		UpsidePct:             upside,
		AssessmentConfidence:  assessment.Confidence,
		AlreadyHeld:           held,
		CurrentWeightPct:      currentWeight,
		ConcentrationLimitPct: &concLimit,
		HeadroomPct:           &headroom,
		SuitabilityFactors:    factors,
		KeyRisks:              keyRisks,
		Disclaimers:           disclaimers,
	}
}

func buildSuitabilityRationale(
	ticker string,
	verdict contracts.ValuationVerdict,
	upside *float64,
	held bool,
	currentWeight float64,
	direction contracts.RecommendationDirection,
	risk contracts.RiskTolerance,
) string {
	val := fmt.Sprintf("%s looks %s", ticker, verdict)
	if upside != nil {
		val += fmt.Sprintf(" (~%.0f%% DCF upside)", *upside)
	}
	holdTxt := "you don't currently hold it"
	if held {
		holdTxt = fmt.Sprintf("you hold %.1f%%", currentWeight)
	}
	return fmt.Sprintf("%s; %s, and your IPS risk tolerance is %s. On balance the suitability-adjusted lean is to %s.", val, holdTxt, risk, direction)
}
