package reservation_test

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/limits/reservation"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/agentstation/starport/internal/usage"
	"github.com/stretchr/testify/require"
)

const (
	upgradeAccount = "acct-alpha"
	upgradeKey     = "STARPORT_06MDKTW1X7AJQV2PF3KBA14BW82P"
	upgradeTeam    = "cbb37fe3-8d74-41e3-8846-d3b342c263b1"
)

// upgradeFixtureAt is the capture time of the v1.2.1 fixture.
var upgradeFixtureAt = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

type upgradeView map[string]storage.TransferRecord

func (v upgradeView) ReadCaptured(ctx context.Context, key string, bound int) (storage.TransferRecord, error) {
	if err := ctx.Err(); err != nil {
		return storage.TransferRecord{}, err
	}
	record, ok := v[key]
	if !ok {
		return storage.TransferRecord{}, storage.ErrNotFound
	}
	if len(record.Value) > bound {
		return storage.TransferRecord{}, storage.ErrValueTooLarge
	}
	return record, nil
}

func (v upgradeView) Enumerate(ctx context.Context, visit func(storage.TransferRecord) error) error {
	keys := make([]string, 0, len(v))
	for key := range v {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := visit(v[key]); err != nil {
			return err
		}
	}
	return nil
}

func loadUpgradeRecords(t *testing.T, path string) []storage.TransferRecord {
	t.Helper()
	data, err := os.ReadFile(path)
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

// upgradeTeamDB gives a migrated SQL store that holds the v1.2.1 team row and
// the empty origin row that migration 0011 backfills.
func upgradeTeamDB(t *testing.T) (*sqlstore.DB, string) {
	t.Helper()
	db, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypeSQLite, SQLite: sqlstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "starport.db")}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.Migrate(t.Context()))
	data, err := os.ReadFile("../../identity/testdata/upgrade-v121-teams.jsonl")
	require.NoError(t, err)
	var row struct {
		ID       string `json:"id"`
		Revision uint64 `json:"revision"`
		Record   string `json:"record"`
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(string(data))), &row, json.RejectUnknownMembers(true)))
	require.Equal(t, upgradeTeam, row.ID)
	_, err = db.ExecContext(t.Context(), db.Bind(`INSERT INTO teams (id, revision, record) VALUES (?, ?, ?)`), row.ID, row.Revision, row.Record)
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), db.Bind(`INSERT INTO team_budget_origins (team_id, history_id, initialize_allowed) VALUES (?, '', 0)`), row.ID)
	require.NoError(t, err)
	return db, row.Record
}

