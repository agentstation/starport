package identity

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/policyrecord"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/stretchr/testify/require"
)

const upgradeFixtureTeam = "cbb37fe3-8d74-41e3-8846-d3b342c263b1"

type upgradeTeamRow struct {
	ID       string `json:"id"`
	Revision uint64 `json:"revision"`
	Record   string `json:"record"`
}

// upgradeHistoryCalls gives deterministic history IDs and counts the calls.
type upgradeHistoryCalls struct{ calls []string }

func (c *upgradeHistoryCalls) id(teamID, interval string) (string, error) {
	c.calls = append(c.calls, teamID+"/"+interval)
	return "upgrade-history-" + teamID + "-" + interval, nil
}

func TestUpgradeTeamBudgetsSetsHistoryOnce(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			db := identityReplayDB(t, identityReplayConfig(t, backend))
			fixture := loadUpgradeTeams(t)
			insertUpgradeTeam(t, db, fixture)
			// Migration 0011 backfills an empty origin row for each existing team.
			insertUpgradeOrigin(t, db, fixture.ID, "", 0)
			// A team without a budget and without an origin row gets an empty row.
			insertUpgradeTeam(t, db, upgradeTeamFixture(t, "team-plain", nil))
			// A team with a budget and without an origin row gets a full row.
			insertUpgradeTeam(t, db, upgradeTeamFixture(t, "team-gamma", &limits.TeamBudget{Limit: 700, Interval: limits.IntervalWeek}))
			before := readUpgradeRows(t, db)

			ids := &upgradeHistoryCalls{}
			budgets, err := UpgradeTeamBudgets(t.Context(), db, ids.id)
			require.NoError(t, err)
			require.Equal(t, []UpgradeTeamBudget{
				{TeamID: fixture.ID, Interval: limits.IntervalMonth, HistoryID: "upgrade-history-" + fixture.ID + "-month"},
				{TeamID: "team-gamma", Interval: limits.IntervalWeek, HistoryID: "upgrade-history-team-gamma-week"},
			}, budgets)
			require.Equal(t, []string{fixture.ID + "/month", "team-gamma/week"}, ids.calls)

			after := readUpgradeRows(t, db)
			require.Equal(t, upgradeOriginRow{HistoryID: budgets[0].HistoryID}, after.origins[fixture.ID])
			require.Equal(t, upgradeOriginRow{HistoryID: budgets[1].HistoryID}, after.origins["team-gamma"])
			require.Equal(t, upgradeOriginRow{}, after.origins["team-plain"])
			require.Len(t, after.origins, 3)
			require.Equal(t, before.teams["team-plain"], after.teams["team-plain"])
			for _, budget := range budgets {
				requireUpgradedTeam(t, before.teams[budget.TeamID], after.teams[budget.TeamID], budget.HistoryID)
			}

			// A second run with the same IDs changes no row and asks for no ID.
			again := &upgradeHistoryCalls{}
			repeated, err := UpgradeTeamBudgets(t.Context(), db, again.id)
			require.NoError(t, err)
			require.Equal(t, budgets, repeated)
			require.Empty(t, again.calls)
			require.Equal(t, after, readUpgradeRows(t, db))
		})
	}
}

func TestUpgradeTeamBudgetsKeepsRetainedOrigin(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			db := identityReplayDB(t, identityReplayConfig(t, backend))
			fixture := loadUpgradeTeams(t)
			insertUpgradeTeam(t, db, fixture)
			// A rolled-back first operation keeps its SQL origin row. The v1.2.1
			// team record comes back without a history ID.
			insertUpgradeOrigin(t, db, fixture.ID, "first-operation-history", 0)
			before := readUpgradeRows(t, db)

			ids := &upgradeHistoryCalls{}
			budgets, err := UpgradeTeamBudgets(t.Context(), db, ids.id)
			require.NoError(t, err)
			require.Equal(t, []UpgradeTeamBudget{{TeamID: fixture.ID, Interval: limits.IntervalMonth, HistoryID: "first-operation-history"}}, budgets)
			require.Empty(t, ids.calls)
			after := readUpgradeRows(t, db)
			require.Equal(t, before.origins, after.origins)
			requireUpgradedTeam(t, before.teams[fixture.ID], after.teams[fixture.ID], "first-operation-history")
		})
	}
}

