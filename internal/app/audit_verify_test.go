package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/sqlstore"
)

func auditVerifyConfig(path string) *config.Config {
	cfg := &config.Config{}
	cfg.Storage.SQL.Mode = sqlstore.TypeSQLite
	cfg.Storage.SQL.SQLite.Path = path
	return cfg
}

// TestVerifyAuditReadsTheStoreOffline walks a gateway-written trail from the
// command path, then finds an edit to one record by its seq.
func TestVerifyAuditReadsTheStoreOffline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "starport.db")
	db, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypeSQLite, SQLite: sqlstore.SQLiteConfig{Path: path}})
	require.NoError(t, err)
	require.NoError(t, db.Migrate(t.Context()))
	trail, err := audit.Open(db, 0)
	require.NoError(t, err)
	for _, subject := range []string{"key_1", "key_2", "key_3"} {
		require.NoError(t, trail.Record(t.Context(), audit.Record{Actor: "key:ci", Action: "key.create", Subject: subject, Outcome: audit.OutcomeOK}))
	}
	require.NoError(t, db.Close())

	result, err := VerifyAudit(t.Context(), auditVerifyConfig(path))
	require.NoError(t, err)
	require.True(t, result.OK, result.Reason)
	require.Equal(t, int64(3), result.Checked)

	db, err = sqlstore.Open(sqlstore.Config{Type: sqlstore.TypeSQLite, SQLite: sqlstore.SQLiteConfig{Path: path}})
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), `UPDATE audit_log SET actor = 'key:other' WHERE seq = 2`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	result, err = VerifyAudit(t.Context(), auditVerifyConfig(path))
	require.NoError(t, err)
	require.False(t, result.OK)
	require.Equal(t, int64(2), result.BrokenSeq)
}

// TestVerifyAuditRefusesAnAbsentOrUnmigratedStore keeps the command from
// creating a database or reading one this binary did not migrate.
func TestVerifyAuditRefusesAnAbsentOrUnmigratedStore(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent.db")
	_, err := VerifyAudit(t.Context(), auditVerifyConfig(absent))
	require.ErrorIs(t, err, os.ErrNotExist)
	_, statErr := os.Stat(absent)
	require.ErrorIs(t, statErr, os.ErrNotExist)

	empty := filepath.Join(t.TempDir(), "empty.db")
	db, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypeSQLite, SQLite: sqlstore.SQLiteConfig{Path: empty}})
	require.NoError(t, err)
	require.NoError(t, db.Ping(t.Context()))
	require.NoError(t, db.Close())
	_, err = VerifyAudit(t.Context(), auditVerifyConfig(empty))
	require.ErrorIs(t, err, sqlstore.ErrSchemaBehind)
}
