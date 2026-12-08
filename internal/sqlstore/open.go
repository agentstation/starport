package sqlstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	// The embedded backend. Pure Go: no cgo, no system SQLite, so the
	// single static binary the release ships stays single and static.
	"modernc.org/sqlite"
)

// Open creates a relational store from the configuration. It follows the Go
// convention internal/storage.Open set: validate, then dispatch on the type.
func Open(config Config) (*DB, error) {
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("invalid sqlstore config: %w", err)
	}

	switch config.Type {
	case TypeSQLite:
		return openSQLite(config.SQLite)
	case TypePostgres:
		return openPostgres(config.Postgres)
	case TypeMySQL:
		return openMySQL(config.MySQL)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnknownType, config.Type)
	}
}

// openSQLite opens the embedded database. A path opens (and on first use
// creates) a file; an empty path keeps the database in memory for the
// process's lifetime, which is what the development runtime wants.
func openSQLite(config SQLiteConfig) (*DB, error) {
	dsn := "file::memory:?" + sqliteOptions
	if config.Path != "" {
		if err := os.MkdirAll(filepath.Dir(config.Path), 0o750); err != nil {
			return nil, fmt.Errorf("create sqlite directory: %w", err)
		}
		dsn = "file:" + url.PathEscape(config.Path) + "?" + sqliteOptions
	}

	connector, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db := sql.OpenDB(sqliteConnector{Connector: connector})
	// SQLite serves one writer at a time. One connection makes the pool
	// agree with the engine instead of discovering it as SQLITE_BUSY, and
	// it is also what keeps an in-memory database from vanishing between
	// pooled connections.
	db.SetMaxOpenConns(1)
	return &DB{DB: db, dialect: TypeSQLite}, nil
}

// sqliteOptions are the pragmas that the driver runs when it opens a
// connection. Write-ahead logging keeps a reader from blocking the writer, and
// foreign keys make the schema's stated relations real. The driver runs every
// busy_timeout pragma before the other pragmas, so the DSN can set only the
// short wait for the WAL switch. When another process holds the lock during
// the switch, the open fails fast, and migration ownership retries it under
// the caller's context.
const sqliteOptions = "_pragma=busy_timeout(50)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"

// sqliteBusyTimeout is the wait in milliseconds of each opened connection.
// It turns a locked database into a bounded wait instead of an immediate
// SQLITE_BUSY error.
const sqliteBusyTimeout = "PRAGMA busy_timeout = 5000"

// sqliteConnector sets the busy timeout on each connection after the driver
// opens it and switches it to WAL. It returns the driver's connection
// unchanged, so database/sql keeps every optional driver interface.
type sqliteConnector struct{ driver.Connector }

func (c sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("sqlite connection cannot run statements")
	}
	if _, err := execer.ExecContext(ctx, sqliteBusyTimeout, nil); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("set sqlite busy timeout: %w", err)
	}
	return conn, nil
}
