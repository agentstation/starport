package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

// ErrUpgradeSourceUnknown reports a schema history that no upgrade path
// accepts. A refusal changes nothing.
var ErrUpgradeSourceUnknown = errors.New("SQL schema history is not a supported upgrade source")

// upgradeV12Migrations is the exact history that v1.2.0 and v1.2.1 apply.
// It is a historical fact, so it stays a literal when the embedded set grows.
var upgradeV12Migrations = []string{
	"0001_baseline.sql",
	"0002_account_templates.sql",
	"0003_identity.sql",
	"0004_account_grants.sql",
	"0005_incident_transitions.sql",
	"0006_audit_log.sql",
	"0007_audit_request_id.sql",
}

// upgradeRolledBackMigrations is the history that a rolled-back v1.2 upgrade
// keeps. Rollback keeps the forward schema, which v1.2.1 ignores.
var upgradeRolledBackMigrations = append(slices.Clip(upgradeV12Migrations),
	"0008_authorization_revision.sql",
	"0009_catalog_recovery.sql",
	"0010_catalog_bootstrap.sql",
	"0011_team_budget_origins.sql",
	"0012_migration_reconciliation.sql",
	"0013_deployment_configuration.sql",
	"0014_audit_chain.sql",
	"0015_directory_user_keys.sql",
)

// UpgradeV12Migrations returns the schema history of v1.2.0 and v1.2.1.
func UpgradeV12Migrations() []string { return slices.Clone(upgradeV12Migrations) }

// UpgradeRolledBackMigrations returns the schema history that a rolled-back
// v1.2 upgrade leaves.
func UpgradeRolledBackMigrations() []string { return slices.Clone(upgradeRolledBackMigrations) }

// UpgradeSource is the SQL part of an upgrade source fingerprint.
type UpgradeSource struct {
	// SchemaHistory reports whether schema_migrations exists.
	SchemaHistory bool
	// Migrations lists the applied migration names in name order.
	Migrations []string
	// RecoveryTable reports whether catalog_recovery exists.
	RecoveryTable bool
	// RecoveryRows counts every catalog_recovery row of every deployment.
	RecoveryRows int64
	// Recovery is the only row when RecoveryRows is 1, and nil otherwise.
	Recovery *UpgradeRecoveryRecord
}

// UpgradeRecoveryRecord is the boundary state of one catalog_recovery row.
// It carries no evidence and grants no authority.
type UpgradeRecoveryRecord struct {
	DeploymentID string
	Epoch        int64
	Open         bool
}

// ReadUpgradeSource reads the SQL source fingerprint in one read-only
// transaction. It creates no table, migrates nothing, and changes no row.
func (db *DB) ReadUpgradeSource(ctx context.Context) (source UpgradeSource, resultErr error) {
	if db == nil || db.DB == nil {
		return source, ErrClosed
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return source, fmt.Errorf("read upgrade source: %w", err)
	}
	defer func() {
		if err := tx.Rollback(); !errors.Is(err, sql.ErrTxDone) {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	// A query on a missing table aborts a PostgreSQL transaction, so each
	// read first checks that its table exists.
	if source.SchemaHistory, err = recoveryTableExists(ctx, tx, db.dialect, "schema_migrations"); err != nil {
		return source, err
	}
	if source.SchemaHistory {
		if source.Migrations, err = readUpgradeMigrations(ctx, tx); err != nil {
			return source, err
		}
	}
	if source.RecoveryTable, err = recoveryTableExists(ctx, tx, db.dialect, "catalog_recovery"); err != nil {
		return source, err
	}
	if !source.RecoveryTable {
		return source, nil
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM catalog_recovery").Scan(&source.RecoveryRows); err != nil {
		return source, fmt.Errorf("read upgrade source: count catalog_recovery: %w", err)
	}
	if source.RecoveryRows != 1 {
		return source, nil
	}
	// Only epoch and gate_open are read: bootstrap_allowed is absent on a
	// schema that stopped between 0009 and 0010.
	var record UpgradeRecoveryRecord
	var opened int
	if err := tx.QueryRowContext(ctx, "SELECT deployment_id, epoch, gate_open FROM catalog_recovery").Scan(&record.DeploymentID, &record.Epoch, &opened); err != nil {
		return source, fmt.Errorf("read upgrade source: read catalog_recovery: %w", err)
	}
	if opened != 0 && opened != 1 {
		return source, fmt.Errorf("read upgrade source: catalog_recovery gate_open is %d", opened)
	}
	record.Open = opened == 1
	source.Recovery = &record
	return source, nil
}

func readUpgradeMigrations(ctx context.Context, tx *sql.Tx) (names []string, err error) {
	rows, err := tx.QueryContext(ctx, "SELECT name FROM schema_migrations ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("read upgrade source: read schema history: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	names = []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// UpgradeSchema applies the current migrations to a v1.2 schema. It never
// chains audit records, so every audit_log row keeps seq 0.
//
// It accepts an applied history that is an ordered prefix of the embedded
// set and that starts with the whole v1.2 history. That is the v1.2 history,
// the rolled-back history, and each history that an interrupted call leaves,
// because Migrate commits each file with its record. Any other history
// refuses with ErrUpgradeSourceUnknown before any change. The caller fences
// other writers and checks the rest of the fingerprint.
func (db *DB) UpgradeSchema(ctx context.Context) error {
	if db == nil || db.DB == nil {
		return ErrClosed
	}
	embedded, err := migrationNames(migrations, db.dialect)
	if err != nil {
		return err
	}
	source, err := db.ReadUpgradeSource(ctx)
	if err != nil {
		return err
	}
	if err := checkUpgradeSchemaHistory(source.Migrations, embedded); err != nil {
		return err
	}
	if err := db.Migrate(ctx); err != nil {
		return fmt.Errorf("upgrade schema: %w", err)
	}
	return nil
}

func checkUpgradeSchemaHistory(applied, embedded []string) error {
	if len(applied) < len(upgradeV12Migrations) || !slices.Equal(applied[:len(upgradeV12Migrations)], upgradeV12Migrations) {
		return fmt.Errorf("%w: %d applied migrations do not start with the v1.2 history", ErrUpgradeSourceUnknown, len(applied))
	}
	if len(applied) > len(embedded) {
		return fmt.Errorf("%w: %d applied migrations exceed the %d this binary knows", ErrUpgradeSourceUnknown, len(applied), len(embedded))
	}
	for i, name := range applied {
		if name != embedded[i] {
			return fmt.Errorf("%w: applied migration %q is not the next migration %q", ErrUpgradeSourceUnknown, name, embedded[i])
		}
	}
	return nil
}