// upgradeWindowStart gives the UTC day, ISO week, or month start that holds at.
func upgradeWindowStart(interval string, at time.Time) time.Time {
	at = at.UTC()
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
	switch interval {
	case limits.IntervalWeek:
		return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	case limits.IntervalMonth:
		return time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return day
}

type upgradeOutput struct {
	accounts []storage.TransferRecord
	keys     []storage.TransferRecord
	budgets  []storage.TransferRecord
	teams    []identity.UpgradeTeamBudget
	holders  []reservation.UpgradeHolder
}

func (o upgradeOutput) records() []storage.TransferRecord {
	return slices.Concat(o.accounts, o.keys, o.budgets)
}

// upgradePipeline runs the lane converters as the upgrade composes them. The
// usage counters become openings. With a rekey time, the fixture windows move
// to the windows that hold that time, so the store clock admits them.
func upgradePipeline(t *testing.T, db *sqlstore.DB, operation string, at, rekey time.Time) upgradeOutput {
	t.Helper()
	var out upgradeOutput
	var accountHolders, keyHolders []reservation.UpgradeHolder
	var err error
	out.accounts, accountHolders, err = account.UpgradeAccounts(loadUpgradeRecords(t, "../../account/testdata/upgrade-v121.jsonl"), operation)
	require.NoError(t, err)
	out.keys, keyHolders, err = apikey.UpgradeKeys(loadUpgradeRecords(t, "../../apikey/testdata/upgrade-v121.jsonl"), operation)
	require.NoError(t, err)
	out.teams, err = identity.UpgradeTeamBudgets(t.Context(), db, func(teamID, interval string) (string, error) {
		return reservation.UpgradeHistoryID(operation, reservation.Meter{Scope: limits.ScopeTeam, Holder: teamID, Dimension: limits.DimensionSpend, Interval: interval})
	})
	require.NoError(t, err)
	out.holders = slices.Concat(accountHolders, keyHolders)
	for _, team := range out.teams {
		out.holders = append(out.holders, reservation.UpgradeHolder{Scope: limits.ScopeTeam, ID: team.TeamID, Budgets: []reservation.UpgradeBudget{{Dimension: limits.DimensionSpend, Interval: team.Interval, HistoryID: team.HistoryID}}})
	}
	counters, err := usage.UpgradeWindowUsages(loadUpgradeRecords(t, "../../usage/testdata/upgrade-v121.jsonl"))
	require.NoError(t, err)
	var openings []reservation.UpgradeOpening
	for _, counter := range counters {
		scope := map[string]limits.Scope{"account": limits.ScopeAccount, "key": limits.ScopeKey, "team": limits.ScopeTeam}[counter.Kind]
		dimension := map[string]limits.Dimension{"spend": limits.DimensionSpend, "tokens": limits.DimensionTokens}[counter.Counter]
		if scope == "" || dimension == "" {
			continue
		}
		start := counter.Start
		if !rekey.IsZero() && start.Equal(upgradeWindowStart(counter.Interval, upgradeFixtureAt)) {
			start = upgradeWindowStart(counter.Interval, rekey)
		}
		openings = append(openings, reservation.UpgradeOpening{Meter: reservation.Meter{Scope: scope, Holder: counter.Holder, Dimension: dimension, Interval: counter.Interval}, Start: start, Consumed: counter.Amount})
	}
	out.budgets, err = reservation.UpgradeBudgets(out.holders, openings, at, operation)
	require.NoError(t, err)
	return out
}

func writeUpgradeRecords(t *testing.T, store storage.KVStore, records []storage.TransferRecord) {
	t.Helper()
	mutations := make([]storage.CompareAndSwapMutation, 0, len(records))
	for _, record := range records {
		require.Zero(t, record.ExpiresAtMillis, record.Key)
		mutations = append(mutations, storage.CompareAndSwapMutation{Key: record.Key, NewValue: record.Value})
	}
	require.NoError(t, store.CompareAndSwapBatch(t.Context(), mutations))
}

func captureUpgradeView(t *testing.T, store storage.KVStore) upgradeView {
	t.Helper()
	incarnation := ""
	if provider, ok := store.(storage.IncarnationProvider); ok {
		var err error
		incarnation, err = provider.ObserveIncarnation(t.Context())
		require.NoError(t, err)
	}
	transfer, err := storage.OpenRecordTransfer(t.Context(), store, incarnation)
	require.NoError(t, err)
	view := upgradeView{}
	require.NoError(t, transfer.Enumerate(t.Context(), func(record storage.TransferRecord) error { view[record.Key] = record; return nil }))
	return view
}

// requireUpgradedHistories proves the recovery checks: no unknown account
// budget history, no unknown key budget history, and a known team history.
func requireUpgradedHistories(t *testing.T, view upgradeView, teamHistory string) {
	t.Helper()
	var unknownAccounts int64
	accounts := 0
	for key, record := range view {
		if !strings.HasPrefix(key, account.StoragePrefix+"account:") {
			continue
		}
		stored, err := account.VerifyRecoveryRecord(key, record.Value)
		require.NoError(t, err)
		unknown, err := reservation.CheckBackupLimits(t.Context(), view, limits.ScopeAccount, stored.Account.ID, stored.Account.Limits)
		require.NoError(t, err)
		unknownAccounts += unknown
		accounts++
	}
	require.Equal(t, 3, accounts)
	require.Zero(t, unknownAccounts, "unknown_account_budget_histories")
	report, err := apikey.VerifyRecoverySnapshot(t.Context(), view, func(context.Context, apikey.APIKey) (bool, bool, error) { return false, false, nil })
	require.NoError(t, err)
	require.Equal(t, apikey.RecoveryReport{Keys: 3, HashIndexes: 3}, report)
	known, err := reservation.CheckBackupHistory(t.Context(), view, reservation.Meter{Scope: limits.ScopeTeam, Holder: upgradeTeam, Dimension: limits.DimensionSpend, Interval: limits.IntervalMonth}, teamHistory)
	require.NoError(t, err)
	require.True(t, known)
	for key, record := range view {
		if strings.HasPrefix(key, reservation.StoragePrefix) {
			_, err := reservation.VerifyBackupRecord(t.Context(), view, record)
			require.NoError(t, err, key)
		}
	}
}

// requireUpgradedAdmission reads each holder through its live repository and
// proves that its first reservation stops at the limit less the opening.
func requireUpgradedAdmission(t *testing.T, store storage.KVStore, authority storage.TimeBoundStore, db *sqlstore.DB) {
	t.Helper()
	ledger, err := reservation.Open(authority)
	require.NoError(t, err)
	accounts, err := account.Open(store)
	require.NoError(t, err)
	keys, err := apikey.Open(store)
	require.NoError(t, err)
	people, err := identity.Open(db)
	require.NoError(t, err)
	owner, err := accounts.GetByID(t.Context(), upgradeAccount)
	require.NoError(t, err)
	key, err := keys.GetByID(t.Context(), upgradeKey)
	require.NoError(t, err)
	team, err := people.Teams.GetByID(t.Context(), upgradeTeam)
	require.NoError(t, err)
	require.Equal(t, upgradeAccount, key.APIKey.AccountID)

	// Policy refresh accepts the team history without a fresh grant.
	claims, ok := people.Teams.(identity.TeamBudgetHistory)
	require.True(t, ok)
	require.NoError(t, ledger.InitializeTeamHistory(t.Context(), claims, upgradeTeam, team.Team.Budget.Interval, team.Team.Budget.HistoryID))

	accountRevision := strconv.FormatUint(owner.Revision, 10)
	keyRevision := strconv.FormatUint(key.Revision, 10)
	teamRevision := strconv.FormatUint(team.Revision, 10)
	for _, test := range []struct {
		name    string
		rule    reservation.Rule
		opening int64
	}{
		{"account spend", reservation.Rule{Meter: reservation.Meter{Scope: limits.ScopeAccount, Holder: upgradeAccount, Dimension: limits.DimensionSpend, Interval: owner.Account.Limits.Spend.Interval}, Limit: owner.Account.Limits.Spend.Limit, HistoryID: owner.Account.Limits.Spend.HistoryID, PolicyRevision: accountRevision}, 36012000},
		{"account tokens", reservation.Rule{Meter: reservation.Meter{Scope: limits.ScopeAccount, Holder: upgradeAccount, Dimension: limits.DimensionTokens, Interval: owner.Account.Limits.Tokens.Interval}, Limit: owner.Account.Limits.Tokens.Limit, HistoryID: owner.Account.Limits.Tokens.HistoryID, PolicyRevision: accountRevision}, 90},
		{"key spend", reservation.Rule{Meter: reservation.Meter{Scope: limits.ScopeKey, Holder: upgradeKey, Dimension: limits.DimensionSpend, Interval: key.APIKey.Limits.Spend.Interval}, Limit: key.APIKey.Limits.Spend.Limit, HistoryID: key.APIKey.Limits.Spend.HistoryID, PolicyRevision: keyRevision}, 36009000},
		{"team spend", reservation.Rule{Meter: reservation.Meter{Scope: limits.ScopeTeam, Holder: upgradeTeam, Dimension: limits.DimensionSpend, Interval: team.Team.Budget.Interval}, Limit: team.Team.Budget.Limit, HistoryID: team.Team.Budget.HistoryID, PolicyRevision: teamRevision}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			attempt := func(bound int64) reservation.Attempt {
				return reservation.Attempt{
					ID: rand.Text(), RequestID: rand.Text(), AccountID: upgradeAccount, KeyID: upgradeKey, TeamID: upgradeTeam,
					OfferingID: "fixture/model", CatalogGeneration: "generation", Operation: "chat",
					Valuation: reservation.Valuation{Version: reservation.ArithmeticVersion, Components: []reservation.Component{{Unit: "output", Price: reservation.Price{USD: "0.000000001", PerUnits: 1}}}},
					Bound:     reservation.Quantities{"output": bound}, TokenBound: bound,
					Rules: []reservation.Rule{test.rule},
				}
			}
			room := test.rule.Limit - test.opening
			_, err := ledger.Reserve(t.Context(), attempt(room+1))
			require.ErrorIs(t, err, reservation.ErrExhausted)
			_, err = ledger.Reserve(t.Context(), attempt(room))
			require.NoError(t, err)
			_, err = ledger.Reserve(t.Context(), attempt(1))
			require.ErrorIs(t, err, reservation.ErrExhausted)
		})
	}
	// The fixture limits are the ones the plan names.
	require.EqualValues(t, 5000000000, owner.Account.Limits.Spend.Limit)
	require.EqualValues(t, 1000000000, key.APIKey.Limits.Spend.Limit)
	require.EqualValues(t, 2000000000, team.Team.Budget.Limit)
}

