package apikey

import (
	"fmt"
	"slices"
	"strings"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/limits/reservation"
	"github.com/agentstation/starport/internal/policyrecord"
	"github.com/agentstation/starport/internal/storage"
)

// UpgradeKeys converts the v1.2.1 gateway API key records.
//
// Input prefix: identity:v1:, with logical keys and v1.2.1 values. The
// records are the key records, the hash indexes, the collection, and the
// initial-key marker. Output prefix: identity:v1:. The output holds each
// input record. A record without a budget is copied byte for byte. A key
// record with a spend or tokens budget gets the history ID that
// reservation.UpgradeHistoryID gives for operation. No other field changes:
// the revision and the times stay as captured. The function also returns one
// budget holder for each key, for reservation.UpgradeBudgets.
//
// Drops: none. The function refuses, with the key named, a key outside the
// four record kinds, a record that has an expiry, a key record that does not
// decode or does not match its key, and a budget that already has a history ID.
func UpgradeKeys(records []storage.TransferRecord, operation string) ([]storage.TransferRecord, []reservation.UpgradeHolder, error) {
	result := make([]storage.TransferRecord, 0, len(records))
	var holders []reservation.UpgradeHolder
	seen := make(map[string]bool, len(records))
	for _, record := range records {
		known := strings.HasPrefix(record.Key, apiKeyPrefix) || strings.HasPrefix(record.Key, hashKeyPrefix) || record.Key == collectionKey || record.Key == initialKey
		if !known || seen[record.Key] || record.ExpiresAtMillis != 0 {
			return nil, nil, fmt.Errorf("%w: upgrade input %q is not one API key record without an expiry", ErrCorruptRecord, record.Key)
		}
		seen[record.Key] = true
		if !strings.HasPrefix(record.Key, apiKeyPrefix) {
			result = append(result, storage.TransferRecord{Key: record.Key, Value: slices.Clone(record.Value)})
			continue
		}
		stored, err := decodeAPIKey(record.Value)
		if err != nil {
			return nil, nil, fmt.Errorf("upgrade input %q: %w", record.Key, err)
		}
		if apiKeyStorageKey(stored.APIKey.ID) != record.Key {
			return nil, nil, fmt.Errorf("%w: upgrade input %q has a different key ID", ErrCorruptRecord, record.Key)
		}
		converted, err := reservation.UpgradeLimits(limits.ScopeKey, stored.APIKey.ID, stored.APIKey.Limits, operation)
		if err != nil {
			return nil, nil, fmt.Errorf("upgrade API key record %q: %w", record.Key, err)
		}
		holders = append(holders, reservation.UpgradeLimitHolder(limits.ScopeKey, stored.APIKey.ID, converted))
		if converted == nil || (converted.Spend == nil && converted.Tokens == nil) {
			result = append(result, storage.TransferRecord{Key: record.Key, Value: slices.Clone(record.Value)})
			continue
		}
		stored.APIKey.Limits = converted
		data, err := policyrecord.Marshal(stored)
		if err != nil {
			return nil, nil, fmt.Errorf("upgrade API key record %q: %w", record.Key, err)
		}
		result = append(result, storage.TransferRecord{Key: record.Key, Value: data})
	}
	slices.SortFunc(result, func(a, b storage.TransferRecord) int { return strings.Compare(a.Key, b.Key) })
	slices.SortFunc(holders, func(a, b reservation.UpgradeHolder) int { return strings.Compare(a.ID, b.ID) })
	return result, holders, nil
}
