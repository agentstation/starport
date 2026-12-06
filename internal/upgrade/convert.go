package upgrade

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/files"
	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/jobs"
	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/limits/jobslots"
	"github.com/agentstation/starport/internal/limits/reservation"
	"github.com/agentstation/starport/internal/limits/storedbytes"
	"github.com/agentstation/starport/internal/storage"
	"github.com/agentstation/starport/internal/usage"
)

// KeyAction is the decision of the prefix table for one v1.2.1 source key.
type KeyAction string

const (
	// KeyCopy moves the record unchanged into the namespace.
	KeyCopy KeyAction = "copy"
	// KeyConvert passes the record to the converter that owns its prefix.
	KeyConvert KeyAction = "convert"
	// KeyDrop leaves the record behind. The gateway rebuilds it, or it expires.
	KeyDrop KeyAction = "drop"
	// KeyRefuse stops the upgrade: v1.2.1 does not write the prefix.
	KeyRefuse KeyAction = "refuse"
)

// prefixRule is one row of the prefix table. A copied prefix holds records
// that the current release decodes unchanged. A converted prefix holds records
// whose schema changed after v1.2.1, and one converter owns each. A dropped
// prefix holds runtime state, a cache, or a lease that expires or that the
// gateway rebuilds.
type prefixRule struct {
	Prefix string
	Action KeyAction
}

// Converted prefixes. Each one has exactly one converter.
const (
	accountRecordPrefix = account.StoragePrefix + "account:"
	storedBytesV1Prefix = "limits:v1:stored_bytes:"
	usageWindowPrefix   = usage.StoragePrefix + "agg:"
	// responseCacheRule names the response cache rows
	// "starport:v1:<deployment>:cache:…" in the table and in a plan.
	responseCacheRule = "starport:v1:*:cache:"
)

// sourceTable is the prefix table of the v1.2 path. A key takes the row of
// its longest matching prefix. A key that no row matches refuses.
var sourceTable = []prefixRule{
	{account.StoragePrefix, KeyCopy},
	{accountRecordPrefix, KeyConvert},
	{"authmode:v1:", KeyCopy},
	{jobs.BatchStoragePrefix, KeyConvert},
	{"catalog:runtime:lease", KeyDrop},
	{"catalog_candidate_generation:v1:", KeyCopy},
	{"catalog_generation:v1:", KeyCopy},
	// v1.2.0 writes this remote catalog head. It holds only a generation ID.
	// The generation record and its chunks are under catalog_generation:v1:,
	// which the table copies. Neither v1.2.1 nor this release reads the key.
	{"catalog_remote_generation:v1:current", KeyDrop},
	{"credentials:v1:", KeyCopy},
	{"extraction:", KeyDrop},
	{files.StoragePrefix, KeyConvert},
	{apikey.StoragePrefix, KeyConvert},
	{jobs.StoragePrefix, KeyConvert},
	{limits.OutstandingJobsPrefix, KeyConvert},
	{storedBytesV1Prefix, KeyConvert},
	{"presets:v1:", KeyCopy},
	{"provider-health:instance:", KeyDrop},
	{"provider-latency:instance:", KeyDrop},
	{"ratelimit:v1:subject:", KeyDrop},
	{"response:", KeyDrop},
	{responseCacheRule, KeyDrop},
	{usage.StoragePrefix, KeyCopy},
	// The current release writes these prefixes and v1.2.1 does not. A
	// source record under one of them is not a v1.2.1 store.
	{reservation.StoragePrefix, KeyRefuse},
	{storedbytes.StoredBytesPrefix, KeyRefuse},
	{jobslots.ClaimStoragePrefix, KeyRefuse},
}