// waitPastNearUTCDayBoundary waits until 00:00 UTC has passed when it is less
// than two minutes away. The admission test reads the store time once and then
// reserves on the real clock, and every day, week, and month window starts at
// 00:00 UTC, so the windows it converts must be the windows it reserves in.
func waitPastNearUTCDayBoundary(t *testing.T) {
	t.Helper()
	now := time.Now().UTC()
	next := now.Truncate(24 * time.Hour).Add(24 * time.Hour)
	if wait := next.Sub(now); wait < 2*time.Minute {
		t.Logf("waiting %s for 00:00 UTC to pass", wait+5*time.Second)
		time.Sleep(wait + 5*time.Second)
	}
}

func TestUpgradeFixtureHoldersAdmitBelowLimit(t *testing.T) {
	for _, backend := range []string{"badger", "valkey"} {
		t.Run(backend, func(t *testing.T) {
			store, authority := holderBackend(t, backend)
			waitPastNearUTCDayBoundary(t)
			now, err := authority.AuthorityTime(t.Context())
			require.NoError(t, err)
			db, _ := upgradeTeamDB(t)
			out := upgradePipeline(t, db, "su4b-admission", now, now)
			require.Len(t, out.teams, 1)
			writeUpgradeRecords(t, store, out.records())
			requireUpgradedHistories(t, captureUpgradeView(t, store), out.teams[0].HistoryID)
			requireUpgradedAdmission(t, store, authority, db)
		})
	}
}

