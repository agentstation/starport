package usage

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A provider can state what it charged for a call. That figure is not the
// bill, but when it differs from Starport's own cost by more than 1% a price
// in the catalog or a charge rule is likely wrong, and an operator must see it.

func usd(nanoUSD int64) *Cost {
	return &Cost{NanoUSD: nanoUSD, Currency: "USD"}
}

func TestProviderCostMismatchIsMoreThanOnePercentOfStarportsCost(t *testing.T) {
	cases := []struct {
		name       string
		cost       *Cost
		extraction *Cost
		reported   *Cost
		starport   int64
		mismatch   bool
	}{
		{name: "equal figures", cost: usd(347_500), reported: usd(347_500), starport: 347_500},
		{name: "exactly 1% above", cost: usd(1_000_000), reported: usd(1_010_000), starport: 1_000_000},
		{name: "exactly 1% below", cost: usd(1_000_000), reported: usd(990_000), starport: 1_000_000},
		{name: "above 1% over", cost: usd(1_000_000), reported: usd(1_010_001), starport: 1_000_000, mismatch: true},
		{name: "above 1% under", cost: usd(1_000_000), reported: usd(989_999), starport: 1_000_000, mismatch: true},
		{name: "free call the provider charged", cost: usd(0), reported: usd(1), starport: 0, mismatch: true},
		{name: "free call the provider did not charge", cost: usd(0), reported: usd(0), starport: 0},
		{name: "Starport has no cost", reported: usd(347_500)},
		{name: "provider stated no cost", cost: usd(347_500), starport: 347_500},
		{
			name:     "figures in different currencies are not compared",
			cost:     &Cost{NanoUSD: 347_500, Currency: "EUR"},
			reported: usd(900_000),
			starport: 347_500,
		},
		{
			name:       "document read is not part of the provider call",
			cost:       usd(60_347_500),
			extraction: usd(60_000_000),
			reported:   usd(347_500),
			starport:   347_500,
		},
		{
			name:     "reported cost far beyond any ratio",
			cost:     usd(1),
			reported: usd(9_223_372_036_854_775_807),
			starport: 1,
			mismatch: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := Record{Cost: tc.cost, ExtractionCost: tc.extraction, ProviderReportedCost: tc.reported}
			starport, mismatch := record.ProviderCostMismatch()
			require.Equal(t, tc.mismatch, mismatch)
			require.Equal(t, tc.starport, starport)
		})
	}
}