// outputPrefixes are the prefixes that the converted keyspace may hold.
var outputPrefixes = []string{
	account.StoragePrefix,
	"authmode:v1:",
	jobs.BatchStoragePrefix,
	"catalog_candidate_generation:v1:",
	"catalog_generation:v1:",
	"credentials:v1:",
	files.StoragePrefix,
	apikey.StoragePrefix,
	jobs.StoragePrefix,
	limits.OutstandingJobsPrefix,
	"presets:v1:",
	usage.StoragePrefix,
	reservation.StoragePrefix,
	storedbytes.StoredBytesPrefix,
	jobslots.ClaimStoragePrefix,
}

// classify returns the row of a source key, or false when no row matches.
func classify(key string) (prefixRule, bool) {
	if responseCacheKey(key) {
		return prefixRule{responseCacheRule, KeyDrop}, true
	}
	var match prefixRule
	found := false
	for _, rule := range sourceTable {
		if rule.Prefix != responseCacheRule && strings.HasPrefix(key, rule.Prefix) && len(rule.Prefix) > len(match.Prefix) {
			match, found = rule, true
		}
	}
	return match, found
}

// responseCacheKey reports a response cache key "starport:v1:<id>:cache:…".
// The cache holds no durable state, and a dropped entry is a cache miss.
func responseCacheKey(key string) bool {
	rest, ok := strings.CutPrefix(key, "starport:v1:")
	if !ok {
		return false
	}
	id, rest, ok := strings.Cut(rest, ":")
	return ok && id != "" && strings.HasPrefix(rest, "cache:")
}

func allowedOutput(key string) bool {
	return slices.ContainsFunc(outputPrefixes, func(prefix string) bool { return strings.HasPrefix(key, prefix) })
}

// Refusal is one source record that the prefix table or a converter refuses.
// It names the record by digests only, because a key can hold an identity.
type Refusal struct {
	KeySHA256    string `json:"key_sha256"`
	RecordSHA256 string `json:"record_sha256"`
	Reason       string `json:"reason"`
}

// PrefixCount counts the records of one table row or one output prefix.
type PrefixCount struct {
	Prefix  string    `json:"prefix"`
	Action  KeyAction `json:"action,omitempty"`
	Records int       `json:"records"`
}

func newRefusal(record storage.TransferRecord, reason string) Refusal {
	key := sha256.Sum256([]byte(record.Key))
	sum := recordDigest(record)
	return Refusal{KeySHA256: hex.EncodeToString(key[:]), RecordSHA256: hex.EncodeToString(sum[:]), Reason: reason}
}

// routing is the source keyspace split by the prefix table.
type routing struct {
	// groups holds the records of each converted prefix.
	groups map[string][]storage.TransferRecord
	// copies holds the records that move unchanged.
	copies []storage.TransferRecord
	// windows holds the usage window counters, which also copy unchanged.
	windows  []storage.TransferRecord
	counts   map[prefixRule]int
	refusals []Refusal
}

// route splits the source records. It never fails: it collects a refusal
// for each record that no row accepts.
func route(records []storage.TransferRecord) routing {
	result := routing{groups: map[string][]storage.TransferRecord{}, counts: map[prefixRule]int{}}
	for _, record := range records {
		rule, ok := classify(record.Key)
		switch {
		case !ok:
			result.refusals = append(result.refusals, newRefusal(record, "no row of the upgrade prefix table names the key"))
			continue
		case rule.Action == KeyRefuse:
			result.refusals = append(result.refusals, newRefusal(record, fmt.Sprintf("v1.2.1 does not write the prefix %q", rule.Prefix)))
		case rule.Action == KeyConvert:
			result.groups[rule.Prefix] = append(result.groups[rule.Prefix], record)
		case rule.Action == KeyCopy:
			result.copies = append(result.copies, record)
			if strings.HasPrefix(record.Key, usageWindowPrefix) {
				result.windows = append(result.windows, record)
			}
		}
		result.counts[rule]++
	}
	slices.SortFunc(result.refusals, func(a, b Refusal) int { return cmp.Compare(a.KeySHA256, b.KeySHA256) })
	return result
}

