package reservation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/storage"
)

// upgradeHistoryDomain separates upgrade history IDs from every other digest.
const upgradeHistoryDomain = "starport/upgrade/budget-history/v1"

// UpgradeBudget is one budget of a converted holder and its history ID.
type UpgradeBudget struct {
	Dimension limits.Dimension
	Interval  string
	HistoryID string
}

// UpgradeHolder is one budget holder that an owner converter returns.
// Each account and key is a holder, also without a budget, because the
// gateway writes a holder marker for each one at creation. A team is a
// holder only when it has a budget.
type UpgradeHolder struct {
	Scope   limits.Scope
	ID      string
	Budgets []UpgradeBudget
}

// UpgradeOpening is the v1.2.1 consumption of one meter in one window.
// The upgrade maps each v1.2.1 usage counter to one opening.
type UpgradeOpening struct {
	Meter    Meter
	Start    time.Time
	Consumed int64
}

// UpgradeHistoryID gives the deterministic history ID of one converted
// budget. Equal arguments give an equal ID. A new operation gives a new ID.
func UpgradeHistoryID(operation string, meter Meter) (string, error) {
	if !meter.valid() || !validID(upgradeProof(operation)) || operation == "" {
		return "", ErrInvalid
	}
	encoded, err := json.Marshal(struct {
		Domain    string `json:"domain"`
		Operation string `json:"operation"`
		Meter     Meter  `json:"meter"`
	}{upgradeHistoryDomain, operation, meter})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

// UpgradeLimits gives a copy of one v1.2.1 account or key policy whose spend
// and tokens budgets carry the history ID that UpgradeHistoryID gives for
// operation. It refuses a budget that already has a history ID. A nil
// policy gives nil.
func UpgradeLimits(scope limits.Scope, id string, policy *limits.Limits, operation string) (*limits.Limits, error) {
	converted := policy.Clone()
	if converted == nil {
		return nil, nil
	}
	for _, entry := range []struct {
		dimension limits.Dimension
		budget    *limits.Budget
	}{{limits.DimensionSpend, converted.Spend}, {limits.DimensionTokens, converted.Tokens}} {
		if entry.budget == nil {
			continue
		}
		if entry.budget.HistoryID != "" {
			return nil, fmt.Errorf("%w: %s budget already has a history ID", ErrInvalid, entry.dimension)
		}
		historyID, err := UpgradeHistoryID(operation, Meter{Scope: scope, Holder: id, Dimension: entry.dimension, Interval: entry.budget.Interval})
		if err != nil {
			return nil, err
		}
		entry.budget.HistoryID = historyID
	}
	return converted, nil
}

// UpgradeLimitHolder gives the holder of one account or key policy.
// Each budget must already carry its history ID.
func UpgradeLimitHolder(scope limits.Scope, id string, policy *limits.Limits) UpgradeHolder {
	holder := UpgradeHolder{Scope: scope, ID: id}
	if policy == nil {
		return holder
	}
	for _, entry := range []struct {
		dimension limits.Dimension
		budget    *limits.Budget
	}{{limits.DimensionSpend, policy.Spend}, {limits.DimensionTokens, policy.Tokens}} {
		if entry.budget != nil {
			holder.Budgets = append(holder.Budgets, UpgradeBudget{Dimension: entry.dimension, Interval: entry.budget.Interval, HistoryID: entry.budget.HistoryID})
		}
	}
	return holder
}

// UpgradeBudgets writes the budget:v1: state of converted v1.2.1 holders.
//
// Input prefixes: none. The v1.2.1 source has no budget:v1: records, so the
// inputs are typed: holders from the account, key, and team converters, and
// openings from the v1.2.1 usage counters. Output prefix: budget:v1:. For
// each holder, the output holds a holder marker. For each budget, it holds a
// history head and the meter window that contains at, as EstablishWindow
// writes them. The window consumption is the opening for that meter and
// window, or zero when no opening exists. For each team budget, it also
// holds the team-origin receipt that the gateway policy refresh reads. The
// proof of each history is "upgrade:" + operation.
//
// Drops: openings for other windows and for meters without a budget. The
// function refuses a duplicate holder or opening, a negative opening, an
// unaligned opening, an invalid history ID, and a team budget that is not a
// spend budget. Equal arguments give equal records.
func UpgradeBudgets(holders []UpgradeHolder, openings []UpgradeOpening, at time.Time, operation string) ([]storage.TransferRecord, error) {
	proof := upgradeProof(operation)
	if at.IsZero() || operation == "" || !validID(proof) {
		return nil, ErrInvalid
	}
	consumed := make(map[Meter]map[time.Time]int64, len(openings))
	for _, opening := range openings {
		start := opening.Start.UTC()
		if !opening.Meter.valid() || opening.Consumed < 0 || windowFor(opening.Meter.Interval, start).Start != start {
			return nil, fmt.Errorf("%w: opening %s/%s/%s/%s at %s", ErrInvalid, opening.Meter.Scope, opening.Meter.Holder, opening.Meter.Dimension, opening.Meter.Interval, opening.Start.Format(time.RFC3339))
		}
		if consumed[opening.Meter] == nil {
			consumed[opening.Meter] = map[time.Time]int64{}
		}
		if _, ok := consumed[opening.Meter][start]; ok {
			return nil, fmt.Errorf("%w: duplicate opening %s/%s/%s/%s", ErrInvalid, opening.Meter.Scope, opening.Meter.Holder, opening.Meter.Dimension, opening.Meter.Interval)
		}
		consumed[opening.Meter][start] = opening.Consumed
	}
	records := map[string][]byte{}
	add := func(key string, value any) error {
		if _, ok := records[key]; ok {
			return fmt.Errorf("%w: duplicate upgrade record %s", ErrInvalid, key)
		}
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if len(data) > maxRecordSize {
			return fmt.Errorf("%w: upgrade record %s is too large", ErrInvalid, key)
		}
		records[key] = data
		return nil
	}
	for _, holder := range holders {
		identity := holderIdentity{Scope: holder.Scope, ID: holder.ID}
		if _, err := FreshHolderIdentity(holder.Scope, holder.ID); err != nil {
			return nil, fmt.Errorf("%w: holder %s/%s", err, holder.Scope, holder.ID)
		}
		if err := add(storageKey("holder", identity), identity); err != nil {
			return nil, err
		}
		for _, budget := range holder.Budgets {
			meter := Meter{Scope: holder.Scope, Holder: holder.ID, Dimension: budget.Dimension, Interval: budget.Interval}
			if !meter.valid() || !validID(budget.HistoryID) || (holder.Scope == limits.ScopeTeam && budget.Dimension != limits.DimensionSpend) {
				return nil, fmt.Errorf("%w: budget %s/%s/%s/%s", ErrInvalid, meter.Scope, meter.Holder, meter.Dimension, meter.Interval)
			}
			history := History{ID: budget.HistoryID, Proof: proof}
			window := windowFor(meter.Interval, at)
			opening := consumed[meter][window.Start]
			state := WindowState{Version: windowRecordVersion, Meter: meter, Window: window, HistoryProof: history.Proof, HistoryID: history.ID, SeedConsumed: opening, Consumed: opening}
			if err := add(meterKey(meter, window), state); err != nil {
				return nil, err
			}
			if err := add(storageKey("history", meter), historyState{Version: recordVersion, Meter: meter, History: history, Current: window}); err != nil {
				return nil, err
			}
			if holder.Scope == limits.ScopeTeam {
				receipt := teamHistoryReceipt{Version: recordVersion, Meter: meter, History: history.ID}
				if err := add(storageKey("team-origin", receipt), receipt); err != nil {
					return nil, err
				}
			}
		}
	}
	result := make([]storage.TransferRecord, 0, len(records))
	for key, value := range records {
		result = append(result, storage.TransferRecord{Key: key, Value: value})
	}
	slices.SortFunc(result, func(a, b storage.TransferRecord) int { return strings.Compare(a.Key, b.Key) })
	return result, nil
}

func upgradeProof(operation string) string { return "upgrade:" + operation }
