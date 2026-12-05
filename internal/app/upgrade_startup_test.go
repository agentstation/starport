package app

import (
	"context"
	"crypto/rand"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// upgradeStartupSharedStore has the type of a shared key-value store. A
// shared gateway reads the recovery approval, so only it refuses an upgrade
// source. openSQLStore uses no method of the store.
type upgradeStartupSharedStore struct {
	storage.KVStore
	storage.IncarnationProvider
}

// upgradeStartupPostgres returns a PostgreSQL configuration on a new, empty
// schema that the test removes at cleanup.
func upgradeStartupPostgres(t *testing.T) sqlstore.Config {
	t.Helper()
	address := os.Getenv("TEST_POSTGRES_URL")
	if address == "" {
		t.Skip("UNVERIFIED: TEST_POSTGRES_URL is required")
	}
	admin, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypePostgres, Postgres: sqlstore.PostgresConfig{URL: address}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, admin.Close()) })
	name := "upgrade_startup_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{name}.Sanitize()
	_, err = admin.ExecContext(t.Context(), "CREATE SCHEMA "+quoted)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+quoted+" CASCADE")
		require.NoError(t, err)
	})
	parsed, err := url.Parse(address)
	require.NoError(t, err)
	query := parsed.Query()
	query.Set("search_path", name)
	parsed.RawQuery = query.Encode()
	return sqlstore.Config{Type: sqlstore.TypePostgres, Postgres: sqlstore.PostgresConfig{URL: parsed.String()}}
}

func upgradeStartupSQLite(t *testing.T) sqlstore.Config {
	t.Helper()
	return sqlstore.Config{Type: sqlstore.TypeSQLite, SQLite: sqlstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "starport.db")}}
}

