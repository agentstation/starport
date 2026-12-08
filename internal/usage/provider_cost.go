package usage

import "math"

// providerCostMismatchPercent is the largest difference, in percent of
// Starport's cost, that is not a mismatch.
const providerCostMismatchPercent = 1

// ProviderCostMismatch compares the provider-reported cost with Starport's cost
// of the same provider call. It returns Starport's figure and reports a
// mismatch when the two differ by more than 1% of Starport's figure.
//
// Starport's figure is Cost without ExtractionCost, because a document read
// is a separate call to a recognition provider that the reported cost does
// not include. When Cost or ProviderReportedCost is absent, or the two are in
// different currencies, nothing is compared and no mismatch is reported. When
// Starport's figure is zero, any reported cost above zero is a mismatch.
func (r Record) ProviderCostMismatch() (starportNanoUSD int64, mismatch bool) {
	if r.Cost == nil {
		return 0, false
	}
	starportNanoUSD = r.Cost.NanoUSD
	if r.ExtractionCost != nil {
		starportNanoUSD = max(starportNanoUSD-r.ExtractionCost.NanoUSD, 0)
	}
	reported := r.ProviderReportedCost
	if reported == nil || reported.Currency != r.Cost.Currency || reported.NanoUSD < 0 || starportNanoUSD < 0 {
		return starportNanoUSD, false
	}
	// Both figures are non-negative, so the difference cannot overflow.
	difference := reported.NanoUSD - starportNanoUSD
	if difference < 0 {
		difference = -difference
	}
	if difference > math.MaxInt64/100 {
		return starportNanoUSD, true
	}
	return starportNanoUSD, difference*100 > starportNanoUSD*providerCostMismatchPercent
}
