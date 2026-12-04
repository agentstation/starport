package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentstation/starport/internal/policyrecord"
	"github.com/agentstation/starport/internal/sqlstore"
)

// UpgradeTeamBudget is one converted team spend budget and its history ID.
type UpgradeTeamBudget struct {
	TeamID    string
	Interval  string
	HistoryID string
}

// UpgradeHistoryIDs gives the new history ID of one team spend budget.
// The budget owner supplies it. This package cannot import that owner.
type UpgradeHistoryIDs func(teamID, interval string) (string, error)

type upgradeTeam struct {
	id       string
	revision uint64
	record   string
}

// UpgradeTeamBudgets gives each v1.2.1 team budget a history ID in one SQL
// transaction. The schema must include team_budget_origins.
//
// Input: the teams and team_budget_origins tables. Output: the same tables
// and one value for each team with a budget, sorted by team ID. A team
// without an origin row gets one. For a team with a budget, a non-empty
// origin history ID stays. An empty one gets the ID that newID gives. The team
// record then gets that ID. The team revision, the record revision, and the
// times do not change, and initialize_allowed stays 0. A second run with
// the same newID changes no row.
//
// Drops: none. The function refuses, with the team named, a record that does
// not decode or does not match its row, an origin row that allows
// initialization, and a record whose history ID differs from its origin row.
func UpgradeTeamBudgets(ctx context.Context, db *sqlstore.DB, newID UpgradeHistoryIDs) (budgets []UpgradeTeamBudget, resultErr error) {
	if db == nil || newID == nil {
		return nil, ErrRepositoryRequired
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, tx.Rollback())
		}
	}()
	teams, err := readUpgradeTeams(ctx, db, tx)
	if err != nil {
		return nil, err
	}
	for _, team := range teams {
		budget, err := upgradeTeamBudget(ctx, db, tx, team, newID)
		if err != nil {
			return nil, fmt.Errorf("upgrade team %q: %w", team.id, err)
		}
		if budget != nil {
			budgets = append(budgets, *budget)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return budgets, nil
}

func readUpgradeTeams(ctx context.Context, db *sqlstore.DB, tx *sql.Tx) (teams []upgradeTeam, resultErr error) {
	rows, err := tx.QueryContext(ctx, db.Bind(`SELECT id, revision, record FROM teams ORDER BY id`))
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	for rows.Next() {
		var team upgradeTeam
		if err := rows.Scan(&team.id, &team.revision, &team.record); err != nil {
			return nil, err
		}
		teams = append(teams, team)
	}
	return teams, rows.Err()
}

func upgradeTeamBudget(ctx context.Context, db *sqlstore.DB, tx *sql.Tx, team upgradeTeam, newID UpgradeHistoryIDs) (*UpgradeTeamBudget, error) {
	if len(team.record) > policyrecord.MaxBytes {
		return nil, policyrecord.ErrTooLarge
	}
	stored, err := decodeTeam(team.record)
	if err != nil {
		return nil, err
	}
	if stored.Team.ID != team.id || stored.Revision != team.revision {
		return nil, fmt.Errorf("%w: record does not match its row", ErrCorruptTeam)
	}
	var origin string
	var allowed int
	err = tx.QueryRowContext(ctx, db.Bind(`SELECT history_id, initialize_allowed FROM team_budget_origins WHERE team_id = ?`), team.id).Scan(&origin, &allowed)
	found := !errors.Is(err, sql.ErrNoRows)
	if err != nil && found {
		return nil, err
	}
	if allowed != 0 {
		return nil, fmt.Errorf("%w: origin row allows initialization", ErrCorruptTeam)
	}
	budget := stored.Team.Budget
	if budget == nil {
		if !found {
			_, err = tx.ExecContext(ctx, db.Bind(`INSERT INTO team_budget_origins (team_id, history_id, initialize_allowed) VALUES (?, '', 0)`), team.id)
		}
		return nil, err
	}
	historyID := origin
	if historyID == "" {
		if historyID, err = newID(team.id, budget.Interval); err != nil {
			return nil, err
		}
		if !validID(historyID) {
			return nil, fmt.Errorf("%w: new history ID is not valid", ErrCorruptTeam)
		}
	}
	if budget.HistoryID != "" && budget.HistoryID != historyID {
		return nil, fmt.Errorf("%w: record history ID differs from its origin row", ErrCorruptTeam)
	}
	switch {
	case !found:
		_, err = tx.ExecContext(ctx, db.Bind(`INSERT INTO team_budget_origins (team_id, history_id, initialize_allowed) VALUES (?, ?, 0)`), team.id, historyID)
	case origin == "":
		err = execOne(ctx, tx, db.Bind(`UPDATE team_budget_origins SET history_id = ? WHERE team_id = ? AND history_id = '' AND initialize_allowed = 0`), historyID, team.id)
	}
	if err != nil {
		return nil, err
	}
	if budget.HistoryID == "" {
		stored.Team.Budget.HistoryID = historyID
		data, err := policyrecord.Marshal(stored)
		if err != nil {
			return nil, err
		}
		if err := execOne(ctx, tx, db.Bind(`UPDATE teams SET record = ? WHERE id = ? AND revision = ?`), string(data), team.id, team.revision); err != nil {
			return nil, err
		}
	}
	return &UpgradeTeamBudget{TeamID: team.id, Interval: budget.Interval, HistoryID: historyID}, nil
}

func execOne(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		err = fmt.Errorf("%w: upgrade changed %d rows", ErrCorruptTeam, count)
	}
	return err
}