// sourceCounts returns the count of each table row that a record matched.
func (r routing) sourceCounts() []PrefixCount {
	counts := make([]PrefixCount, 0, len(r.counts))
	for rule, records := range r.counts {
		counts = append(counts, PrefixCount{Prefix: rule.Prefix, Action: rule.Action, Records: records})
	}
	slices.SortFunc(counts, func(a, b PrefixCount) int { return cmp.Compare(a.Prefix, b.Prefix) })
	return counts
}

// teamHistoryIDs gives each team spend budget its history ID for one operation.
func teamHistoryIDs(operation string) identity.UpgradeHistoryIDs {
	return func(teamID, interval string) (string, error) {
		return reservation.UpgradeHistoryID(operation, reservation.Meter{
			Scope: limits.ScopeTeam, Holder: teamID, Dimension: limits.DimensionSpend, Interval: interval,
		})
	}
}

// teamHolders gives the budget holder of each converted team budget.
func teamHolders(teams []identity.UpgradeTeamBudget) []reservation.UpgradeHolder {
	holders := make([]reservation.UpgradeHolder, 0, len(teams))
	for _, team := range teams {
		holders = append(holders, reservation.UpgradeHolder{
			Scope: limits.ScopeTeam, ID: team.TeamID,
			Budgets: []reservation.UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: team.Interval, HistoryID: team.HistoryID}},
		})
	}
	return holders
}

// openingScopes and openingDimensions map the v1.2.1 usage counters to the
// meters that have a budget. The "all" kind and the request counter meter no
// budget, so they open no window.
var (
	openingScopes     = map[string]limits.Scope{"account": limits.ScopeAccount, "key": limits.ScopeKey, "team": limits.ScopeTeam}
	openingDimensions = map[string]limits.Dimension{"spend": limits.DimensionSpend, "tokens": limits.DimensionTokens}
)

func openings(windows []usage.UpgradeWindowUsage) []reservation.UpgradeOpening {
	var result []reservation.UpgradeOpening
	for _, window := range windows {
		scope, ok := openingScopes[window.Kind]
		dimension, metered := openingDimensions[window.Counter]
		if !ok || !metered {
			continue
		}
		result = append(result, reservation.UpgradeOpening{
			Meter: reservation.Meter{Scope: scope, Holder: window.Holder, Dimension: dimension, Interval: window.Interval},
			Start: window.Start, Consumed: window.Amount,
		})
	}
	return result
}

// storedBytesBounds reads the stored-byte limit of each converted account.
// A later Resize of an unmeasured file claim applies it.
func storedBytesBounds(accounts []storage.TransferRecord) (map[string]int64, error) {
	bounds := make(map[string]int64, len(accounts))
	for _, record := range accounts {
		verified, err := account.VerifyRecoveryRecord(record.Key, record.Value)
		if err != nil {
			return nil, fmt.Errorf("converted account record %q: %w", record.Key, err)
		}
		if policy := verified.Account.Limits; policy != nil && policy.StoredBytes != nil {
			bounds[verified.Account.ID] = *policy.StoredBytes
		}
	}
	return bounds, nil
}

// conversion is the converted keyspace of one operation.
type conversion struct {
	// records is sorted by key.
	records []storage.TransferRecord
}

