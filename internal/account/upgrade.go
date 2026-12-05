package account

import (
	"fmt"
	"slices"
	"strings"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/limits/reservation"
	"github.com/agentstation/starport/internal/policyrecord"
	"github.com/agentstation/starport/internal/storage"
)

// UpgradeAccounts converts the v1.2.1 account records.
//
// Input prefix: account:v1:account:, with logical keys and v1.2.1 values.
// Output prefix: account:v1:account:. The output holds each input record.
// A record without a budget is copied byte for byte. A record with a spend
// or tokens budget gets the history ID that reservation.UpgradeHistoryID
// gives for operation. No other field changes: the revision and the times
// stay as captured. The function also returns one budget holder for each
// account, for reservation.UpgradeBudgets.
//
// Drops: none. The function refuses, with the key named, a key outside the
// input prefix, a record that does not decode or does not match its key, a
// record that has an expiry, and a budget that already has a history ID.
func UpgradeAccounts(records []storage.TransferRecord, operation string) ([]storage.TransferRecord, []reservation.UpgradeHolder, error) {
	result := make([]storage.TransferRecord, 0, len(records))
	holders := make([]reservation.UpgradeHolder, 0, len(records))
	seen := make(map[string]bool, len(records))
	for _, record := range records {
		if !strings.HasPrefix(record.Key, accountKeyPrefix) || seen[record.Key] {
			return nil, nil, fmt.Errorf("%w: upgrade input %q is not one account record", ErrCorruptRecord, record.Key)
		}
		seen[record.Key] = true
		stored, err := decodeAccount(record.Value)
		if err != nil {
			return nil, nil, fmt.Errorf("upgrade input %q: %w", record.Key, err)
		}
		if record.ExpiresAtMillis != 0 || accountStorageKey(stored.Account.ID) != record.Key {
			return nil, nil, fmt.Errorf("%w: upgrade input %q has an expiry or a different account ID", ErrCorruptRecord, record.Key)
		}
		converted, err := reservation.UpgradeLimits(limits.ScopeAccount, stored.Account.ID, stored.Account.Limits, operation)
		if err != nil {
			return nil, nil, fmt.Errorf("upgrade account record %q: %w", record.Key, err)
		}
		holders = append(holders, reservation.UpgradeLimitHolder(limits.ScopeAccount, stored.Account.ID, converted))
		if converted == nil || (converted.Spend == nil && converted.Tokens == nil) {
			result = append(result, storage.TransferRecord{Key: record.Key, Value: slices.Clone(record.Value)})
			continue
		}
		stored.Account.Limits = converted
		data, err := policyrecord.Marshal(stored)
		if err != nil {
			return nil, nil, fmt.Errorf("upgrade account record %q: %w", record.Key, err)
		}
		result = append(result, storage.TransferRecord{Key: record.Key, Value: data})
	}
	slices.SortFunc(result, func(a, b storage.TransferRecord) int { return strings.Compare(a.Key, b.Key) })
	slices.SortFunc(holders, func(a, b reservation.UpgradeHolder) int { return strings.Compare(a.ID, b.ID) })
	return result, holders, nil
}
