package upgrade

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/blob"
	"github.com/agentstation/starport/internal/credentials"
	"github.com/agentstation/starport/internal/deployment"
	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
)

// FlagFenceEvidence is the bound flag that holds the operator's statement of
// how every writer of the stores is stopped. The fence step records it.
const FlagFenceEvidence = "fence-evidence"

// Stores holds the open store handles of one upgrade. The command opens them
// from configuration. This package opens no store from configuration: a step
// opens a short-lived connection only from KV, and closes it before it
// returns.
type Stores struct {
	// SQL is the source database. Its pool must hold at most one connection,
	// with the application name ClientName, because the fence counts every
	// other session on the database.
	SQL *sqlstore.DB
	// Valkey is the one Valkey connection of the tool to the source database.
	Valkey *storage.UpgradeValkey
	// KV selects the same Valkey database. The install, rollback, finish, and
	// approve steps open their namespaced connections from it.
	KV storage.ValkeyConfig
	// Objects is the source object store prefix.
	Objects *blob.ObjectStore
	// Witness is the recovery witness over SQL.
	Witness *recovery.Witness
	// DeploymentID is the namespace of the upgraded deployment.
	DeploymentID string
	// Encryption reads the credential records. Each bundle binds its key.
	Encryption *credentials.EncryptionService
	// KeyReference names the encryption key in each bundle manifest.
	KeyReference string
	// Build names the upgrade build in each bundle manifest.
	Build string
	// Inspectors are the captured KV inspectors that the reference check runs
	// in addition to the domain owners, such as the catalog generation check.
	Inspectors []recovery.CapturedKVInspector
	// Now gives the clock. Nil means time.Now. The conversion binds its time
	// once, so a resume uses the first value.
	Now func() time.Time
}

// validate checks that each handle is present before a path step runs.
func (s Stores) validate() error {
	if s.SQL == nil || s.SQL.DB == nil || s.Valkey == nil || s.Objects == nil || s.Witness == nil || s.Encryption == nil {
		return errors.New("upgrade stores require SQL, Valkey, object storage, the recovery witness, and encryption-key access")
	}
	if err := deployment.ValidateID(s.DeploymentID); err != nil {
		return err
	}
	if s.KV.DeploymentID != s.DeploymentID {
		return errors.New("upgrade stores require the Valkey configuration of the upgraded deployment")
	}
	if open := s.SQL.Stats().MaxOpenConnections; open != 1 {
		return fmt.Errorf("upgrade stores require a SQL pool of one connection, got %d", open)
	}
	if strings.TrimSpace(s.KeyReference) == "" || strings.TrimSpace(s.Build) == "" {
		return errors.New("upgrade stores require a key reference and a build name")
	}
	return nil
}

func (s Stores) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Observe reads the source fingerprint. It changes no store: it reads the
// schema history and the witness in one read-only transaction, enumerates the
// Valkey keyspace, and plans the object layout without a write.
func (s Stores) Observe(ctx context.Context) (Fingerprint, error) {
	if err := s.validate(); err != nil {
		return Fingerprint{}, err
	}
	source, err := s.SQL.ReadUpgradeSource(ctx)
	if err != nil {
		return Fingerprint{}, err
	}
	fingerprint := Fingerprint{Migrations: source.Migrations, Recovery: s.recoveryState(source)}
	if fingerprint.Migrations == nil {
		fingerprint.Migrations = []string{}
	}
	if fingerprint.Namespaced, err = s.namespaced(ctx); err != nil {
		return Fingerprint{}, err
	}
	if fingerprint.LayoutReceipt, err = s.layoutReceipt(ctx); err != nil {
		return Fingerprint{}, err
	}
	return fingerprint, nil
}

// recoveryState maps the witness rows to the fingerprint state. Only one
// closed epoch-1 row of this deployment is the closed initial state.
func (s Stores) recoveryState(source sqlstore.UpgradeSource) RecoveryState {
	switch {
	case !source.RecoveryTable || source.RecoveryRows == 0:
		return RecoveryAbsent
	case source.Recovery != nil && source.Recovery.DeploymentID == s.DeploymentID && source.Recovery.Epoch == 1 && !source.Recovery.Open:
		return RecoveryClosedInitial
	default:
		return RecoveryOther
	}
}

// namespaceRefusal is the text of the storage refusals of a namespaced key.
// The storage package exports no sentinel for it.
const namespaceRefusal = "deployment namespace"

// namespaced reports a key in a deployment namespace. The unprefixed
// enumeration refuses such a key with a plain error, so the text decides.
func (s Stores) namespaced(ctx context.Context) (bool, error) {
	err := s.Valkey.Enumerate(ctx, func(storage.TransferRecord) error { return nil })
	switch {
	case err == nil:
		return false, nil
	case strings.Contains(err.Error(), namespaceRefusal):
		return true, nil
	default:
		return false, fmt.Errorf("read Valkey keyspace: %w", err)
	}
}

// layoutRefusal is the text of the blob refusal of a prefix that holds the
// layout receipt. The blob package exports no sentinel for it.
const layoutRefusal = "already uses the portable layout"

// layoutReceipt reports the layout receipt. A blob read or write on an empty
// prefix writes the receipt, so only the layout plan, which writes nothing,
// can observe it.
func (s Stores) layoutReceipt(ctx context.Context) (bool, error) {
	_, err := blob.PlanUpgradeLayout(ctx, s.Objects)
	switch {
	case err == nil:
		return false, nil
	case strings.Contains(err.Error(), layoutRefusal):
		return true, nil
	default:
		return false, fmt.Errorf("read object store layout: %w", err)
	}
}

// enumerateFunc adapts one enumeration method to storage.RecordSource.
type enumerateFunc func(context.Context, func(storage.TransferRecord) error) error

// Enumerate calls the method.
func (f enumerateFunc) Enumerate(ctx context.Context, yield func(storage.TransferRecord) error) error {
	return f(ctx, yield)
}
