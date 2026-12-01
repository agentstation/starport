package sqlstore

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

// TestDirectoryUserKeysMigrationKeepsExistingRows applies 0015 to a store
// that already holds users, two of them with one directory user name in
// their records. The migration writes no key, so the duplicate rows survive
// it, and the unique index then binds every key a later write stores.
func TestDirectoryUserKeysMigrationKeepsExistingRows(t *testing.T) {
	for name, config := range contractConfigs(t) {
		t.Run(name, func(t *testing.T) {
			db, err := Open(config)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			previous := fstest.MapFS{}
			err = fs.WalkDir(migrations, "migrations", func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() || strings.HasSuffix(path, "0015_directory_user_keys.sql") {
					return err
				}
				data, err := fs.ReadFile(migrations, path)
				previous[path] = &fstest.MapFile{Data: data}
				return err
			})
			require.NoError(t, err)
			require.NoError(t, db.migrate(t.Context(), previous))
			record := `{"user":{"directory":{"user_name":"ada@example.com"}}}`
			for _, id := range []string{"first", "second"} {
				_, err = db.ExecContext(t.Context(), db.Bind(`INSERT INTO users (id, subject, revision, record) VALUES (?, ?, 1, ?)`), id, "directory:"+id, record)
				require.NoError(t, err)
			}
			require.NoError(t, db.Migrate(t.Context()))
			require.NoError(t, db.Migrate(t.Context()))

			var rows, keyed int
			require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*), COUNT(directory_user_key) FROM users`).Scan(&rows, &keyed))
			require.Equal(t, 2, rows)
			require.Zero(t, keyed, "the migration stores no key")

			_, err = db.ExecContext(t.Context(), `UPDATE users SET directory_user_key = 'key' WHERE id = 'first'`)
			require.NoError(t, err)
			_, err = db.ExecContext(t.Context(), `UPDATE users SET directory_user_key = 'key' WHERE id = 'second'`)
			require.Error(t, err, "the unique index refuses a second holder of one key")
			_, err = db.ExecContext(t.Context(), `UPDATE users SET directory_external_key = 'shared' WHERE id IN ('first', 'second')`)
			require.NoError(t, err, "an external ID key is not unique")
		})
	}
}