// replayReleasedSchema applies the named migration files of the source tree
// as the migrator does: each file and its schema_migrations row in one
// transaction. Files 0001-0007 are byte-identical to the v1.2.1 files.
func replayReleasedSchema(t *testing.T, db *sqlstore.DB, names []string) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `CREATE TABLE IF NOT EXISTS schema_migrations (
		name TEXT PRIMARY KEY,
		applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	for _, name := range names {
		body, err := os.ReadFile(filepath.Join("..", "sqlstore", "migrations", db.Dialect(), name))
		require.NoError(t, err)
		tx, err := db.BeginTx(t.Context(), nil)
		require.NoError(t, err)
		_, err = tx.ExecContext(t.Context(), string(body))
		require.NoError(t, err)
		_, err = tx.ExecContext(t.Context(), db.Bind("INSERT INTO schema_migrations (name) VALUES (?)"), name)
		require.NoError(t, err)
		require.NoError(t, tx.Commit())
	}
	source, err := db.ReadUpgradeSource(t.Context())
	require.NoError(t, err)
	require.Equal(t, names, source.Migrations)
}

// insertV12AuditRecords writes audit rows with the v1.2 columns only.
func insertV12AuditRecords(t *testing.T, db *sqlstore.DB, subjects ...string) {
	t.Helper()
	for _, subject := range subjects {
		_, err := db.ExecContext(t.Context(), db.Bind(`INSERT INTO audit_log (occurred_at, actor, action, subject, outcome, request_id) VALUES ('2026-01-01T00:00:00Z', 'key:ci', 'key.create', ?, 'ok', 'req')`), subject)
		require.NoError(t, err)
	}
}

func upgradeStartupMigrations(t *testing.T, db *sqlstore.DB) []string {
	t.Helper()
	source, err := db.ReadUpgradeSource(t.Context())
	require.NoError(t, err)
	return source.Migrations
}

// upgradeStartupAuditSeqs maps each audit_log id to its seq. It needs
// migration 0014, which adds seq.
func upgradeStartupAuditSeqs(t *testing.T, db *sqlstore.DB) map[int64]int64 {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT id, seq FROM audit_log")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	seqs := map[int64]int64{}
	for rows.Next() {
		var id, seq int64
		require.NoError(t, rows.Scan(&id, &seq))
		seqs[id] = seq
	}
	require.NoError(t, rows.Err())
	return seqs
}

// openUpgradeStartupSQL runs openSQLStore on db. The application owns db
// after the call and closes it at cleanup.
func openUpgradeStartupSQL(t *testing.T, db *sqlstore.DB, shared bool) error {
	t.Helper()
	application := &App{}
	if shared {
		application.store = upgradeStartupSharedStore{}
	}
	builder := &runtimeBuilder{application: application, config: validProductionConfig(t), factories: defaultRuntimeFactories()}
	builder.factories.openSQL = func(config.StorageConfig) (*sqlstore.DB, error) { return db, nil }
	t.Cleanup(func() { require.NoError(t, application.closeLifecycle(context.Background())) })
	return builder.openSQLStore()
}

// upgradeStartupDeployment names the deployment of the recovery record. The
// startup check reads the only record of the schema, whatever its deployment.
const upgradeStartupDeployment = "upgrade-startup"

func requireUpgradeStartupRefusal(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, errUpgradeRequired)
	require.ErrorIs(t, err, recovery.ErrClosed, "the refusal keeps the recovery-authority class of the later approval check")
	require.Contains(t, err.Error(), "starport upgrade")
}

// TestUpgradeStartupRefusesV12Schema proves that a shared gateway refuses a
// v1.2 schema before Migrate, so schema_migrations keeps its 7 rows.
func TestUpgradeStartupRefusesV12Schema(t *testing.T) {
	db, err := sqlstore.Open(upgradeStartupPostgres(t))
	require.NoError(t, err)
	replayReleasedSchema(t, db, sqlstore.UpgradeV12Migrations())
	insertV12AuditRecords(t, db, "first", "second")

	requireUpgradeStartupRefusal(t, openUpgradeStartupSQL(t, db, true))

	require.Equal(t, sqlstore.UpgradeV12Migrations(), upgradeStartupMigrations(t, db))
	var count int
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM schema_migrations").Scan(&count))
	require.Equal(t, 7, count)
	source, err := db.ReadUpgradeSource(t.Context())
	require.NoError(t, err)
	require.False(t, source.RecoveryTable)
}

// TestUpgradeStartupRefusesPartlyUpgradedSchema proves the refusal for each
// schema that the sql-schema step leaves before the closed record exists:
// an interrupted step (0001-0008) and a complete step (0001-0015).
func TestUpgradeStartupRefusesPartlyUpgradedSchema(t *testing.T) {
	t.Run("interrupted-schema-step", func(t *testing.T) {
		db, err := sqlstore.Open(upgradeStartupPostgres(t))
		require.NoError(t, err)
		history := append(sqlstore.UpgradeV12Migrations(), "0008_authorization_revision.sql")
		replayReleasedSchema(t, db, history)
		insertV12AuditRecords(t, db, "first")

		requireUpgradeStartupRefusal(t, openUpgradeStartupSQL(t, db, true))

		require.Equal(t, history, upgradeStartupMigrations(t, db))
	})
	t.Run("schema-step-complete", func(t *testing.T) {
		db, err := sqlstore.Open(upgradeStartupPostgres(t))
		require.NoError(t, err)
		replayReleasedSchema(t, db, sqlstore.UpgradeV12Migrations())
		insertV12AuditRecords(t, db, "first", "second")
		require.NoError(t, db.UpgradeSchema(t.Context()))
		before := upgradeStartupMigrations(t, db)
		require.Contains(t, before, "0009_catalog_recovery.sql")
		seqs := upgradeStartupAuditSeqs(t, db)
		require.Equal(t, map[int64]int64{1: 0, 2: 0}, seqs)

		requireUpgradeStartupRefusal(t, openUpgradeStartupSQL(t, db, true))

		require.Equal(t, before, upgradeStartupMigrations(t, db))
		require.Equal(t, seqs, upgradeStartupAuditSeqs(t, db), "a refused start chains no audit record")
		source, err := db.ReadUpgradeSource(t.Context())
		require.NoError(t, err)
		require.Zero(t, source.RecoveryRows)
	})
}

// TestUpgradeStartupRefusesClosedEpochOneRecord proves the refusal of the
// closed epoch-1 record that the closed-boundary step writes. The same state
// is the rolled-back fingerprint.
func TestUpgradeStartupRefusesClosedEpochOneRecord(t *testing.T) {
	db, err := sqlstore.Open(upgradeStartupPostgres(t))
	require.NoError(t, err)
	replayReleasedSchema(t, db, sqlstore.UpgradeV12Migrations())
	insertV12AuditRecords(t, db, "first", "second")
	require.NoError(t, db.UpgradeSchema(t.Context()))
	witness, err := recovery.New(db)
	require.NoError(t, err)
	closed, err := witness.Initialize(t.Context(), upgradeStartupDeployment)
	require.NoError(t, err)
	before := upgradeStartupMigrations(t, db)
	seqs := upgradeStartupAuditSeqs(t, db)

	requireUpgradeStartupRefusal(t, openUpgradeStartupSQL(t, db, true))

	require.Equal(t, before, upgradeStartupMigrations(t, db))
	require.Equal(t, seqs, upgradeStartupAuditSeqs(t, db), "a refused start chains no audit record")
	current, err := witness.Current(t.Context(), closed.DeploymentID)
	require.NoError(t, err)
	require.Equal(t, closed, current)
}

// TestUpgradeStartupStartsCurrentDatabases proves that the check refuses no
// current database: a fresh schema, an open record, a record that backup
// close closed (the later approval check refuses it as before), and a record
// that an approval opened again after backup close.
func TestUpgradeStartupStartsCurrentDatabases(t *testing.T) {
	cases := map[string]func(*testing.T, *sqlstore.DB){
		"fresh": func(*testing.T, *sqlstore.DB) {},
		"open": func(t *testing.T, db *sqlstore.DB) {
			witness := upgradeStartupWitness(t, db)
			closed, err := witness.Initialize(t.Context(), upgradeStartupDeployment)
			require.NoError(t, err)
			_, err = witness.Approve(t.Context(), closed, "backend", "fleet-init")
			require.NoError(t, err)
		},
		"backup-closed": func(t *testing.T, db *sqlstore.DB) {
			witness := upgradeStartupWitness(t, db)
			closed, err := witness.Initialize(t.Context(), upgradeStartupDeployment)
			require.NoError(t, err)
			open, err := witness.Approve(t.Context(), closed, "backend", "fleet-init")
			require.NoError(t, err)
			_, err = witness.Close(t.Context(), open)
			require.NoError(t, err)
		},
		"backup-closed-then-approved": func(t *testing.T, db *sqlstore.DB) {
			witness := upgradeStartupWitness(t, db)
			closed, err := witness.Initialize(t.Context(), upgradeStartupDeployment)
			require.NoError(t, err)
			open, err := witness.Approve(t.Context(), closed, "backend", "fleet-init")
			require.NoError(t, err)
			closed, err = witness.Close(t.Context(), open)
			require.NoError(t, err)
			require.EqualValues(t, 2, closed.Epoch)
			_, err = witness.Approve(t.Context(), closed, "backend", "backup-restored")
			require.NoError(t, err)
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			db, err := sqlstore.Open(upgradeStartupPostgres(t))
			require.NoError(t, err)
			if name != "fresh" {
				require.NoError(t, db.Migrate(t.Context()))
			}
			prepare(t, db)

			require.NoError(t, openUpgradeStartupSQL(t, db, true))

			require.NoError(t, db.CheckSchemaCurrent(t.Context()))
		})
	}
}

// TestUpgradeStartupLeavesLocalDeploymentsUnchanged proves that a local
// gateway, which reads no recovery approval, starts on a fresh database and
// migrates a v1.2 schema as before.
func TestUpgradeStartupLeavesLocalDeploymentsUnchanged(t *testing.T) {
	configs := map[string]func(*testing.T) sqlstore.Config{"sqlite": upgradeStartupSQLite}
	if os.Getenv("TEST_POSTGRES_URL") != "" {
		configs["postgres"] = upgradeStartupPostgres
	}
	for name, settings := range configs {
		t.Run(name+"/fresh", func(t *testing.T) {
			db, err := sqlstore.Open(settings(t))
			require.NoError(t, err)
			require.NoError(t, openUpgradeStartupSQL(t, db, false))
			require.NoError(t, db.CheckSchemaCurrent(t.Context()))
		})
		t.Run(name+"/v1.2-schema", func(t *testing.T) {
			db, err := sqlstore.Open(settings(t))
			require.NoError(t, err)
			replayReleasedSchema(t, db, sqlstore.UpgradeV12Migrations())
			insertV12AuditRecords(t, db, "first")
			require.NoError(t, openUpgradeStartupSQL(t, db, false))
			require.NoError(t, db.CheckSchemaCurrent(t.Context()))
			seqs := slices.Collect(maps.Values(upgradeStartupAuditSeqs(t, db)))
			require.Len(t, seqs, 1)
			require.NotContains(t, seqs, int64(0), "a local start chains the audit records as before")
		})
	}
}

func upgradeStartupWitness(t *testing.T, db *sqlstore.DB) *recovery.Witness {
	t.Helper()
	witness, err := recovery.New(db)
	require.NoError(t, err)
	return witness
}
