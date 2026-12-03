package sqlstore

import (
	"database/sql"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

// UpgradeTestConfigs exposes the isolated contract backends to the external
// upgrade test, which needs the audit package.
func UpgradeTestConfigs(t *testing.T) map[string]Config { return contractConfigs(t) }

// MigrateUpgradeTestHistory applies exactly the named embedded migrations, so
// a test builds a released schema from the files the binary ships.
func MigrateUpgradeTestHistory(t *testing.T, db *DB, names []string) {
	t.Helper()
	history := fstest.MapFS{}
	for _, name := range names {
		path := "migrations/" + db.dialect + "/" + name
		data, err := fs.ReadFile(migrations, path)
		require.NoError(t, err)
		history[path] = &fstest.MapFile{Data: data}
	}
	require.NoError(t, db.migrate(t.Context(), history))
}

// InsertUpgradeTestAuditRecords writes records with the v1.2 audit columns.
func InsertUpgradeTestAuditRecords(t *testing.T, db *DB, subjects ...string) {
	t.Helper()
	for _, subject := range subjects {
		_, err := db.ExecContext(t.Context(), db.Bind(`INSERT INTO audit_log (occurred_at, actor, action, subject, outcome, request_id) VALUES ('2026-01-01T00:00:00Z', 'key:ci', 'key.create', ?, 'ok', 'req')`), subject)
		require.NoError(t, err)
	}
}

func openUpgradeTestDB(t *testing.T, config Config) *DB {
	t.Helper()
	db, err := Open(config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db
}

type upgradeMigrationRow struct {
	name      string
	appliedAt string
}

func upgradeMigrationRows(t *testing.T, db *DB) []upgradeMigrationRow {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT name, CAST(applied_at AS TEXT) FROM schema_migrations ORDER BY name")
	if db.dialect == TypeMySQL {
		rows, err = db.QueryContext(t.Context(), "SELECT name, CAST(applied_at AS CHAR) FROM schema_migrations ORDER BY name")
	}
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var result []upgradeMigrationRow
	for rows.Next() {
		var row upgradeMigrationRow
		require.NoError(t, rows.Scan(&row.name, &row.appliedAt))
		result = append(result, row)
	}
	require.NoError(t, rows.Err())
	return result
}

func upgradeTableExists(t *testing.T, db *DB, table string) bool {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	require.NoError(t, err)
	defer func() { require.NoError(t, tx.Rollback()) }()
	present, err := recoveryTableExists(t.Context(), tx, db.dialect, table)
	require.NoError(t, err)
	return present
}

func TestUpgradeSourceHistoriesArePrefixesOfEveryDialect(t *testing.T) {
	require.Len(t, UpgradeV12Migrations(), 7)
	require.Len(t, UpgradeRolledBackMigrations(), 15)
	require.Equal(t, UpgradeV12Migrations(), UpgradeRolledBackMigrations()[:7])
	for _, dialect := range []string{TypeSQLite, TypePostgres, TypeMySQL} {
		embedded, err := migrationNames(migrations, dialect)
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(embedded), 15, dialect)
		require.Equal(t, UpgradeRolledBackMigrations(), embedded[:15], dialect)
	}
	// The exported lists are copies, so a caller cannot change a source.
	changed := UpgradeV12Migrations()
	changed[0] = "changed"
	require.Equal(t, "0001_baseline.sql", UpgradeV12Migrations()[0])
}

func TestReadUpgradeSourceOnV12Schema(t *testing.T) {
	for name, config := range contractConfigs(t) {
		t.Run(name, func(t *testing.T) {
			db := openUpgradeTestDB(t, config)
			MigrateUpgradeTestHistory(t, db, UpgradeV12Migrations())
			InsertUpgradeTestAuditRecords(t, db, "first", "second")
			before := upgradeMigrationRows(t, db)

			source, err := db.ReadUpgradeSource(t.Context())
			require.NoError(t, err)
			require.Equal(t, UpgradeSource{SchemaHistory: true, Migrations: UpgradeV12Migrations()}, source)
			require.Equal(t, before, upgradeMigrationRows(t, db))
		})
	}
}

func TestReadUpgradeSourceOnEmptySchemaCreatesNothing(t *testing.T) {
	for name, config := range contractConfigs(t) {
		t.Run(name, func(t *testing.T) {
			db := openUpgradeTestDB(t, config)
			source, err := db.ReadUpgradeSource(t.Context())
			require.NoError(t, err)
			require.Equal(t, UpgradeSource{}, source)
			require.False(t, upgradeTableExists(t, db, "schema_migrations"))
			require.False(t, upgradeTableExists(t, db, "catalog_recovery"))
		})
	}
}

func TestReadUpgradeSourceReadsRecoveryBoundary(t *testing.T) {
	for name, config := range contractConfigs(t) {
		t.Run(name, func(t *testing.T) {
			db := openUpgradeTestDB(t, config)
			MigrateUpgradeTestHistory(t, db, UpgradeRolledBackMigrations())

			source, err := db.ReadUpgradeSource(t.Context())
			require.NoError(t, err)
			require.Equal(t, UpgradeSource{SchemaHistory: true, Migrations: UpgradeRolledBackMigrations(), RecoveryTable: true}, source)

			// The closed epoch-1 record that Witness.Initialize writes.
			_, err = db.ExecContext(t.Context(), "INSERT INTO catalog_recovery (deployment_id, epoch, gate_open, backend_id, evidence) VALUES ('deployment', 1, 0, '', '')")
			require.NoError(t, err)
			source, err = db.ReadUpgradeSource(t.Context())
			require.NoError(t, err)
			require.EqualValues(t, 1, source.RecoveryRows)
			require.Equal(t, &UpgradeRecoveryRecord{DeploymentID: "deployment", Epoch: 1}, source.Recovery)

			_, err = db.ExecContext(t.Context(), "UPDATE catalog_recovery SET epoch = 2, gate_open = 1, backend_id = 'backend', evidence = 'approved'")
			require.NoError(t, err)
			source, err = db.ReadUpgradeSource(t.Context())
			require.NoError(t, err)
			require.Equal(t, &UpgradeRecoveryRecord{DeploymentID: "deployment", Epoch: 2, Open: true}, source.Recovery)

			// A row of another deployment is still a row of the table.
			_, err = db.ExecContext(t.Context(), "INSERT INTO catalog_recovery (deployment_id, epoch, gate_open, backend_id, evidence) VALUES ('other', 1, 0, '', '')")
			require.NoError(t, err)
			source, err = db.ReadUpgradeSource(t.Context())
			require.NoError(t, err)
			require.EqualValues(t, 2, source.RecoveryRows)
			require.Nil(t, source.Recovery)
		})
	}
}

func TestReadUpgradeSourceReadsInterruptedRecoverySchema(t *testing.T) {
	for name, config := range contractConfigs(t) {
		t.Run(name, func(t *testing.T) {
			db := openUpgradeTestDB(t, config)
			// 0009 creates catalog_recovery and 0010 adds bootstrap_allowed.
			MigrateUpgradeTestHistory(t, db, UpgradeRolledBackMigrations()[:9])
			_, err := db.ExecContext(t.Context(), "INSERT INTO catalog_recovery (deployment_id, epoch, gate_open, backend_id, evidence) VALUES ('deployment', 1, 0, '', '')")
			require.NoError(t, err)
			source, err := db.ReadUpgradeSource(t.Context())
			require.NoError(t, err)
			require.Equal(t, UpgradeRolledBackMigrations()[:9], source.Migrations)
			require.Equal(t, &UpgradeRecoveryRecord{DeploymentID: "deployment", Epoch: 1}, source.Recovery)
		})
	}
}

func TestUpgradeSchemaFromV12KeepsAuditRecordsUnchained(t *testing.T) {
	for name, config := range contractConfigs(t) {
		t.Run(name, func(t *testing.T) {
			db := openUpgradeTestDB(t, config)
			MigrateUpgradeTestHistory(t, db, UpgradeV12Migrations())
			InsertUpgradeTestAuditRecords(t, db, "first", "second")

			require.NoError(t, db.UpgradeSchema(t.Context()))
			source, err := db.ReadUpgradeSource(t.Context())
			require.NoError(t, err)
			embedded, err := migrationNames(migrations, db.dialect)
			require.NoError(t, err)
			require.Equal(t, embedded, source.Migrations)
			require.Equal(t, UpgradeRolledBackMigrations(), source.Migrations[:15])
			require.True(t, source.RecoveryTable)
			require.Zero(t, source.RecoveryRows)
			require.NoError(t, db.CheckSchemaCurrent(t.Context()))
			requireUpgradeAuditUnchained(t, db, 2)

			// A second call changes nothing, including applied_at.
			history := upgradeMigrationRows(t, db)
			require.NoError(t, db.UpgradeSchema(t.Context()))
			require.Equal(t, history, upgradeMigrationRows(t, db))
			requireUpgradeAuditUnchained(t, db, 2)
		})
	}
}

func requireUpgradeAuditUnchained(t *testing.T, db *DB, records int) {
	t.Helper()
	var count, unchained int
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_log").Scan(&count))
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_log WHERE seq = 0 AND prev_hash = '' AND hash = ''").Scan(&unchained))
	require.Equal(t, records, count)
	require.Equal(t, records, unchained)
	for _, table := range []string{"audit_chain_head", "audit_chain_anchors"} {
		var rows int
		require.NoError(t, db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&rows))
		require.Zero(t, rows, table)
	}
}

