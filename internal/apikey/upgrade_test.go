package apikey

import (
	"context"
	"encoding/json/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/limits/reservation"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

const (
	upgradeOperation = "su4b-fixture"
	upgradeAlphaKey  = "STARPORT_06MDKTW1X7AJQV2PF3KBA14BW82P"
)

var upgradeAt = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func loadUpgradeKeys(t *testing.T) []storage.TransferRecord {
	t.Helper()
	data, err := os.ReadFile("testdata/upgrade-v121.jsonl")
	require.NoError(t, err)
	var records []storage.TransferRecord
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		var row struct {
			Key     string `json:"key"`
			Value   string `json:"value"`
			Expires int64  `json:"expires_at_millis"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &row, json.RejectUnknownMembers(true)))
		records = append(records, storage.TransferRecord{Key: row.Key, Value: []byte(row.Value), ExpiresAtMillis: row.Expires})
	}
	return records
}

func upgradeRecoveryReport(t *testing.T, records ...[]storage.TransferRecord) RecoveryReport {
	t.Helper()
	snapshot := permissionSnapshot{}
	for _, record := range slices.Concat(records...) {
		snapshot[record.Key] = record
	}
	report, err := VerifyRecoverySnapshot(t.Context(), snapshot, func(context.Context, APIKey) (bool, bool, error) { return false, false, nil })
	require.NoError(t, err)
	return report
}

func TestUpgradeKeysGivesKnownHistories(t *testing.T) {
	source := loadUpgradeKeys(t)
	require.Len(t, source, 7)
	// The v1.2.1 records have one budget without history.
	require.Equal(t, RecoveryReport{UnknownBudgetHistories: 1, Keys: 3, HashIndexes: 3}, upgradeRecoveryReport(t, source))

	converted, holders, err := UpgradeKeys(source, upgradeOperation)
	require.NoError(t, err)
	require.Len(t, converted, len(source))
	budgets, err := reservation.UpgradeBudgets(holders, nil, upgradeAt, upgradeOperation)
	require.NoError(t, err)
	require.Equal(t, RecoveryReport{Keys: 3, HashIndexes: 3}, upgradeRecoveryReport(t, converted, budgets))

	spend, err := reservation.UpgradeHistoryID(upgradeOperation, reservation.Meter{Scope: limits.ScopeKey, Holder: upgradeAlphaKey, Dimension: limits.DimensionSpend, Interval: limits.IntervalDay})
	require.NoError(t, err)
	require.Equal(t, []reservation.UpgradeHolder{
		{Scope: limits.ScopeKey, ID: upgradeAlphaKey, Budgets: []reservation.UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: limits.IntervalDay, HistoryID: spend}}},
		{Scope: limits.ScopeKey, ID: "STARPORT_10NR23D311RJVN2Y5P6PK039Q4X8"},
		{Scope: limits.ScopeKey, ID: "STARPORT_371V7GX0KYMGHG2FW73002MWJQ01"},
	}, holders)

	changed := 0
	for i, record := range converted {
		original := source[i]
		require.Equal(t, original.Key, record.Key)
		require.Zero(t, record.ExpiresAtMillis)
		if record.Key != apiKeyStorageKey(upgradeAlphaKey) {
			require.Equal(t, original.Value, record.Value, record.Key)
			continue
		}
		changed++
		after, err := decodeRecoveryKey(record.Key, record.Value)
		require.NoError(t, err)
		before, err := decodeRecoveryKey(original.Key, original.Value)
		require.NoError(t, err)
		// Only the history ID changes.
		require.Empty(t, before.Limits.Spend.HistoryID)
		require.Equal(t, spend, after.Limits.Spend.HistoryID)
		before.Limits.Spend.HistoryID = spend
		require.Equal(t, before, after)
		beforeRecord, err := decodeAPIKey(original.Value)
		require.NoError(t, err)
		afterRecord, err := decodeAPIKey(record.Value)
		require.NoError(t, err)
		require.Equal(t, beforeRecord.Revision, afterRecord.Revision)
	}
	require.Equal(t, 1, changed)
}

func TestUpgradeKeysIsDeterministic(t *testing.T) {
	source := loadUpgradeKeys(t)
	first, firstHolders, err := UpgradeKeys(source, upgradeOperation)
	require.NoError(t, err)
	reversed := slices.Clone(source)
	slices.Reverse(reversed)
	second, secondHolders, err := UpgradeKeys(reversed, upgradeOperation)
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Equal(t, firstHolders, secondHolders)

	other, otherHolders, err := UpgradeKeys(source, upgradeOperation+"-retry")
	require.NoError(t, err)
	require.NotEqual(t, firstHolders[0].Budgets[0].HistoryID, otherHolders[0].Budgets[0].HistoryID)
	for i := range first {
		if first[i].Key != apiKeyStorageKey(upgradeAlphaKey) {
			require.Equal(t, first[i], other[i])
		}
	}
}

func TestUpgradeKeysRefusesWithKey(t *testing.T) {
	source := loadUpgradeKeys(t)
	converted, _, err := UpgradeKeys(source, upgradeOperation)
	require.NoError(t, err)
	alphaKey := apiKeyStorageKey(upgradeAlphaKey)
	var alpha, convertedAlpha storage.TransferRecord
	for i := range source {
		if source[i].Key == alphaKey {
			alpha, convertedAlpha = source[i], converted[i]
		}
	}
	require.NotEmpty(t, alpha.Value)
	for name, records := range map[string][]storage.TransferRecord{
		"history ID already set":      {convertedAlpha},
		"other prefix":                {{Key: "identity:v1:admin:x", Value: alpha.Value}},
		"duplicate key":               {alpha, alpha},
		"expiry":                      {{Key: alpha.Key, Value: alpha.Value, ExpiresAtMillis: 1}},
		"expiry on an index":          {{Key: collectionKey, Value: []byte(`{}`), ExpiresAtMillis: 1}},
		"different key ID":            {{Key: apiKeyStorageKey("STARPORT_OTHER"), Value: alpha.Value}},
		"record that does not decode": {{Key: alpha.Key, Value: []byte(`{"schema_version":1`)}},
	} {
		t.Run(name, func(t *testing.T) {
			result, holders, err := UpgradeKeys(records, upgradeOperation)
			require.Error(t, err)
			require.ErrorContains(t, err, `"`+records[len(records)-1].Key+`"`)
			require.Nil(t, result)
			require.Nil(t, holders)
		})
	}
	_, _, err = UpgradeKeys(source, "")
	require.ErrorIs(t, err, reservation.ErrInvalid)
}
