package app

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/agentstation/starport/internal/upgrade"
)

// UpgradeRequest selects one upgrade call on the configured stores.
type UpgradeRequest struct {
	// Operation is the runner request: operation ID, journal root, and the
	// bound operator flags.
	Operation upgrade.Request
	// KeyReference names the configured master key in each bundle manifest.
	// It is a recovery reference, never the key value.
	KeyReference string
	// Build names the upgrade build in each bundle manifest.
	Build string
}

// InspectUpgrade returns the dry-run plan of the configured stores. It writes
// no store and no journal record.
func InspectUpgrade(ctx context.Context, cfg *config.Config, request UpgradeRequest) (plan upgrade.Plan, err error) {
	err = withUpgradeRunner(ctx, cfg, request, func(runner *upgrade.Runner) error {
		plan, err = runner.Inspect(ctx, request.Operation)
		return err
	})
	return plan, err
}

// RunUpgrade starts or resumes one upgrade operation. On a failure it also
// returns the partial result that the journal holds.
func RunUpgrade(ctx context.Context, cfg *config.Config, request UpgradeRequest) (result upgrade.Result, err error) {
	err = withUpgradeRunner(ctx, cfg, request, func(runner *upgrade.Runner) error {
		result, err = runner.Run(ctx, request.Operation)
		return err
	})
	return result, err
}

// RollbackUpgrade rolls back one upgrade operation before its commit step.
func RollbackUpgrade(ctx context.Context, cfg *config.Config, request UpgradeRequest) (result upgrade.Result, err error) {
	err = withUpgradeRunner(ctx, cfg, request, func(runner *upgrade.Runner) error {
		result, err = runner.Rollback(ctx, request.Operation)
		return err
	})
	return result, err
}

// FinishUpgrade removes the source records that a completed operation
// replaced.
func FinishUpgrade(ctx context.Context, cfg *config.Config, request UpgradeRequest) (result upgrade.FinishResult, err error) {
	err = withUpgradeRunner(ctx, cfg, request, func(runner *upgrade.Runner) error {
		result, err = runner.Finish(ctx, request.Operation)
		return err
	})
	return result, err
}

// withUpgradeRunner opens the upgrade stores, runs call, and closes every
// store handle before it returns. It returns the runner error unchanged.
func withUpgradeRunner(ctx context.Context, cfg *config.Config, request UpgradeRequest, call func(*upgrade.Runner) error) (err error) {
	stores, closeStores, err := openUpgradeStores(ctx, cfg, request)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeStores()) }()
	registry, err := upgrade.Registered(stores)
	if err != nil {
		return err
	}
	runner, err := upgrade.NewRunner(registry, stores.Observe)
	if err != nil {
		return err
	}
	return call(runner)
}

// openUpgradeStores opens the configured shared stores for the upgrade tool.
// The SQL pool holds one connection and each store connection carries the
// client name upgrade.ClientName, because the fence counts every other client.
// It does not migrate the SQL schema.
func openUpgradeStores(ctx context.Context, cfg *config.Config, request UpgradeRequest) (stores upgrade.Stores, closeStores func() error, err error) {
	if err := checkUpgradeConfiguration(cfg); err != nil {
		return stores, nil, err
	}
	encryption, err := backupEncryption(cfg)
	if err != nil {
		return stores, nil, err
	}
	selected := cfg.Storage.RuntimeSQL()
	selected.Postgres.URL, err = upgradePostgresURL(selected.Postgres.URL)
	if err != nil {
		return stores, nil, err
	}
	objects, err := openObjectBlob(ctx, cfg.Files)
	if err != nil {
		return stores, nil, err
	}
	db, err := sqlstore.Open(selected)
	if err != nil {
		return stores, nil, err
	}
	db.SetMaxOpenConns(1)
	kv := cfg.RuntimeStorage().Valkey
	valkey, err := storage.OpenUpgradeValkey(ctx, kv)
	if err != nil {
		return stores, nil, errors.Join(err, db.Close())
	}
	closeStores = func() error { return errors.Join(valkey.Close(), db.Close()) }
	witness, err := recovery.New(db)
	if err != nil {
		return stores, nil, errors.Join(err, closeStores())
	}
	return upgrade.Stores{
		SQL: db, Valkey: valkey, KV: kv, Objects: objects, Witness: witness,
		DeploymentID: cfg.EffectivePaths().DeploymentID, Encryption: encryption,
		KeyReference: request.KeyReference, Build: request.Build,
		Inspectors: []recovery.CapturedKVInspector{catalog.InspectCapturedCatalog},
	}, closeStores, nil
}

// checkUpgradeConfiguration refuses a configuration that is not a supported
// upgrade source before any store opens. The supported sources keep SQL in
// PostgreSQL, runtime state in Valkey, and files in an object store.
func checkUpgradeConfiguration(cfg *config.Config) error {
	switch {
	case cfg == nil:
		return errors.New("upgrade requires the deployment configuration")
	case cfg.Storage.RuntimeSQL().Type != sqlstore.TypePostgres:
		return errors.New("upgrade requires PostgreSQL relational storage")
	case cfg.RuntimeStorage().Type != storage.StorageTypeValkey:
		return errors.New("upgrade requires Valkey runtime storage")
	case cfg.Files.SelectedBackend() != config.BlobBackendObjectStore:
		return errors.New("upgrade requires the object store file backend")
	case strings.TrimSpace(cfg.Security.MasterKey) == "":
		return errors.New("upgrade requires the configured encryption key")
	}
	return nil
}

// upgradePostgresURL sets the application name of the connection to
// upgrade.ClientName. It accepts the URL form and the keyword form.
func upgradePostgresURL(address string) (string, error) {
	if strings.TrimSpace(address) == "" {
		return "", errors.New("upgrade requires a PostgreSQL connection URL")
	}
	if !strings.HasPrefix(address, "postgres://") && !strings.HasPrefix(address, "postgresql://") {
		// In the keyword form, the last value of a repeated keyword applies.
		return address + " application_name=" + upgrade.ClientName, nil
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return "", errors.New("upgrade requires a valid PostgreSQL connection URL")
	}
	query := parsed.Query()
	query.Set("application_name", upgrade.ClientName)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}