func TestUpgradeSchemaResumesInterruptedHistory(t *testing.T) {
	for name, config := range contractConfigs(t) {
		t.Run(name, func(t *testing.T) {
			for _, applied := range []int{8, 10, 14, 15} {
				db := openUpgradeTestDB(t, isolatedUpgradeConfig(t, config))
				MigrateUpgradeTestHistory(t, db, UpgradeRolledBackMigrations()[:applied])
				require.NoError(t, db.UpgradeSchema(t.Context()), "applied %d", applied)
				require.NoError(t, db.CheckSchemaCurrent(t.Context()), "applied %d", applied)
			}
		})
	}
}

// isolatedUpgradeConfig gives each SQLite case its own file. A network case
// already has its own schema per test, and a new one per case.
func isolatedUpgradeConfig(t *testing.T, config Config) Config {
	t.Helper()
	if config.Type == TypeSQLite {
		config.SQLite.Path = t.TempDir() + "/starport.db"
		return config
	}
	return isolatedContractConfig(t, config)
}

func TestUpgradeSchemaRefusesUnknownHistoryWithoutChange(t *testing.T) {
	v12 := UpgradeV12Migrations()
	rolledBack := UpgradeRolledBackMigrations()
	cases := map[string]struct {
		history []string
		extra   string
		remove  string
	}{
		"empty schema":  {},
		"v1.1 history":  {history: v12[:5]},
		"gap":           {history: append(slices.Clone(v12), rolledBack[8])},
		"unknown name":  {history: v12, extra: "0008_unknown.sql"},
		"missing first": {history: rolledBack, remove: rolledBack[0]},
	}
	for name, config := range contractConfigs(t) {
		t.Run(name, func(t *testing.T) {
			for label, test := range cases {
				db := openUpgradeTestDB(t, isolatedUpgradeConfig(t, config))
				if len(test.history) > 0 {
					MigrateUpgradeTestHistory(t, db, test.history)
				}
				if test.extra != "" {
					_, err := db.ExecContext(t.Context(), db.Bind("INSERT INTO schema_migrations (name) VALUES (?)"), test.extra)
					require.NoError(t, err)
				}
				if test.remove != "" {
					_, err := db.ExecContext(t.Context(), db.Bind("DELETE FROM schema_migrations WHERE name = ?"), test.remove)
					require.NoError(t, err)
				}
				before, err := db.ReadUpgradeSource(t.Context())
				require.NoError(t, err)
				var history []upgradeMigrationRow
				if before.SchemaHistory {
					history = upgradeMigrationRows(t, db)
				}

				require.ErrorIs(t, db.UpgradeSchema(t.Context()), ErrUpgradeSourceUnknown, label)
				after, err := db.ReadUpgradeSource(t.Context())
				require.NoError(t, err)
				require.Equal(t, before, after, label)
				if before.SchemaHistory {
					require.Equal(t, history, upgradeMigrationRows(t, db), label)
				}
			}
		})
	}
}
