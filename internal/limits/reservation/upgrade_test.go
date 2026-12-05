package reservation

import (
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

const upgradeTestOperation = "su4b-fixture"

var upgradeTestAt = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func upgradeTestHistory(t *testing.T, meter Meter) string {
	t.Helper()
	id, err := UpgradeHistoryID(upgradeTestOperation, meter)
	require.NoError(t, err)
	return id
}

// upgradeTestInputs gives one holder of each scope and the openings of the
// fixture day, week, and month, with openings that the conversion drops.
func upgradeTestInputs(t *testing.T) ([]UpgradeHolder, []UpgradeOpening) {
	t.Helper()
	accountSpend := Meter{Scope: limits.ScopeAccount, Holder: "acct-alpha", Dimension: limits.DimensionSpend, Interval: limits.IntervalMonth}
	accountTokens := Meter{Scope: limits.ScopeAccount, Holder: "acct-alpha", Dimension: limits.DimensionTokens, Interval: limits.IntervalDay}
	keySpend := Meter{Scope: limits.ScopeKey, Holder: "alpha-key", Dimension: limits.DimensionSpend, Interval: limits.IntervalDay}
	teamSpend := Meter{Scope: limits.ScopeTeam, Holder: "team-alpha", Dimension: limits.DimensionSpend, Interval: limits.IntervalMonth}
	holders := []UpgradeHolder{
		{Scope: limits.ScopeAccount, ID: "acct-alpha", Budgets: []UpgradeBudget{
			{Dimension: limits.DimensionSpend, Interval: limits.IntervalMonth, HistoryID: upgradeTestHistory(t, accountSpend)},
			{Dimension: limits.DimensionTokens, Interval: limits.IntervalDay, HistoryID: upgradeTestHistory(t, accountTokens)},
		}},
		{Scope: limits.ScopeAccount, ID: "default"},
		{Scope: limits.ScopeKey, ID: "alpha-key", Budgets: []UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: limits.IntervalDay, HistoryID: upgradeTestHistory(t, keySpend)}}},
		{Scope: limits.ScopeTeam, ID: "team-alpha", Budgets: []UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: limits.IntervalMonth, HistoryID: upgradeTestHistory(t, teamSpend)}}},
	}
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	openings := []UpgradeOpening{
		{Meter: accountSpend, Start: month, Consumed: 36012000},
		{Meter: accountTokens, Start: day, Consumed: 90},
		{Meter: keySpend, Start: day, Consumed: 36009000},
		// An earlier window and a meter without a budget are dropped.
		{Meter: accountSpend, Start: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), Consumed: 7},
		{Meter: Meter{Scope: limits.ScopeAccount, Holder: "acct-alpha", Dimension: limits.DimensionSpend, Interval: limits.IntervalWeek}, Start: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), Consumed: 36012000},
	}
	return holders, openings
}

func TestUpgradeBudgetsMatchesEstablishWindow(t *testing.T) {
	holders, openings := upgradeTestInputs(t)
	records, err := UpgradeBudgets(holders, openings, upgradeTestAt, upgradeTestOperation)
	require.NoError(t, err)
	// Four holders, four budgets with a head and a window, one team receipt.
	require.Len(t, records, 4+2*4+1)
	byKey := map[string]storage.TransferRecord{}
	for _, record := range records {
		require.True(t, strings.HasPrefix(record.Key, StoragePrefix), record.Key)
		require.Zero(t, record.ExpiresAtMillis)
		byKey[record.Key] = record
	}
	require.True(t, slices.IsSortedFunc(records, func(a, b storage.TransferRecord) int { return strings.Compare(a.Key, b.Key) }))

	opening := map[Meter]int64{}
	for _, value := range openings[:3] {
		opening[value.Meter] = value.Consumed
	}
	for _, backend := range []string{"badger", "valkey"} {
		t.Run(backend, func(t *testing.T) {
			f := openFixture(t, backend)
			for _, holder := range holders {
				marker, err := FreshHolderIdentity(holder.Scope, holder.ID)
				require.NoError(t, err)
				require.Equal(t, marker.NewValue, byKey[marker.Key].Value, marker.Key)
				for _, budget := range holder.Budgets {
					meter := Meter{Scope: holder.Scope, Holder: holder.ID, Dimension: budget.Dimension, Interval: budget.Interval}
					require.NoError(t, f.repository.EstablishWindow(t.Context(), meter, upgradeTestAt, opening[meter], History{ID: budget.HistoryID, Proof: "upgrade:" + upgradeTestOperation}))
					if holder.Scope == limits.ScopeTeam {
						receipt := teamHistoryReceipt{Version: recordVersion, Meter: meter, History: budget.HistoryID}
						ack, err := encodeMutation(storageKey("team-origin", receipt), nil, receipt)
						require.NoError(t, err)
						require.Equal(t, ack.NewValue, byKey[ack.Key].Value, ack.Key)
					}
				}
			}
			// EstablishWindow writes the same head and window bytes.
			captured := captureReplayFixture(t, f)
			compared := 0
			for key, record := range captured {
				if !strings.HasPrefix(key, StoragePrefix) {
					continue
				}
				require.Contains(t, byKey, key)
				require.Equal(t, string(record.Value), string(byKey[key].Value), key)
				compared++
			}
			require.Equal(t, 2*4, compared)

			state, err := f.repository.Window(t.Context(), upgradeTestMeter(holders[0], 0), upgradeTestAt)
			require.NoError(t, err)
			require.EqualValues(t, 36012000, state.SeedConsumed)
			require.EqualValues(t, 36012000, state.Consumed)
		})
	}

	// The backup checks accept each record and know each history.
	snapshot := replaySnapshot(byKey)
	for _, record := range records {
		_, err := VerifyBackupRecord(t.Context(), snapshot, record)
		require.NoError(t, err, record.Key)
	}
	for _, holder := range holders {
		for i, budget := range holder.Budgets {
			known, err := CheckBackupHistory(t.Context(), snapshot, upgradeTestMeter(holder, i), budget.HistoryID)
			require.NoError(t, err)
			require.True(t, known, holder.ID)
		}
	}
}