// convert runs every converter on the routed source. One operation ID and
// one conversion time serve each converter. The teams are the result of
// identity.UpgradeTeamBudgets for the same operation; a dry run passes nil.
func convert(source routing, teams []identity.UpgradeTeamBudget, operation string, at time.Time) (conversion, error) {
	if len(source.refusals) > 0 {
		return conversion{}, fmt.Errorf("%d source records refuse, the first: %s", len(source.refusals), source.refusals[0].Reason)
	}
	accounts, accountHolders, err := account.UpgradeAccounts(source.groups[accountRecordPrefix], operation)
	if err != nil {
		return conversion{}, err
	}
	keys, keyHolders, err := apikey.UpgradeKeys(source.groups[apikey.StoragePrefix], operation)
	if err != nil {
		return conversion{}, err
	}
	windows, err := usage.UpgradeWindowUsages(source.windows)
	if err != nil {
		return conversion{}, err
	}
	holders := slices.Concat(accountHolders, keyHolders, teamHolders(teams))
	budgets, err := reservation.UpgradeBudgets(holders, openings(windows), at, operation)
	if err != nil {
		return conversion{}, err
	}
	fileRecords, stored, err := files.UpgradeRecords(source.groups[files.StoragePrefix])
	if err != nil {
		return conversion{}, err
	}
	bounds, err := storedBytesBounds(accounts)
	if err != nil {
		return conversion{}, err
	}
	meteredFiles := make([]storedbytes.UpgradeFile, 0, len(stored))
	for _, file := range stored {
		meteredFiles = append(meteredFiles, storedbytes.UpgradeFile{
			AccountID: file.Account, FileID: file.ID, Size: file.Bytes,
			Measured: file.State == files.FileStateReady || file.State == files.FileStateDeleting,
			Bound:    bounds[file.Account],
		})
	}
	storedBytes, err := storedbytes.UpgradeStoredBytes(source.groups[storedBytesV1Prefix], meteredFiles, at)
	if err != nil {
		return conversion{}, err
	}
	jobRecords, slots, err := jobs.UpgradeJobs(source.groups[jobs.StoragePrefix], operation)
	if err != nil {
		return conversion{}, err
	}
	batches, err := jobs.UpgradeBatches(source.groups[jobs.BatchStoragePrefix])
	if err != nil {
		return conversion{}, err
	}
	claims := make([]jobslots.UpgradeClaim, 0, len(slots))
	for _, slot := range slots {
		claims = append(claims, jobslots.UpgradeClaim{Account: slot.Account, ID: slot.ClaimID, JobID: slot.JobID, Kind: slot.Kind, CreatedAt: slot.CreatedAt})
	}
	outstanding, err := jobslots.UpgradeOutstandingJobs(source.groups[limits.OutstandingJobsPrefix], claims)
	if err != nil {
		return conversion{}, err
	}
	records := slices.Concat(source.copies, accounts, keys, budgets, fileRecords, storedBytes, jobRecords, batches, outstanding)
	slices.SortFunc(records, func(a, b storage.TransferRecord) int { return cmp.Compare(a.Key, b.Key) })
	for i, record := range records {
		if err := record.Validate(); err != nil {
			return conversion{}, fmt.Errorf("converted record %q: %w", record.Key, err)
		}
		if !allowedOutput(record.Key) {
			return conversion{}, fmt.Errorf("converted record %q is outside the allowed output prefixes", record.Key)
		}
		if i > 0 && records[i-1].Key == record.Key {
			return conversion{}, fmt.Errorf("two converters write the record %q", record.Key)
		}
	}
	return conversion{records: records}, nil
}

// outputCounts counts the converted records by output prefix.
func (c conversion) outputCounts() []PrefixCount {
	counts := map[string]int{}
	for _, record := range c.records {
		var match string
		for _, prefix := range outputPrefixes {
			if strings.HasPrefix(record.Key, prefix) && len(prefix) > len(match) {
				match = prefix
			}
		}
		counts[match]++
	}
	result := make([]PrefixCount, 0, len(counts))
	for prefix, records := range counts {
		result = append(result, PrefixCount{Prefix: prefix, Records: records})
	}
	slices.SortFunc(result, func(a, b PrefixCount) int { return cmp.Compare(a.Prefix, b.Prefix) })
	return result
}

// recordSet is an in-memory record source.
type recordSet []storage.TransferRecord

// Enumerate yields each record.
func (s recordSet) Enumerate(ctx context.Context, yield func(storage.TransferRecord) error) error {
	if yield == nil {
		return storage.ErrInvalidMutation
	}
	for _, record := range s {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := yield(record); err != nil {
			return err
		}
	}
	return nil
}

// errConversionRefused marks a refusal of the prefix table or a converter.
var errConversionRefused = errors.New("upgrade conversion refused")
