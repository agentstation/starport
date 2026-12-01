package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/sqlstore"
)

// auditVerifyTimeout bounds one offline walk over the whole audit trail.
const auditVerifyTimeout = 10 * time.Minute

// VerifyAudit walks the audit hash chain in the configured relational store.
// It runs no migration and writes no record, so it is safe beside a running
// gateway. A missing SQLite file is an unavailable store, never an empty one.
func VerifyAudit(ctx context.Context, cfg *config.Config) (result audit.Verification, err error) {
	if cfg == nil {
		return result, errors.New("configuration is required")
	}
	selected := cfg.Storage.RuntimeSQL()
	if selected.Type == sqlstore.TypeSQLite {
		info, err := os.Lstat(selected.SQLite.Path)
		if err != nil {
			return result, fmt.Errorf("open relational storage: %w", err)
		}
		if !info.Mode().IsRegular() {
			return result, errors.New("open relational storage: the relational database is not a regular file")
		}
	}
	db, err := sqlstore.Open(selected)
	if err != nil {
		return result, fmt.Errorf("open relational storage: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	ctx, cancel := context.WithTimeout(ctx, auditVerifyTimeout)
	defer cancel()
	if err := db.CheckSchemaCurrent(ctx); err != nil {
		return result, fmt.Errorf("check relational schema: %w", err)
	}
	trail, err := audit.Open(db, cfg.Audit.RetentionWindow())
	if err != nil {
		return result, fmt.Errorf("open audit repository: %w", err)
	}
	return trail.Verify(ctx)
}
