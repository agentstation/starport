package account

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

const upgradeOperation = "su4b-fixture"

var upgradeAt = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

type upgradeSnapshot map[string]storage.TransferRecord

func (s upgradeSnapshot) ReadCaptured(ctx context.Context, key string, bound int) (storage.TransferRecord, error) {
	if err := ctx.Err(); err != nil {
		return storage.TransferRecord{}, err
	}
	record, ok := s[key]
	if !ok {
		return storage.TransferRecord{}, storage.ErrNotFound
	}
	if len(record.Value) > bound {
		return storage.TransferRecord{}, storage.ErrValueTooLarge
	}
	return record, nil
}

func loadUpgradeAccounts(t *testing.T) []storage.TransferRecord {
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

// unknownAccountHistories counts the account budgets whose history the
// captured records do not prove, as the recovery report counts them.
func unknownAccountHistories(t *testing.T, records []storage.TransferRecord) int64 {
	t.Helper()
	snapshot := upgradeSnapshot{}
	for _, record := range records {
		snapshot[record.Key] = record
	}
	var unknown int64
	for _, record := range records {
		if !strings.HasPrefix(record.Key, accountKeyPrefix) {
			continue
		}
		stored, err := VerifyRecoveryRecord(record.Key, record.Value)
		require.NoError(t, err)
		count, err := reservation.CheckBackupLimits(t.Context(), snapshot, limits.ScopeAccount, stored.Account.ID, stored.Account.Limits)
		require.NoError(t, err)
		unknown += count
	}
	return unknown
}

func TestUpgradeAccountsGivesKnownHistories(t *testing.T) {
	source := loadUpgradeAccounts(t)
	require.Len(t, source, 3)
	// The v1.2.1 records have no budget history.
	require.EqualValues(t, 3, unknownAccountHistories(t, source))

	converted, holders, err := UpgradeAccounts(source, upgradeOperation)
	require.NoError(t, err)
	require.Len(t, converted, len(source))
	budgets, err := reservation.UpgradeBudgets(holders, nil, upgradeAt, upgradeOperation)
	require.NoError(t, err)
	require.EqualValues(t, 0, unknownAccountHistories(t, append(slices.Clone(converted), budgets...)))

	alphaSpend, err := reservation.UpgradeHistoryID(upgradeOperation, reservation.Meter{Scope: limits.ScopeAccount, Holder: "acct-alpha", Dimension: limits.DimensionSpend, Interval: limits.IntervalMonth})
	require.NoError(t, err)
	alphaTokens, err := reservation.UpgradeHistoryID(upgradeOperation, reservation.Meter{Scope: limits.ScopeAccount, Holder: "acct-alpha", Dimension: limits.DimensionTokens, Interval: limits.IntervalDay})
	require.NoError(t, err)
	betaSpend, err := reservation.UpgradeHistoryID(upgradeOperation, reservation.Meter{Scope: limits.ScopeAccount, Holder: "acct-beta", Dimension: limits.DimensionSpend, Interval: limits.IntervalWeek})
	require.NoError(t, err)
	require.Equal(t, []reservation.UpgradeHolder{
		{Scope: limits.ScopeAccount, ID: "acct-alpha", Budgets: []reservation.UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: limits.IntervalMonth, HistoryID: alphaSpend}, {Dimension: limits.DimensionTokens, Interval: limits.IntervalDay, HistoryID: alphaTokens}}},
		{Scope: limits.ScopeAccount, ID: "acct-beta", Budgets: []reservation.UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: limits.IntervalWeek, HistoryID: betaSpend}}},
		{Scope: limits.ScopeAccount, ID: "default"},
	}, holders)

	for i, record := range converted {
		original := source[i]
		require.Equal(t, original.Key, record.Key)
		require.Zero(t, record.ExpiresAtMillis)
		// The strict recovery decode accepts each converted record.
		var strict RecoveryRecord
		require.NoError(t, json.Unmarshal(record.Value, &strict))
		after, err := VerifyRecoveryRecord(record.Key, record.Value)
		require.NoError(t, err)
		before, err := VerifyRecoveryRecord(original.Key, original.Value)
		require.NoError(t, err)
		if before.Account.Limits == nil || (before.Account.Limits.Spend == nil && before.Account.Limits.Tokens == nil) {
			require.Equal(t, original.Value, record.Value, record.Key)
			continue
		}
		require.NotEqual(t, original.Value, record.Value, record.Key)
		// Only the history IDs change.
		if before.Account.Limits.Spend != nil {
			require.Empty(t, before.Account.Limits.Spend.HistoryID)
			before.Account.Limits.Spend.HistoryID = after.Account.Limits.Spend.HistoryID
		}
		if before.Account.Limits.Tokens != nil {
			require.Empty(t, before.Account.Limits.Tokens.HistoryID)
			before.Account.Limits.Tokens.HistoryID = after.Account.Limits.Tokens.HistoryID
		}
		require.Equal(t, before, after)
	}
}

func TestUpgradeAccountsIsDeterministic(t *testing.T) {
	source := loadUpgradeAccounts(t)
	first, firstHolders, err := UpgradeAccounts(source, upgradeOperation)
	require.NoError(t, err)
	reversed := slices.Clone(source)
	slices.Reverse(reversed)
	second, secondHolders, err := UpgradeAccounts(reversed, upgradeOperation)
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Equal(t, firstHolders, secondHolders)

	// A new operation gives new history IDs and leaves other bytes alone.
	other, otherHolders, err := UpgradeAccounts(source, upgradeOperation+"-retry")
	require.NoError(t, err)
	require.NotEqual(t, firstHolders[0].Budgets[0].HistoryID, otherHolders[0].Budgets[0].HistoryID)
	require.Equal(t, first[2], other[2])
}

func TestUpgradeAccountsRefusesWithKey(t *testing.T) {
	source := loadUpgradeAccounts(t)
	converted, _, err := UpgradeAccounts(source, upgradeOperation)
	require.NoError(t, err)
	alpha := source[0]
	for name, records := range map[string][]storage.TransferRecord{
		"history ID already set":      {converted[0]},
		"other prefix":                {{Key: "account:v1:template:YWNjdC1hbHBoYQ", Value: alpha.Value}},
		"duplicate key":               {alpha, alpha},
		"expiry":                      {{Key: alpha.Key, Value: alpha.Value, ExpiresAtMillis: 1}},
		"different account ID":        {{Key: accountStorageKey("acct-other"), Value: alpha.Value}},
		"record that does not decode": {{Key: alpha.Key, Value: []byte(`{"schema_version":1`)}},
	} {
		t.Run(name, func(t *testing.T) {
			result, holders, err := UpgradeAccounts(records, upgradeOperation)
			require.Error(t, err)
			require.ErrorContains(t, err, `"`+records[len(records)-1].Key+`"`)
			require.Nil(t, result)
			require.Nil(t, holders)
		})
	}
	_, _, err = UpgradeAccounts(source, "")
	require.ErrorIs(t, err, reservation.ErrInvalid)
}