func upgradeTestMeter(h UpgradeHolder, i int) Meter {
	return Meter{Scope: h.Scope, Holder: h.ID, Dimension: h.Budgets[i].Dimension, Interval: h.Budgets[i].Interval}
}

func TestUpgradeBudgetsIsDeterministic(t *testing.T) {
	holders, openings := upgradeTestInputs(t)
	first, err := UpgradeBudgets(holders, openings, upgradeTestAt, upgradeTestOperation)
	require.NoError(t, err)
	second, err := UpgradeBudgets(slices.Clone(holders), slices.Clone(openings), upgradeTestAt, upgradeTestOperation)
	require.NoError(t, err)
	require.Equal(t, first, second)
	reversedHolders, reversedOpenings := slices.Clone(holders), slices.Clone(openings)
	slices.Reverse(reversedHolders)
	slices.Reverse(reversedOpenings)
	third, err := UpgradeBudgets(reversedHolders, reversedOpenings, upgradeTestAt, upgradeTestOperation)
	require.NoError(t, err)
	require.Equal(t, first, third)
	// Another time in the same windows gives the same records.
	later, err := UpgradeBudgets(holders, openings, upgradeTestAt.Add(11*time.Hour), upgradeTestOperation)
	require.NoError(t, err)
	require.Equal(t, first, later)
}

func TestUpgradeBudgetsLaterWindowOpensAtZero(t *testing.T) {
	holders, openings := upgradeTestInputs(t)
	at := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	records, err := UpgradeBudgets(holders, openings, at, upgradeTestOperation)
	require.NoError(t, err)
	windows := 0
	for _, record := range records {
		if !strings.HasPrefix(record.Key, StoragePrefix+"meter:") {
			continue
		}
		var state WindowState
		require.NoError(t, json.Unmarshal(record.Value, &state))
		require.Equal(t, windowFor(state.Meter.Interval, at), state.Window)
		require.True(t, state.Window.Start.Year() == 2027, state.Window.Start.String())
		require.Zero(t, state.SeedConsumed)
		require.Zero(t, state.Consumed)
		windows++
	}
	require.Equal(t, 4, windows)
}

