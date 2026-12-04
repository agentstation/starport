package sqlstore_test

import (
	"testing"

	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/stretchr/testify/require"
)

// TestUpgradeSourceStartupPathChangesV12Schema records why the upgrade needs
// its own schema step. The gateway startup sequence (Migrate, then the audit
// chain Prepare in internal/app openSQLStore) changes schema_migrations and
// chains every audit_log row of a v1.2 schema. UpgradeSchema applies the
// same migrations and leaves every row at seq 0.
func TestUpgradeSourceStartupPathChangesV12Schema(t *testing.T) {
	for name, config := range sqlstore.UpgradeTestConfigs(t) {
		t.Run(name, func(t *testing.T) {
			db, err := sqlstore.Open(config)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			sqlstore.MigrateUpgradeTestHistory(t, db, sqlstore.UpgradeV12Migrations())
			sqlstore.InsertUpgradeTestAuditRecords(t, db, "first", "second")

			require.NoError(t, db.Migrate(t.Context()))
			trail, err := audit.Open(db, 0)
			require.NoError(t, err)
			require.NoError(t, trail.Prepare(t.Context()))

			source, err := db.ReadUpgradeSource(t.Context())
			require.NoError(t, err)
			require.NotEqual(t, sqlstore.UpgradeV12Migrations(), source.Migrations)
			require.Equal(t, sqlstore.UpgradeRolledBackMigrations(), source.Migrations[:15])
			var records, unchained int
			require.NoError(t, db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_log").Scan(&records))
			require.NoError(t, db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_log WHERE seq = 0").Scan(&unchained))
			require.Equal(t, 2, records)
			require.Zero(t, unchained, "startup chains every pre-chain audit record")
		})
	}
}