func TestUpgradeFixtureIsDeterministic(t *testing.T) {
	first, firstTeam := upgradeTeamDB(t)
	second, _ := upgradeTeamDB(t)
	a := upgradePipeline(t, first, "su4b-fixture", upgradeFixtureAt, time.Time{})
	b := upgradePipeline(t, second, "su4b-fixture", upgradeFixtureAt, time.Time{})
	require.Equal(t, a, b)
	var recordA, recordB string
	require.NoError(t, first.QueryRowContext(t.Context(), `SELECT record FROM teams`).Scan(&recordA))
	require.NoError(t, second.QueryRowContext(t.Context(), `SELECT record FROM teams`).Scan(&recordB))
	require.Equal(t, recordA, recordB)
	require.NotEqual(t, firstTeam, recordA)

	// At the fixture time each window opens at its v1.2.1 consumption.
	opened := map[string]int64{}
	for _, record := range a.budgets {
		if !strings.HasPrefix(record.Key, reservation.StoragePrefix+"meter:") {
			continue
		}
		var state reservation.WindowState
		require.NoError(t, json.Unmarshal(record.Value, &state))
		require.Equal(t, state.SeedConsumed, state.Consumed)
		opened[string(state.Meter.Scope)+"/"+state.Meter.Holder+"/"+string(state.Meter.Dimension)] = state.Consumed
	}
	require.Equal(t, map[string]int64{
		"account/acct-alpha/spend":       36012000,
		"account/acct-alpha/token":       90,
		"account/acct-beta/spend":        3000,
		"key/" + upgradeKey + "/spend":   36009000,
		"team/" + upgradeTeam + "/spend": 0,
	}, opened)
}

