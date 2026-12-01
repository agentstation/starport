package sqlstore

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

// TestAuditChainMigrationLeavesExistingRecordsUnchained pins the 0014 upgrade.
// Existing records keep their fields, take seq 0, and wait for the gateway to
// chain them. The chain tables stay empty, so a transfer target stays fresh.
func TestAuditChainMigrationLeavesExistingRecordsUnchained(t *testing.T) {
	for name, config := range contractConfigs(t) {
		t.Run(name, func(t *testing.T) {
			db, err := Open(config)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			previous := fstest.MapFS{}
			err = fs.WalkDir(migrations, "migrations", func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() || strings.HasSuffix(path, "0014_audit_chain.sql") {
					return err
				}
				data, err := fs.ReadFile(migrations, path)
				previous[path] = &fstest.MapFile{Data: data}
				return err
			})
			require.NoError(t, err)
			require.NoError(t, db.migrate(t.Context(), previous))
			for _, subject := range []string{"first", "second"} {
				_, err = db.ExecContext(t.Context(), db.Bind(`INSERT INTO audit_log (occurred_at, actor, action, subject, outcome, request_id) VALUES ('2026-01-01T00:00:00Z', 'key:ci', 'key.create', ?, 'ok', 'req')`), subject)
				require.NoError(t, err)
			}
			require.NoError(t, db.Migrate(t.Context()))
			require.NoError(t, db.Migrate(t.Context()))

			var records, unchained int
			require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM audit_log`).Scan(&records))
			require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM audit_log WHERE seq = 0 AND prev_hash = '' AND hash = '' AND chain_version = 0 AND source_ip = '' AND user_agent = '' AND request_id = 'req'`).Scan(&unchained))
			require.Equal(t, 2, records)
			require.Equal(t, 2, unchained)
			for _, table := range []string{"audit_chain_head", "audit_chain_anchors"} {
				var rows int
				require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&rows))
				require.Zero(t, rows, table)
			}
		})
	}
}
