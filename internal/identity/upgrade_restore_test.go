package identity

import (
	"testing"

	"github.com/agentstation/starport/internal/limits"
	"github.com/stretchr/testify/require"
)

// TestRestoreUpgradeTeamRowsUndoesTheConversion snapshots the team rows,
// converts the budgets, and restores the snapshot. The rows match the
// snapshot, a second restore changes no row, and a later conversion with
// other history IDs gives each budget the new ID.
func TestRestoreUpgradeTeamRowsUndoesTheConversion(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			db := identityReplayDB(t, identityReplayConfig(t, backend))
			fixture := loadUpgradeTeams(t)
			insertUpgradeTeam(t, db, fixture)
			insertUpgradeOrigin(t, db, fixture.ID, "", 0)
			insertUpgradeTeam(t, db, upgradeTeamFixture(t, "team-plain", nil))
			insertUpgradeTeam(t, db, upgradeTeamFixture(t, "team-gamma", &limits.TeamBudget{Limit: 700, Interval: limits.IntervalWeek}))
			before := readUpgradeRows(t, db)

			snapshot, err := ReadUpgradeTeamRows(t.Context(), db)
			require.NoError(t, err)
			require.Len(t, snapshot.Teams, 3)
			require.Equal(t, []UpgradeTeamOrigin{{TeamID: fixture.ID}}, snapshot.Origins)

			_, err = UpgradeTeamBudgets(t.Context(), db, (&upgradeHistoryCalls{}).id)
			require.NoError(t, err)
			require.NotEqual(t, before, readUpgradeRows(t, db))

			require.NoError(t, RestoreUpgradeTeamRows(t.Context(), db, snapshot))
			require.Equal(t, before, readUpgradeRows(t, db))
			require.NoError(t, RestoreUpgradeTeamRows(t.Context(), db, snapshot))
			require.Equal(t, before, readUpgradeRows(t, db))

			// A conversion after the restore takes the IDs of the new run, not
			// the IDs of the run that the restore undid.
			budgets, err := UpgradeTeamBudgets(t.Context(), db, func(teamID, interval string) (string, error) {
				return "next-history-" + teamID + "-" + interval, nil
			})
			require.NoError(t, err)
			for _, budget := range budgets {
				require.Equal(t, "next-history-"+budget.TeamID+"-"+budget.Interval, budget.HistoryID)
				requireUpgradedTeam(t, before.teams[budget.TeamID], readUpgradeRows(t, db).teams[budget.TeamID], budget.HistoryID)
			}
		})
	}
}

// TestRestoreUpgradeTeamRowsRefusesWithoutChange refuses a snapshot that no
// longer matches the teams table and changes no row.
func TestRestoreUpgradeTeamRowsRefusesWithoutChange(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			db := identityReplayDB(t, identityReplayConfig(t, backend))
			fixture := loadUpgradeTeams(t)
			insertUpgradeTeam(t, db, fixture)
			insertUpgradeOrigin(t, db, fixture.ID, "", 0)
			snapshot, err := ReadUpgradeTeamRows(t.Context(), db)
			require.NoError(t, err)
			_, err = UpgradeTeamBudgets(t.Context(), db, (&upgradeHistoryCalls{}).id)
			require.NoError(t, err)

			// A team that the snapshot does not hold.
			insertUpgradeTeam(t, db, upgradeTeamFixture(t, "team-late", nil))
			converted := readUpgradeRows(t, db)
			require.ErrorIs(t, RestoreUpgradeTeamRows(t.Context(), db, snapshot), ErrCorruptTeam)
			require.Equal(t, converted, readUpgradeRows(t, db))

			// A revision that moved after the snapshot.
			moved := snapshot
			moved.Teams = append([]UpgradeTeamRow(nil), snapshot.Teams...)
			moved.Teams = append(moved.Teams, UpgradeTeamRow{ID: "team-late", Revision: 4, Record: converted.teams["team-late"].Record})
			require.ErrorIs(t, RestoreUpgradeTeamRows(t.Context(), db, moved), ErrCorruptTeam)
			require.Equal(t, converted, readUpgradeRows(t, db))

			_, err = ReadUpgradeTeamRows(t.Context(), nil)
			require.ErrorIs(t, err, ErrRepositoryRequired)
			require.ErrorIs(t, RestoreUpgradeTeamRows(t.Context(), nil, snapshot), ErrRepositoryRequired)
		})
	}
}
