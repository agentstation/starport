package usage

import (
	"cmp"
	"encoding/base64"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/storage"
)

// UpgradeWindowUsage is one v1.2.1 aggregate counter in one window.
// Kind is account, key, team, or all. Holder is empty for all.
// Counter is requests, tokens, or spend. Spend is in nano-USD.
type UpgradeWindowUsage struct {
	Kind     string
	Holder   string
	Interval string
	Start    time.Time
	Counter  string
	Amount   int64
}

// UpgradeWindowUsages reads the v1.2.1 window counters.
//
// Input prefix: usage:v1:agg:, with logical keys and v1.2.1 values. The
// function writes no records: the upgrade copies the usage records
// unchanged. It gives one value for each counter, sorted by kind, holder,
// interval, start, and counter. An absent counter means zero, as the v1.2.1
// totals read it.
//
// Drops: none. The function refuses, with the key named, a key outside the
// input prefix, a duplicate key, an unknown kind, interval, or counter, a
// holder that does not decode, a start that is not a window start, and a
// value that is not a non-negative decimal.
func UpgradeWindowUsages(records []storage.TransferRecord) ([]UpgradeWindowUsage, error) {
	result := make([]UpgradeWindowUsage, 0, len(records))
	seen := make(map[string]bool, len(records))
	for _, record := range records {
		value, err := upgradeWindowUsage(record)
		if err != nil || seen[record.Key] {
			return nil, fmt.Errorf("%w: upgrade input %q is not one window counter: %w", ErrCorruptRecord, record.Key, cmp.Or(err, ErrInvalidQuery))
		}
		seen[record.Key] = true
		result = append(result, value)
	}
	slices.SortFunc(result, func(a, b UpgradeWindowUsage) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Holder, b.Holder), cmp.Compare(a.Interval, b.Interval), a.Start.Compare(b.Start), cmp.Compare(a.Counter, b.Counter))
	})
	return result, nil
}

func upgradeWindowUsage(record storage.TransferRecord) (UpgradeWindowUsage, error) {
	rest, ok := strings.CutPrefix(record.Key, aggregatePrefix)
	if !ok {
		return UpgradeWindowUsage{}, ErrInvalidScope
	}
	parts := strings.Split(rest, ":")
	var value UpgradeWindowUsage
	switch {
	case len(parts) == 4 && parts[0] == scopeKindGateway:
		value.Kind, parts = parts[0], parts[1:]
	case len(parts) == 5 && (parts[0] == scopeKindAccount || parts[0] == scopeKindKey || parts[0] == scopeKindTeam):
		holder, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
		if err != nil || len(holder) == 0 || encodeSegment(string(holder)) != parts[1] {
			return UpgradeWindowUsage{}, ErrInvalidScope
		}
		value.Kind, value.Holder, parts = parts[0], string(holder), parts[2:]
	default:
		return UpgradeWindowUsage{}, ErrInvalidScope
	}
	value.Interval, value.Counter = parts[0], parts[2]
	if !validInterval(value.Interval) {
		return UpgradeWindowUsage{}, ErrInvalidInterval
	}
	if value.Counter != counterRequests && value.Counter != counterTokens && value.Counter != counterSpend {
		return UpgradeWindowUsage{}, ErrInvalidQuery
	}
	seconds, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || strconv.FormatInt(seconds, 10) != parts[1] {
		return UpgradeWindowUsage{}, ErrInvalidQuery
	}
	value.Start = time.Unix(seconds, 0).UTC()
	if start, _ := window(value.Interval, value.Start); !start.Equal(value.Start) {
		return UpgradeWindowUsage{}, ErrInvalidInterval
	}
	text := string(record.Value)
	value.Amount, err = strconv.ParseInt(text, 10, 64)
	if err != nil || value.Amount < 0 || strconv.FormatInt(value.Amount, 10) != text {
		return UpgradeWindowUsage{}, ErrCorruptRecord
	}
	return value, nil
}