func TestUpgradeTeamBudgetsRefusesWithoutChange(t *testing.T) {
	failing := func(string, string) (string, error) { return "", errors.New("no ID") }
	empty := func(string, string) (string, error) { return "", nil }
	for name, test := range map[string]struct {
		setup func(*testing.T, *sqlstore.DB)
		newID UpgradeHistoryIDs
		team  string
	}{
		"different record history": {
			setup: func(t *testing.T, db *sqlstore.DB) {
				insertUpgradeTeam(t, db, upgradeTeamFixture(t, "team-z", &limits.TeamBudget{Limit: 5, Interval: limits.IntervalDay, HistoryID: "record-history"}))
				insertUpgradeOrigin(t, db, "team-z", "origin-history", 0)
			},
		},
		"initialization allowed": {
			setup: func(t *testing.T, db *sqlstore.DB) {
				insertUpgradeTeam(t, db, upgradeTeamFixture(t, "team-z", &limits.TeamBudget{Limit: 5, Interval: limits.IntervalDay}))
				insertUpgradeOrigin(t, db, "team-z", "", 1)
			},
		},
		"record for another row": {
			setup: func(t *testing.T, db *sqlstore.DB) {
				row := upgradeTeamFixture(t, "team-y", nil)
				row.ID = "team-z"
				insertUpgradeTeam(t, db, row)
			},
		},
		"record that does not decode": {
			setup: func(t *testing.T, db *sqlstore.DB) {
				insertUpgradeTeam(t, db, upgradeTeamRow{ID: "team-z", Revision: 1, Record: `{"schema_version":1`})
			},
		},
		"history ID source fails": {
			setup: func(t *testing.T, db *sqlstore.DB) {
				insertUpgradeTeam(t, db, upgradeTeamFixture(t, "team-z", &limits.TeamBudget{Limit: 5, Interval: limits.IntervalDay}))
			},
			newID: failing,
			team:  upgradeFixtureTeam,
		},
		"empty history ID": {
			setup: func(t *testing.T, db *sqlstore.DB) {
				insertUpgradeTeam(t, db, upgradeTeamFixture(t, "team-z", &limits.TeamBudget{Limit: 5, Interval: limits.IntervalDay}))
			},
			newID: empty,
			team:  upgradeFixtureTeam,
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := identityReplayDB(t, identityReplayConfig(t, "sqlite"))
			// The fixture team sorts first, so its update must roll back.
			insertUpgradeTeam(t, db, loadUpgradeTeams(t))
			test.setup(t, db)
			before := readUpgradeRows(t, db)
			newID := test.newID
			if newID == nil {
				newID = (&upgradeHistoryCalls{}).id
			}
			budgets, err := UpgradeTeamBudgets(t.Context(), db, newID)
			require.Error(t, err)
			team := test.team
			if team == "" {
				team = "team-z"
			}
			require.ErrorContains(t, err, `"`+team+`"`)
			require.Nil(t, budgets)
			require.Equal(t, before, readUpgradeRows(t, db))
		})
	}
	_, err := UpgradeTeamBudgets(t.Context(), nil, (&upgradeHistoryCalls{}).id)
	require.ErrorIs(t, err, ErrRepositoryRequired)
}

func loadUpgradeTeams(t *testing.T) upgradeTeamRow {
	t.Helper()
	data, err := os.ReadFile("testdata/upgrade-v121-teams.jsonl")
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 1)
	var row upgradeTeamRow
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &row, json.RejectUnknownMembers(true)))
	require.Equal(t, upgradeFixtureTeam, row.ID)
	return row
}

func upgradeTeamFixture(t *testing.T, id string, budget *limits.TeamBudget) upgradeTeamRow {
	t.Helper()
	at := time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
	data, err := policyrecord.Marshal(teamRecord{SchemaVersion: StorageSchemaVersion, Revision: 3, Team: Team{ID: id, Name: id, Budget: budget, CreatedAt: at, UpdatedAt: at}})
	require.NoError(t, err)
	return upgradeTeamRow{ID: id, Revision: 3, Record: string(data)}
}

func insertUpgradeTeam(t *testing.T, db *sqlstore.DB, row upgradeTeamRow) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), db.Bind(`INSERT INTO teams (id, revision, record) VALUES (?, ?, ?)`), row.ID, row.Revision, row.Record)
	require.NoError(t, err)
}

func insertUpgradeOrigin(t *testing.T, db *sqlstore.DB, teamID, historyID string, allowed int) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), db.Bind(`INSERT INTO team_budget_origins (team_id, history_id, initialize_allowed) VALUES (?, ?, ?)`), teamID, historyID, allowed)
	require.NoError(t, err)
}

type upgradeOriginRow struct {
	HistoryID string
	Allowed   int
}

type upgradeRows struct {
	teams   map[string]upgradeTeamRow
	origins map[string]upgradeOriginRow
}

func readUpgradeRows(t *testing.T, db *sqlstore.DB) upgradeRows {
	t.Helper()
	result := upgradeRows{teams: map[string]upgradeTeamRow{}, origins: map[string]upgradeOriginRow{}}
	rows, err := db.QueryContext(t.Context(), `SELECT id, revision, record FROM teams`)
	require.NoError(t, err)
	for rows.Next() {
		var row upgradeTeamRow
		require.NoError(t, rows.Scan(&row.ID, &row.Revision, &row.Record))
		result.teams[row.ID] = row
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	rows, err = db.QueryContext(t.Context(), `SELECT team_id, history_id, initialize_allowed FROM team_budget_origins`)
	require.NoError(t, err)
	for rows.Next() {
		var id string
		var origin upgradeOriginRow
		require.NoError(t, rows.Scan(&id, &origin.HistoryID, &origin.Allowed))
		result.origins[id] = origin
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	return result
}

// requireUpgradedTeam proves that only the budget history ID changed and that
// the strict recovery decode accepts the converted record.
func requireUpgradedTeam(t *testing.T, before, after upgradeTeamRow, historyID string) {
	t.Helper()
	require.Equal(t, before.ID, after.ID)
	require.Equal(t, before.Revision, after.Revision)
	var strict teamRecord
	require.NoError(t, json.Unmarshal([]byte(after.Record), &strict, json.RejectUnknownMembers(true)), fmt.Sprintf("team %s", after.ID))
	converted, err := decodeTeam(after.Record)
	require.NoError(t, err)
	original, err := decodeTeam(before.Record)
	require.NoError(t, err)
	require.Empty(t, original.Team.Budget.HistoryID)
	require.Equal(t, historyID, converted.Team.Budget.HistoryID)
	original.Team.Budget.HistoryID = historyID
	require.Equal(t, original, converted)
	require.Equal(t, strict, converted)
}