func TestUpgradeFixtureLaterWindowOpensAtZero(t *testing.T) {
	db, _ := upgradeTeamDB(t)
	later := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	out := upgradePipeline(t, db, "su4b-fixture", later, time.Time{})
	windows := 0
	for _, record := range out.budgets {
		if !strings.HasPrefix(record.Key, reservation.StoragePrefix+"meter:") {
			continue
		}
		var state reservation.WindowState
		require.NoError(t, json.Unmarshal(record.Value, &state))
		require.Equal(t, upgradeWindowStart(state.Meter.Interval, later), state.Window.Start.UTC())
		require.Zero(t, state.SeedConsumed)
		require.Zero(t, state.Consumed)
		windows++
	}
	require.Equal(t, 5, windows)
}

// TestUpgradeAfterRollbackKeepsTeamOrigin states the rule for a new operation
// after a rolled-back first operation. The rollback deletes the namespaced
// budget records. The SQL schema, the origin row, and the team record stay,
// and v1.2.1 can write the team record again without the history ID. In both
// states the new operation gives new account and key history IDs and keeps
// the team history ID of the first operation.
func TestUpgradeAfterRollbackKeepsTeamOrigin(t *testing.T) {
	for _, test := range []struct {
		name          string
		rewriteRecord bool
	}{
		{"team record keeps the history ID", false},
		{"v1.2.1 wrote the team record again", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireUpgradeAfterRollback(t, test.rewriteRecord)
		})
	}
}

func requireUpgradeAfterRollback(t *testing.T, rewriteRecord bool) {
	t.Helper()
	db, original := upgradeTeamDB(t)
	firstStore, firstAuthority := holderBackend(t, "badger")
	now, err := firstAuthority.AuthorityTime(t.Context())
	require.NoError(t, err)
	first := upgradePipeline(t, db, "su4b-first", now, now)
	writeUpgradeRecords(t, firstStore, first.records())
	requireUpgradedHistories(t, captureUpgradeView(t, firstStore), first.teams[0].HistoryID)
	var upgraded string
	require.NoError(t, db.QueryRowContext(t.Context(), db.Bind(`SELECT record FROM teams WHERE id = ?`), upgradeTeam).Scan(&upgraded))
	require.NotEqual(t, original, upgraded)

	// Roll back: start from an empty budget namespace. The origin row keeps
	// the first history ID. In one state, v1.2.1 wrote the team record again
	// without the history ID.
	if rewriteRecord {
		_, err = db.ExecContext(t.Context(), db.Bind(`UPDATE teams SET record = ? WHERE id = ?`), original, upgradeTeam)
		require.NoError(t, err)
	}
	secondStore, secondAuthority := holderBackend(t, "badger")
	second := upgradePipeline(t, db, "su4b-second", now, now)
	writeUpgradeRecords(t, secondStore, second.records())
	var record string
	require.NoError(t, db.QueryRowContext(t.Context(), db.Bind(`SELECT record FROM teams WHERE id = ?`), upgradeTeam).Scan(&record))
	require.Equal(t, upgraded, record)

	require.Equal(t, first.teams, second.teams)
	firstIDs, secondIDs := map[string]string{}, map[string]string{}
	for _, holder := range first.holders {
		for _, budget := range holder.Budgets {
			firstIDs[holder.ID+"/"+string(budget.Dimension)] = budget.HistoryID
		}
	}
	for _, holder := range second.holders {
		for _, budget := range holder.Budgets {
			secondIDs[holder.ID+"/"+string(budget.Dimension)] = budget.HistoryID
		}
	}
	require.Len(t, secondIDs, 5)
	for id, history := range secondIDs {
		if strings.HasPrefix(id, upgradeTeam) {
			require.Equal(t, firstIDs[id], history, id)
		} else {
			require.NotEqual(t, firstIDs[id], history, id)
		}
	}

	// The SQL row, the team record, and the budget head agree.
	var origin string
	var allowed int
	require.NoError(t, db.QueryRowContext(t.Context(), db.Bind(`SELECT history_id, initialize_allowed FROM team_budget_origins WHERE team_id = ?`), upgradeTeam).Scan(&origin, &allowed))
	require.Equal(t, first.teams[0].HistoryID, origin)
	require.Zero(t, allowed)
	requireUpgradedHistories(t, captureUpgradeView(t, secondStore), origin)
	requireUpgradedAdmission(t, secondStore, secondAuthority, db)
}