func TestUpgradeBudgetsRefuses(t *testing.T) {
	holders, openings := upgradeTestInputs(t)
	spend := upgradeTestMeter(holders[0], 0)
	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		holders     []UpgradeHolder
		openings    []UpgradeOpening
		zeroTime    bool
		noOperation bool
	}{
		"empty operation":        {holders: holders, noOperation: true},
		"zero time":              {holders: holders, zeroTime: true},
		"negative opening":       {openings: []UpgradeOpening{{Meter: spend, Start: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Consumed: -1}}},
		"unaligned opening":      {openings: []UpgradeOpening{{Meter: spend, Start: day}}},
		"duplicate opening":      {openings: []UpgradeOpening{openings[0], openings[0]}},
		"invalid opening":        {openings: []UpgradeOpening{{Meter: Meter{Scope: limits.ScopeAccount, Dimension: limits.DimensionSpend, Interval: limits.IntervalDay}, Start: day}}},
		"duplicate holder":       {holders: []UpgradeHolder{holders[1], holders[1]}},
		"holder without ID":      {holders: []UpgradeHolder{{Scope: limits.ScopeAccount}}},
		"holder without scope":   {holders: []UpgradeHolder{{ID: "x"}}},
		"budget without history": {holders: []UpgradeHolder{{Scope: limits.ScopeAccount, ID: "x", Budgets: []UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: limits.IntervalDay}}}}},
		"budget interval":        {holders: []UpgradeHolder{{Scope: limits.ScopeAccount, ID: "x", Budgets: []UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: "hour", HistoryID: "h"}}}}},
		"team tokens budget":     {holders: []UpgradeHolder{{Scope: limits.ScopeTeam, ID: "x", Budgets: []UpgradeBudget{{Dimension: limits.DimensionTokens, Interval: limits.IntervalDay, HistoryID: "h"}}}}},
		"duplicate budget":       {holders: []UpgradeHolder{{Scope: limits.ScopeAccount, ID: "x", Budgets: []UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: limits.IntervalDay, HistoryID: "h"}, {Dimension: limits.DimensionSpend, Interval: limits.IntervalDay, HistoryID: "h"}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			at, operation := upgradeTestAt, upgradeTestOperation
			if test.zeroTime {
				at = time.Time{}
			}
			if test.noOperation {
				operation = ""
			}
			records, err := UpgradeBudgets(test.holders, test.openings, at, operation)
			require.ErrorIs(t, err, ErrInvalid)
			require.Nil(t, records)
		})
	}
}

func TestUpgradeHistoryIDAndLimits(t *testing.T) {
	meter := Meter{Scope: limits.ScopeKey, Holder: "alpha-key", Dimension: limits.DimensionSpend, Interval: limits.IntervalDay}
	id := upgradeTestHistory(t, meter)
	require.Len(t, id, 64)
	require.Equal(t, id, upgradeTestHistory(t, meter))
	other, err := UpgradeHistoryID(upgradeTestOperation+"-retry", meter)
	require.NoError(t, err)
	require.NotEqual(t, id, other)
	weekly := meter
	weekly.Interval = limits.IntervalWeek
	require.NotEqual(t, id, upgradeTestHistory(t, weekly))
	_, err = UpgradeHistoryID("", meter)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = UpgradeHistoryID(upgradeTestOperation, Meter{})
	require.ErrorIs(t, err, ErrInvalid)

	policy := &limits.Limits{Spend: &limits.Budget{Limit: 1000000000, Interval: limits.IntervalDay}, Tokens: &limits.Budget{Limit: 5, Interval: limits.IntervalWeek}}
	converted, err := UpgradeLimits(limits.ScopeKey, "alpha-key", policy, upgradeTestOperation)
	require.NoError(t, err)
	require.Equal(t, id, converted.Spend.HistoryID)
	require.Equal(t, upgradeTestHistory(t, Meter{Scope: limits.ScopeKey, Holder: "alpha-key", Dimension: limits.DimensionTokens, Interval: limits.IntervalWeek}), converted.Tokens.HistoryID)
	// The input policy does not change.
	require.Empty(t, policy.Spend.HistoryID)
	require.Empty(t, policy.Tokens.HistoryID)
	require.Equal(t, UpgradeHolder{Scope: limits.ScopeKey, ID: "alpha-key", Budgets: []UpgradeBudget{
		{Dimension: limits.DimensionSpend, Interval: limits.IntervalDay, HistoryID: converted.Spend.HistoryID},
		{Dimension: limits.DimensionTokens, Interval: limits.IntervalWeek, HistoryID: converted.Tokens.HistoryID},
	}}, UpgradeLimitHolder(limits.ScopeKey, "alpha-key", converted))

	_, err = UpgradeLimits(limits.ScopeKey, "alpha-key", converted, upgradeTestOperation)
	require.ErrorIs(t, err, ErrInvalid)
	none, err := UpgradeLimits(limits.ScopeKey, "alpha-key", nil, upgradeTestOperation)
	require.NoError(t, err)
	require.Nil(t, none)
	require.Equal(t, UpgradeHolder{Scope: limits.ScopeKey, ID: "alpha-key"}, UpgradeLimitHolder(limits.ScopeKey, "alpha-key", nil))
}
