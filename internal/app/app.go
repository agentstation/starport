// Package app owns Starport production composition and lifecycle.
package app

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/rs/zerolog/log"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/authmode"
	"github.com/agentstation/starport/internal/availability"
	"github.com/agentstation/starport/internal/blob"
	"github.com/agentstation/starport/internal/cache"
	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/configops"
	"github.com/agentstation/starport/internal/configrevision"
	"github.com/agentstation/starport/internal/console"
	"github.com/agentstation/starport/internal/credentials"
	"github.com/agentstation/starport/internal/endpoint"
	"github.com/agentstation/starport/internal/events"
	"github.com/agentstation/starport/internal/files"
	"github.com/agentstation/starport/internal/guardrails"
	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/jobs"
	"github.com/agentstation/starport/internal/jobs/assetfetch"
	"github.com/agentstation/starport/internal/jobs/fileio"
	"github.com/agentstation/starport/internal/limits/jobslots"
	"github.com/agentstation/starport/internal/limits/storedbytes"
	"github.com/agentstation/starport/internal/localauth"
	"github.com/agentstation/starport/internal/presets"
	"github.com/agentstation/starport/internal/providers"
	providerauth "github.com/agentstation/starport/internal/providers/auth"
	"github.com/agentstation/starport/internal/providers/connectors"
	"github.com/agentstation/starport/internal/providers/keyring"
	providerstate "github.com/agentstation/starport/internal/providers/state"
	"github.com/agentstation/starport/internal/providers/statuspage"
	"github.com/agentstation/starport/internal/proxy"
	"github.com/agentstation/starport/internal/ratelimit"
	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/registry"
	"github.com/agentstation/starport/internal/router"
	"github.com/agentstation/starport/internal/server"
	"github.com/agentstation/starport/internal/server/controllers"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/agentstation/starport/internal/telemetry"
	"github.com/agentstation/starport/internal/tokenize"
	"github.com/agentstation/starport/internal/usage"
)

var (
	// ErrConfigRequired reports an absent application configuration.
	ErrConfigRequired = errors.New("application config is required")
	// ErrStorageRequired reports a storage factory that returned no adapter.
	ErrStorageRequired = errors.New("storage factory returned no storage")

	// ErrBlobStorageRequired reports a file storage factory that returned no
	// store.
	ErrBlobStorageRequired = errors.New("file storage factory returned no store")
	// ErrCatalogRequired reports a catalog factory that returned no control plane.
	ErrCatalogRequired = errors.New("catalog factory returned no catalog")
	// ErrCredentialsRequired reports an absent provider-credential master key.
	ErrCredentialsRequired = errors.New("provider credential master key is required")
	// ErrAPIKeyRequired reports empty gateway API key storage. A clean local
	// root never reaches it, because the first run of serve creates its key.
	ErrAPIKeyRequired = errors.New("a gateway API key is required; run \"starport auth bootstrap --name <name>\"")
	// ErrLocalTokenPathRequired reports a configuration with nowhere to keep this
	// machine's local admin token. The loader derives the path from the platform
	// paths, so an empty value means the configuration did not come from the
	// loader, and guessing a path here would put a credential somewhere the CLI
	// never looks.
	ErrLocalTokenPathRequired = errors.New("a local admin token path is required")
	// ErrLocalTokenExposed reports a gateway that would serve a never-rotated
	// local admin token on an address the network can reach.
	ErrLocalTokenExposed = errors.New("the local admin token has never been rotated")
	// ErrProviderCatalogChanged reports a credential result that was resolved
	// from a catalog generation that is no longer current.
	ErrProviderCatalogChanged = errors.New("provider catalog changed during reconciliation")
)

type lifecycleEntry struct {
	name  string
	close func(context.Context) error
}

// App owns all constructed runtime dependencies.
type App struct {
	config              *config.Config
	providerSettings    config.ProvidersConfig
	httpServer          httpRuntime
	registry            *registry.Registry
	catalogRuntime      catalogRuntime
	catalog             *runtimecatalog.ControlPlane
	catalogFreshness    *runtimecatalog.FreshnessService
	catalogOperations   *runtimecatalog.Operations
	store               storage.KVStore
	blobStore           blob.Store
	files               *files.Service
	jobs                *jobs.Service
	batches             *jobs.BatchService
	jobClaims           *jobslots.Store
	events              *events.Dispatcher
	cacheManager        *cache.Manager
	extractionCache     *cache.BufferedLocalCache
	transports          *connectors.TransportRegistry
	authentication      *providerauth.Registry
	providerReconciler  *providers.Reconciler
	providerStates      *providerstate.Store
	incidentHistory     *statuspage.HistoryReader
	incidentTransitions providerstate.TransitionRepository
	availability        *availability.Tracker
	advisory            *advisoryWorkers
	authorization       *authorizationOwner
	budget              *budgetOwner
	// configuration is the shared configuration store, or nil under local
	// or external management.
	configuration *configrevision.Store
	// configurationOps serves the configuration admin surface.
	configurationOps *configops.Service
	// build is the provenance the admin and health surfaces report, with
	// the start time New recorded.
	build controllers.BuildInfo
	// localGate mints and redeems console launch tickets against this
	// machine's local admin token. The runtime keeps it so a caller that owns
	// the process — `starport dev` — can sign a browser in without reading the
	// token file a second time and without the secret leaving this package.
	localGate    *localauth.Gate
	newConnector func(string, []catalogs.EndpointType, connectors.ProviderConfig) (connectors.Connector, error)
	lifecycle    []lifecycleEntry
	runtimeWG    sync.WaitGroup
	runtimeMu    sync.Mutex
	closeOnce    sync.Once
	closeErr     error
	recordOnce   sync.Once
}

// New creates the complete production runtime without starting background work.
func New(cfg *config.Config, options ...Option) (*App, error) {
	build, err := prepareComposition(cfg, options)
	if err != nil {
		return nil, err
	}
	certificate, err := cfg.LoadServerCertificate(context.Background())
	if err != nil {
		return nil, fmt.Errorf("validate server TLS: %w", err)
	}
	transportRegistry, err := connectors.ProductionTransportRegistry()
	if err != nil {
		return nil, fmt.Errorf("open transport registry: %w", err)
	}
	authenticationRegistry, err := providerauth.ProductionRegistry()
	if err != nil {
		return nil, fmt.Errorf("open provider authentication registry: %w", err)
	}
	build.build.StartedAt = time.Now()
	application := &App{
		config: cfg, transports: transportRegistry, authentication: authenticationRegistry,
		providerSettings: config.CloneProvidersConfig(cfg.Providers),
		newConnector:     build.factories.newConnector,
		build:            build.build,
		lifecycle:        make([]lifecycleEntry, 0, 5),
	}
	builder := runtimeBuilder{application: application, config: cfg, factories: build.factories, serverCertificate: certificate, listener: build.listener}
	if err := builder.compose(); err != nil {
		rollbackErr := application.closeLifecycle(context.Background())
		if rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("rollback application construction: %w", rollbackErr))
		}
		return nil, err
	}
	return application, nil
}

func prepareComposition(cfg *config.Config, options []Option) (buildOptions, error) {
	if cfg == nil {
		return buildOptions{}, ErrConfigRequired
	}
	if err := cfg.Validate(); err != nil {
		return buildOptions{}, fmt.Errorf("validate application config: %w", err)
	}
	if err := cfg.CheckLegacyPaths(context.Background()); err != nil {
		return buildOptions{}, err
	}
	if strings.TrimSpace(cfg.Security.MasterKey) == "" {
		return buildOptions{}, ErrCredentialsRequired
	}

	build := buildOptions{factories: defaultRuntimeFactories()}
	for _, option := range options {
		option(&build)
	}
	if err := validateFactories(build.factories); err != nil {
		return buildOptions{}, err
	}
	return build, nil
}

type runtimeBuilder struct {
	serverCertificate *tls.Certificate
	listener          net.Listener
	application       *App
	config            *config.Config
	factories         runtimeFactories
	apiKeys           apikey.Repository
	accounts          account.Repository
	providerKeys      keyring.ProviderKeys
	rateLimits        ratelimit.Repository
	usageRecords      usage.Repository
	usageSink         usage.Sink
	presets           presets.Repository
	sqlDB             *sqlstore.DB
	recoveryStartup   sqlstore.RecoveryStartupState
	templates         account.TemplateRepository
	audit             *audit.Repository
	files             *files.Service
	jobs              *jobs.Service
	batches           *jobs.BatchService
	gateway           proxy.Proxy
	console           console.PageServer
	metrics           *telemetry.Metrics
	tracing           *telemetry.Tracing
	auth              authRuntime
	gate              *localauth.Gate
	identityAuth      *identity.Authenticator
	// identityRepos is the durable people plane openIdentity opened, or zero
	// when this deployment configured no identity. The HTTP server receives
	// it either way and degrades the members surface to 503 when zero.
	identityRepos identity.Repositories
	// directory applies SCIM provisioning to identityRepos, or is nil when
	// identity is not configured. scimBaseURL is the base it serves.
	directory   *identity.Directory
	scimBaseURL string
}

// authRuntime is the resolved authentication mode and the store that keeps a
// console change. The two travel together because a mode nobody can persist is
// a mode the console must not offer to change: accepting a switch that a
// restart silently undoes is worse than refusing it.
type authRuntime struct {
	setting authmode.Setting
	store   authmode.Repository
}

func (b *runtimeBuilder) compose() error {
	steps := []func() error{
		b.validateCatalogStorage,
		b.inspectRecoveryStartup,
		b.guardStateRoot,
		b.guardLocalSetup,
		b.openStorage,
		b.checkRecoveryStartup,
		b.prepareInferencePolicy,
		b.openSQLStore,
		b.openConfigurationAuthority,
		b.openBudgetAdmission,
		b.openAuthorization,
		b.openBlob,
		b.openEvents,
		b.openConcepts,
		b.openJobService,
		b.openRegistry,
		b.openCache,
		b.buildGateway,
		b.openConsole,
		b.openIdentity,
		b.openAuthorizationCache,
		b.openHTTPServer,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func (b *runtimeBuilder) openStorage() error {
	store, err := b.factories.openStorage(b.config.RuntimeStorage())
	if err != nil {
		if store != nil {
			if closeErr := store.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("close failed storage: %w", closeErr))
			}
		}
		return fmt.Errorf("open storage: %w", err)
	}
	if store == nil {
		return ErrStorageRequired
	}
	b.application.store = store
	b.application.own("storage", func(context.Context) error { return store.Close() })
	return nil
}

// openEvents builds the webhook dispatcher, or nothing when configuration
// names no endpoint. It runs before openConcepts because the job service
// takes its notifier at construction. The dead-letter observer reads the
// metric surface through the builder: the surface itself builds later, in
// buildGateway, and the first delivery happens later still, behind a
// channel receive that orders the two.
func (b *runtimeBuilder) openEvents() error {
	dispatcher := events.NewDispatcher(
		b.config.Events.Endpoints(),
		b.config.Events.WebhookSecret,
		events.Options{OnDeadLetter: func(count int) {
			b.metrics.ObserveWebhookDeadLetters(count)
		}},
	)
	if dispatcher == nil {
		return nil
	}
	b.application.events = dispatcher
	b.application.own("webhook dispatcher", dispatcher.Close)
	if b.audit != nil {
		publishAuditRecords(b.audit, dispatcher)
	}
	return nil
}

// openSQLStore opens the relational store beside the key-value one and
// brings its schema current, so every repository that rides it reads a
// migrated database. The repositories themselves open in openConcepts with
// the rest.
func (b *runtimeBuilder) openSQLStore() error {
	db, err := b.factories.openSQL(b.config.Storage)
	if err != nil {
		return fmt.Errorf("open relational storage: %w", err)
	}
	if db == nil {
		return errors.New("relational storage is required")
	}
	b.sqlDB = db
	b.application.own("relational storage", func(context.Context) error { return db.Close() })
	migrateCtx, cancel := context.WithTimeout(context.Background(), relationalStartupTimeout)
	defer cancel()
	// Only a shared gateway reads the recovery approval. A local gateway
	// migrates its own schema as before.
	if _, shared := b.application.store.(storage.IncarnationProvider); shared {
		source, err := db.ReadUpgradeSource(migrateCtx)
		if err != nil {
			return fmt.Errorf("read relational upgrade source: %w", err)
		}
		if err := checkUpgradeSource(source); err != nil {
			return err
		}
	}
	if err := db.Migrate(migrateCtx); err != nil {
		return fmt.Errorf("migrate relational storage: %w", err)
	}
	if err := db.CheckImportBarrier(migrateCtx); err != nil {
		return fmt.Errorf("relational recovery required: %w", err)
	}
	// The audit trail opens here, so the shared configuration store writes
	// to the same trail. Prepare chains records written before the chain.
	trail, err := audit.Open(db, b.config.Audit.RetentionWindow())
	if err != nil {
		return fmt.Errorf("open audit repository: %w", err)
	}
	if err := trail.Prepare(migrateCtx); err != nil {
		return fmt.Errorf("prepare audit chain: %w", err)
	}
	b.audit = trail
	log.Info().Str("dialect", db.Dialect()).Msg("relational storage ready")
	return nil
}

// errUpgradeRequired reports shared stores that v1.2 wrote, or that an
// upgrade from v1.2 has not approved yet. The gateway refuses them before
// Migrate and the audit chain Prepare, so v1.2 can still run on them.
var errUpgradeRequired = errors.New("shared stores require starport upgrade before this release starts")

// checkUpgradeSource refuses the SQL states of a v1.2 upgrade source that a
// later approval check refuses too. Each refusal also wraps recovery.ErrClosed,
// the class of that later refusal. The SQL history of a v1.2 source starts
// with the v1.2 history and has no catalog_recovery row: the v1.2 schema, an
// interrupted schema step, and a complete schema step. The closed-boundary
// step writes a closed epoch-1 record, and only Witness.Initialize writes one.
// When the schema holds more than one recovery record, this check accepts it.
func checkUpgradeSource(source sqlstore.UpgradeSource) error {
	v12 := sqlstore.UpgradeV12Migrations()
	switch {
	case source.RecoveryRows == 0 && len(source.Migrations) >= len(v12) && slices.Equal(source.Migrations[:len(v12)], v12):
		if len(source.Migrations) == len(v12) {
			return fmt.Errorf("%w: relational storage has the v1.2 schema and no recovery record. Upgrade the stores with starport upgrade: %w", errUpgradeRequired, recovery.ErrClosed)
		}
		return fmt.Errorf("%w: relational storage has %d migrations and no recovery record. To continue an upgrade from v1.2, run starport upgrade. For new stores, run starport fleet init: %w", errUpgradeRequired, len(source.Migrations), recovery.ErrClosed)
	case source.Recovery != nil && !source.Recovery.Open && source.Recovery.Epoch == 1:
		return fmt.Errorf("%w: the recovery record of deployment %q is closed at epoch 1, and no approval opened it. To continue or roll back an upgrade from v1.2, run starport upgrade: %w", errUpgradeRequired, source.Recovery.DeploymentID, recovery.ErrClosed)
	}
	return nil
}

// openBlob opens the store that holds file bytes and reports which one it is.
//
// The report prints once at startup rather than per upload. An operator needs
// to know where the bytes land before the first request, because a deployment
// that meant to share a bucket and got a per-node directory looks healthy until
// a second node answers not-found.
func (b *runtimeBuilder) openBlob() error {
	store, err := b.factories.openBlob(context.Background(), b.config.Files)
	if err != nil {
		return fmt.Errorf("open file storage: %w", err)
	}
	if store == nil {
		return ErrBlobStorageRequired
	}
	b.application.blobStore = store
	event := log.Info().Str("backend", store.Backend())
	if b.config.Files.SelectedBackend() == config.BlobBackendFilesystem {
		event = event.Str("path", b.config.Files.Path)
	} else {
		// The bucket and the prefix identify the destination. Neither key ever
		// reaches a log line.
		event = event.Str("bucket", b.config.Files.ObjectStore.Bucket).
			Str("prefix", b.config.Files.ObjectStore.Prefix)
	}
	event.Msg("file byte storage configured")
	return nil
}

func (b *runtimeBuilder) openConcepts() error {
	catalogRuntime, err := b.factories.openCatalog(
		context.Background(),
		b.application.store,
		b.sqlDB,
		catalogSettings(b.config),
		runtimecatalog.DeploymentLookup(b.config.LookupDeployment),
	)
	if err != nil {
		return fmt.Errorf("open catalog: %w", err)
	}
	if catalogRuntime == nil || catalogRuntime.ControlPlane() == nil {
		return ErrCatalogRequired
	}
	b.application.catalogRuntime = catalogRuntime
	b.application.catalog = catalogRuntime.ControlPlane()
	generations := catalogRuntime.AcceptedStore()
	if generations == nil {
		return ErrCatalogRequired
	}
	b.application.catalogFreshness = runtimecatalog.NewFreshnessService(b.application.catalog, generations)
	// One deployment setting bounds the whole run: the operation registry and
	// the refresh it carries read the same cap, so the registry never cancels
	// a transfer the transfer policy still allows.
	b.application.catalogOperations = runtimecatalog.NewOperations(
		runtimecatalog.WithOperationTimeout(b.config.Catalog.RefreshTimeout),
	)
	b.application.own("catalog operations", func(context.Context) error {
		b.application.catalogOperations.Close()
		return nil
	})
	b.application.own("catalog runtime", catalogRuntime.Close)
	b.application.providerStates = providerstate.New()
	incidentTransitions, err := providerstate.OpenTransitions(b.sqlDB)
	if err != nil {
		return fmt.Errorf("open incident transition storage: %w", err)
	}
	b.application.incidentTransitions = incidentTransitions
	incidentHistory, err := statuspage.NewHistoryReader(
		statuspage.DefaultConfig(),
		catalogHealthAPISource{catalog: b.application.catalog},
	)
	if err != nil {
		return fmt.Errorf("open incident history reader: %w", err)
	}
	b.application.incidentHistory = incidentHistory
	if err := b.application.publishProviderCatalogState(); err != nil {
		return fmt.Errorf("project provider catalog state: %w", err)
	}
	providerReconciler, err := providers.NewReconciler(
		b.application.currentProviderCatalogView,
		b.config,
		b.application.providerSettings,
		b.application.publishProviderRuntime,
		b.config.CredentialSources.ReconcileTimeout,
		b.application.providerStates,
	)
	if err != nil {
		return fmt.Errorf("open provider reconciler: %w", err)
	}
	b.application.providerReconciler = providerReconciler
	startupProviders, startupFailures, err := b.config.ResolveProviderSetLocalIsolated(
		context.Background(),
		b.application.catalog.Current().Catalog().Providers(),
		b.application.providerSettings,
	)
	if err != nil {
		return fmt.Errorf("reconcile startup provider configuration: %w", err)
	}
	b.config.Providers = startupProviders
	startupView, err := b.application.currentProviderCatalogView()
	if err != nil {
		return err
	}
	if err := providerReconciler.Adopt(startupView, startupProviders); err != nil {
		return fmt.Errorf("adopt startup provider configuration: %w", err)
	}
	logProviderFailureIDs(
		"startup provider reconciliation",
		resolutionFailureIDs(startupFailures),
	)

	if err := b.openAccountAccess(); err != nil {
		return err
	}
	credentialRepository, err := credentials.Open(b.application.store)
	if err != nil {
		return fmt.Errorf("open provider credential repository: %w", err)
	}
	// A shared deployment fences counters with the budget recovery authority,
	// so a promoted Valkey node cannot admit again what only the old primary counted.
	if b.application.budget != nil && b.application.budget.shared != nil {
		b.rateLimits, err = ratelimit.OpenFenced(b.application.budget.shared, nil)
	} else {
		b.rateLimits, err = ratelimit.Open(b.application.store, nil)
	}
	if err != nil {
		return fmt.Errorf("open rate-limit repository: %w", err)
	}
	b.usageRecords, err = usage.Open(b.application.store, usage.Options{})
	if err != nil {
		return fmt.Errorf("open usage repository: %w", err)
	}
	b.presets, err = presets.Open(b.application.store)
	if err != nil {
		return fmt.Errorf("open preset repository: %w", err)
	}
	b.templates, err = account.OpenTemplates(b.sqlDB)
	if err != nil {
		return fmt.Errorf("open account template repository: %w", err)
	}
	if err := b.openFileService(); err != nil {
		return err
	}
	masterKey := []byte(b.config.Security.MasterKey)
	if len(masterKey) < 32 {
		masterKey = credentials.DeriveKeyFromPassword(b.config.Security.MasterKey)
	}
	credentialValidator, err := keyring.NewCatalogCredentialValidator(
		func(providerID catalogs.ProviderID) (catalogs.Provider, bool) {
			var snapshot *runtimecatalog.RoutableSnapshot
			if b.application.registry != nil {
				snapshot = b.application.registry.Snapshot()
			} else {
				snapshot = b.application.catalog.Current()
			}
			if snapshot == nil {
				return catalogs.Provider{}, false
			}
			provider, lookupErr := snapshot.Catalog().Provider(providerID)
			return provider, lookupErr == nil
		},
	)
	if err != nil {
		return fmt.Errorf("open provider credential validator: %w", err)
	}
	managedKeys, err := keyring.NewProviderKeys(credentialRepository, masterKey, credentialValidator, b.config.CredentialSources.Managed.Limits())
	if err != nil {
		return fmt.Errorf("open provider key service: %w", err)
	}
	b.providerKeys = managedKeys
	materialContext, stopMaterials := context.WithCancel(context.Background())
	materialDone := make(chan struct{})
	go func() {
		defer close(materialDone)
		_ = managedKeys.RunMaterialRefresh(materialContext)
	}()
	b.application.own("managed credential material", func(ctx context.Context) error {
		stopMaterials()
		select {
		case <-materialDone:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	return nil
}

// openAccountAccess opens who a request belongs to and how it proves it.
//
// The four steps run together because each one is unreadable without the ones
// before it: a gateway API key resolves to an account, and the authentication
// mode decides whether a deployment is allowed to hold no key at all.
func (b *runtimeBuilder) openAccountAccess() error {
	var err error
	b.accounts, err = account.Open(b.application.store, account.WithAuthorizationFence(b.application.authorization.kv.BeginMutation))
	if err != nil {
		return fmt.Errorf("open account repository: %w", err)
	}
	// Every gateway API key resolves to an account, so the canonical account has
	// to exist before the first key is read. The call is idempotent and safe
	// against a concurrent boot.
	if _, err := b.accounts.EnsureDefault(context.Background()); err != nil {
		return fmt.Errorf("ensure the default account: %w", err)
	}
	b.apiKeys, err = apikey.Open(b.application.store, apikey.WithAuthorizationFence(b.application.authorization.kv.BeginMutation))
	if err != nil {
		return fmt.Errorf("open API key repository: %w", err)
	}
	if err := b.resolveAuthMode(context.Background()); err != nil {
		return err
	}
	if err := requireAPIKey(context.Background(), b.apiKeys, b.auth.setting.Mode); err != nil {
		return err
	}
	if err := b.resolveLocalToken(context.Background()); err != nil {
		return err
	}
	// The identity callback base is the one public origin an operator
	// configures. Console session cookies follow its scheme on requests that
	// name its host, so a TLS proxy without a forwarded scheme still gets
	// Secure cookies.
	b.gate.UsePublicOrigin(b.config.Identity.CallbackBaseURL)
	return nil
}

// openFileService joins the two stores one stored file needs: the record
// repository in the key-value store and the bytes in the byte store. It runs
// after openBlob, because the service refuses to open without a byte store.
func (b *runtimeBuilder) openFileService() error {
	records, err := files.OpenRepository(b.application.store)
	if err != nil {
		return fmt.Errorf("open file repository: %w", err)
	}
	// The meter counts every account's stored bytes whether or not a bound is
	// set. A deployment that sets one later reads a true total rather than a
	// zero over storage that is already full.
	meter, err := storedbytes.NewStorageMeter(b.application.store)
	if err != nil {
		return fmt.Errorf("open stored byte meter: %w", err)
	}
	b.files, err = files.NewService(records, b.application.blobStore,
		files.WithRetention(b.config.Files.RetentionWindow()),
		files.WithMeter(meter))
	if err != nil {
		return fmt.Errorf("open file service: %w", err)
	}
	b.application.files = b.files
	return nil
}

// openJobService joins the two stores one video job needs: the record
// repository in the key-value store and the finished asset in the byte store.
// It runs after openBlob for the same reason the file service does.
func (b *runtimeBuilder) openJobService() error {
	records, err := jobs.OpenRepository(b.application.store)
	if err != nil {
		return fmt.Errorf("open job repository: %w", err)
	}
	meter, err := jobslots.Open(b.application.store)
	if err != nil {
		return fmt.Errorf("open job meter: %w", err)
	}
	b.application.jobClaims = meter
	// The reporter uses rates and measured usage retained by the job.
	accountant := proxy.NewJobAccountant(b.usageRecords)
	assetDownloads, err := assetfetch.New(b.config.Jobs.AssetDownloadOrigins)
	if err != nil {
		return fmt.Errorf("configure job asset downloads: %w", err)
	}
	b.application.own("video asset downloads", func(context.Context) error { return assetDownloads.Close() })
	serviceOptions := []jobs.ServiceOption{
		jobs.WithExternalAssets(assetDownloads),
		jobs.WithAssetStore(b.application.blobStore),
		jobs.WithWorkers(b.config.Jobs.WorkerBound(), b.config.Jobs.ExecutionWindow()),
		jobs.WithRetention(b.config.Jobs.AssetRetentionWindow()),
		jobs.WithAssetBound(b.config.Jobs.AssetBound()),
		jobs.WithJobMeter(meter),
		jobs.WithAccountant(accountant),
		jobs.WithRequiredSettlement(b.application.budget),
	}
	if b.application.events != nil {
		serviceOptions = append(serviceOptions,
			jobs.WithNotifier(jobEventNotifier{events: b.application.events}))
	}
	b.jobs, err = jobs.NewService(records, serviceOptions...)
	if err != nil {
		return fmt.Errorf("open job service: %w", err)
	}
	b.application.jobs = b.jobs

	// The batch service shares the store and the outstanding-work meter with
	// the video jobs, because a batch is the same kind of commitment: work an
	// account started and has not finished paying attention to.
	batchRecords, err := jobs.OpenBatchRepository(b.application.store)
	if err != nil {
		return fmt.Errorf("open batch repository: %w", err)
	}
	application := b.application
	b.batches, err = jobs.NewBatchService(batchRecords, jobs.WithBatchRecoveryRunner(func(ctx context.Context, batch jobs.Batch) (jobs.LineRunner, error) {
		runtime, ok := application.httpServer.(interface {
			BatchRecoveryRunner(context.Context, jobs.Batch) (jobs.LineRunner, error)
		})
		if !ok {
			return nil, jobs.ErrBatchSubmissionIncomplete
		}
		return runtime.BatchRecoveryRunner(ctx, batch)
	}), jobs.WithBatchJobMeter(meter), jobs.WithBatchFiles(func(batch jobs.Batch) jobs.BatchIO {
		return fileio.Store{Files: b.application.files, Account: batch.Account, InputFileID: batch.InputFileID, StoredBytesBound: batch.StoredBytesBound}
	}))
	if err != nil {
		return fmt.Errorf("open batch service: %w", err)
	}
	b.application.batches = b.batches
	return nil
}

func (b *runtimeBuilder) openRegistry() error {
	providerConfigs := providers.Configurations(b.config.Providers)
	registrations, err := buildRegistrations(
		b.application.catalog.Current().Catalog(),
		b.application.transports,
		b.application.authentication,
		providerConfigs,
		b.factories.newConnector,
	)
	if err != nil {
		return err
	}
	b.application.registry, err = registry.Open(b.application.catalog, registrations)
	if err != nil {
		return fmt.Errorf("open provider registry: %w", err)
	}
	b.application.own("registry", func(context.Context) error { return b.application.registry.Close() })
	return nil
}

func (b *runtimeBuilder) openCache() error {
	if b.config.Cache.Enabled && (b.config.Cache.ChatEnabled || b.config.Cache.EmbeddingsEnabled || b.config.Cache.ModelsEnabled || b.config.Cache.ProvidersEnabled) {
		var responseStore cache.ResponseStore
		managerConfig := cache.ManagerConfig{}
		if b.config.Cache.Backend == "valkey" && (b.config.Cache.ChatEnabled || b.config.Cache.EmbeddingsEnabled) {
			shared, err := cache.OpenShared(cache.SharedConfig{URL: b.config.Cache.URL, DeploymentID: b.config.EffectivePaths().DeploymentID, AllowInsecure: b.config.Cache.AllowInsecure, CAFile: b.config.Cache.CAFile})
			if err != nil {
				return fmt.Errorf("open shared cache: %w", err)
			}
			responseStore = shared
			managerConfig.Responses.Strategy = "distributed"
		}
		cacheManager, err := b.factories.newCache(managerConfig, responseStore)
		if err != nil {
			if cacheManager != nil {
				if closeErr := cacheManager.Close(); closeErr != nil {
					err = errors.Join(err, fmt.Errorf("close failed cache manager: %w", closeErr))
				}
			}
			if responseStore != nil {
				_ = responseStore.Close()
			}
			return fmt.Errorf("open cache manager: %w", err)
		}
		if cacheManager == nil {
			if responseStore != nil {
				_ = responseStore.Close()
			}
			return errors.New("cache factory returned no cache manager")
		}
		b.application.cacheManager = cacheManager
		b.application.own("cache", func(context.Context) error { return cacheManager.Close() })
	}
	return nil
}

func (b *runtimeBuilder) buildGateway() error {
	registryAdapter := connectorRegistryAdapter{registry: b.application.registry}
	availabilityOwner, err := availability.New(
		availability.DefaultConfig(),
		nil,
		providerAvailabilityPublisher{
			catalog: b.application.catalog, states: b.application.providerStates,
		},
	)
	if err != nil {
		return fmt.Errorf("open provider availability owner: %w", err)
	}
	b.application.availability = availabilityOwner
	approvals := b.config.InferenceDestinationApprovals
	if approvals == nil {
		bundled, err := runtimecatalog.Bundled()
		if err != nil {
			return fmt.Errorf("load bundled destination contracts: %w", err)
		}
		// openConcepts runs before this step and stores the startup provider
		// resolution in b.config.Providers. Approvals compile once from it, so a
		// later catalog refresh never changes an approved inference origin.
		approvals, err = providers.DeploymentDestinationApprovals(bundled, b.config.Providers)
		if err != nil {
			return fmt.Errorf("compile installation destination approvals: %w", err)
		}
	}
	routerOptions := []router.Option{
		router.WithBudgetAdmission(b.application.budget.admission),
		router.WithCatalog(b.application.catalog),
		router.WithAvailability(availabilityOwner),
		router.WithOutcomePublisher(b.application.providerStates),
		router.WithOperatorCredentialGate(b.application.providerStates),
		router.WithStoredCredentials(b.providerKeys),
		router.WithDestinationApprovals(approvals),
	}
	if b.config.Storage.Distributed() && b.application.store != nil {
		if err := availabilityOwner.UseSharedStore(b.application.store, availability.SharedConfig{}); err != nil {
			return fmt.Errorf("share provider availability state: %w", err)
		}
		latency := router.NewSharedLatencyTracker(nil, b.application.store)
		routerOptions = append(routerOptions, router.WithLatencyTracker(latency))
		b.application.advisory = &advisoryWorkers{workers: []func(context.Context){availabilityOwner.RunShared, latency.Run}}
		b.application.own("advisory exchange", b.application.advisory.Close)
	}
	modelRouter := router.New(registryAdapter, routerOptions...)
	proxyOptions := make([]proxy.Option, 0, 3)
	// Codecs build once here and serve every request concurrently.
	proxyOptions = append(proxyOptions, proxy.WithTokenEstimator(tokenize.NewEstimator()))
	if b.files != nil {
		proxyOptions = append(proxyOptions, proxy.WithFiles(storedDocuments{service: b.files}))
	}
	extractions, err := b.openExtractionCache()
	if err != nil {
		return err
	}
	proxyOptions = append(proxyOptions, proxy.WithDocumentCache(extractions))

	if b.application.cacheManager != nil {
		cacheConfig := &proxy.CacheConfig{
			EnableChatCache: b.config.Cache.ChatEnabled, EnableEmbeddingCache: b.config.Cache.EmbeddingsEnabled,
			EnableModelCache: b.config.Cache.ModelsEnabled, EnableProviderCache: b.config.Cache.ProvidersEnabled,
			CacheControlHeader: "X-Cache-Control",
		}
		if b.config.SemanticCache.Enabled && b.config.Cache.ChatEnabled {
			// The embedder calls the finished gateway, late-bound like the
			// guardrail moderator: the embedding rides the account's own
			// routing and draws its own usage record.
			cacheConfig.EnableSemanticCache = true
			cacheConfig.SemanticThreshold = b.config.SemanticCache.Threshold
			cacheConfig.SemanticMaxEntries = b.config.SemanticCache.MaxEntries
			cacheConfig.SemanticEmbedder = proxy.NewGatewayEmbedder(
				strings.TrimSpace(b.config.SemanticCache.Model),
				func() proxy.Proxy { return b.gateway },
			)
		}
		proxyOptions = append(proxyOptions, proxy.WithCache(b.application.cacheManager, cacheConfig))
	}
	b.gateway = proxy.New(b.application.registry, modelRouter, proxyOptions...)
	// Guardrails wrap inside the preset resolver so the checks read the
	// resolved request, and only when a check is configured: an unconfigured
	// deployment never enters this middleware, so it adds nothing to the hot
	// path. An unknown check name refuses to start.
	if names := b.config.Guardrails.Names(); len(names) > 0 {
		thresholds, err := b.config.Guardrails.CategoryThresholds()
		if err != nil {
			return fmt.Errorf("build guardrail pipeline: %w", err)
		}
		settings := guardrails.Settings{
			PIIMode:              b.config.Guardrails.PIIMode,
			ModerationThreshold:  b.config.Guardrails.ModerationThreshold,
			ModerationThresholds: thresholds,
		}
		if model := strings.TrimSpace(b.config.Guardrails.ModerationModel); model != "" {
			// The moderator calls the finished gateway, late-bound: the
			// classification then rides the account's own routing and
			// draws its own usage record like any moderation request.
			settings.Moderator = proxy.NewGatewayModerator(model, func() proxy.Proxy { return b.gateway })
		}
		pipeline, err := guardrails.BuildPipeline(names, settings)
		if err != nil {
			return fmt.Errorf("build guardrail pipeline: %w", err)
		}
		b.gateway = proxy.NewGuardrails(guardrails.StaticPolicy{Pipeline: pipeline}).Wrap(b.gateway)
	}
	// Preset references resolve before caching and routing so cache keys and
	// routes see the resolved request.
	b.gateway = proxy.NewPresetResolver(b.presets).Wrap(b.gateway)
	// The metric surface composes with the gateway even when the route is
	// admin-guarded; only "off" removes it entirely.
	if b.config.Telemetry.Metrics != config.TelemetryMetricsOff {
		b.metrics = telemetry.NewMetrics()
	}
	// The tracer builds only when an OTLP endpoint is configured, so an
	// unconfigured deployment dials nothing and every span call is a no-op.
	if b.config.Telemetry.TracesEndpoint != "" {
		tracing, err := telemetry.NewTracing(context.Background(), telemetry.TraceEndpoint{
			URL: b.config.Telemetry.TracesEndpoint, Base: b.config.Telemetry.TracesEndpointIsBase,
		})
		if err != nil {
			return fmt.Errorf("open trace exporter: %w", err)
		}
		b.tracing = tracing
		b.application.own("trace exporter", b.tracing.Shutdown)
	}
	// Usage capture wraps outside the proxy middleware chain so cache hits
	// and every terminal outcome produce a record. The metric surface rides
	// the same choke point: one completed request, one record, one scrape
	// observation.
	observers := []proxy.UsageObserver{b.metrics}
	// The export sink rides the same observer seam: every finalized record
	// streams to the configured target, and a drop lands on the scrape.
	if target := b.config.Telemetry.UsageExport; target != "" {
		sink, err := openUsageSink(target, b.metrics)
		if err != nil {
			return err
		}
		b.usageSink = sink
		b.application.own("usage export sink", sink.Close)
		observers = append(observers, usageSinkObserver{sink: sink})
	}
	usageCapture := proxy.NewUsageCapture(b.usageRecords, observers...)
	b.gateway = usageCapture.Wrap(b.gateway)
	b.application.own("usage capture", func(context.Context) error {
		usageCapture.Flush()
		return nil
	})
	return nil
}

// openUsageSink builds the export sink the configuration names: an http or
// https URL selects the posting sink, anything else a local NDJSON file.
// Dropped records count on the metric surface either way.
func openUsageSink(target string, metrics *telemetry.Metrics) (usage.Sink, error) {
	options := usage.SinkOptions{OnDrop: metrics.ObserveUsageExportDrops}
	if usageExportKind(target) == usageExportHTTP {
		return usage.NewHTTPSink(target, options), nil
	}
	sink, err := usage.NewFileSink(target, options)
	if err != nil {
		return nil, fmt.Errorf("open usage export sink: %w", err)
	}
	return sink, nil
}

// Usage export sink kinds, as the admin surface names them.
const (
	usageExportHTTP = "http"
	usageExportFile = "file"
)

// usageExportKind names the sink a target selects, or nothing when no
// target is configured.
func usageExportKind(target string) string {
	switch {
	case target == "":
		return ""
	case strings.HasPrefix(target, "http://"), strings.HasPrefix(target, "https://"):
		return usageExportHTTP
	default:
		return usageExportFile
	}
}

// usageSinkObserver adapts the sink onto the capture observer seam. Receive
// only buffers, so the synchronous observer contract holds.
type usageSinkObserver struct {
	sink usage.Sink
}

func (o usageSinkObserver) ObserveUsage(record usage.Record) {
	o.sink.Receive(record)
}

func (b *runtimeBuilder) openConsole() error {
	if !b.config.Console.Enabled {
		return nil
	}
	spa, err := console.NewSPAHandler(&log.Logger)
	if err != nil {
		return fmt.Errorf("open console: %w", err)
	}
	b.console = spa
	return nil
}

// fileBackend names where stored file bytes land, or nothing when this
// deployment stores no files. The admin surface reports it, so an operator
// confirms the destination without reading the process configuration.
func (b *runtimeBuilder) fileBackend() string {
	if b.application == nil || b.application.blobStore == nil {
		return ""
	}
	return b.application.blobStore.Backend()
}

// openIdentity turns on the identity seam when the operator configured any
// acquisition path — OAuth applications, WorkOS SSO, or both. It runs after
// openConcepts so the gate and the relational store both exist. A deployment
// with no identity configuration skips all of it: the identity grant stays
// inert and the console keeps its machine-local grants.
func (b *runtimeBuilder) openIdentity() error {
	if !b.config.Identity.Enabled() {
		return nil
	}
	repositories, err := identity.Open(b.sqlDB, identity.WithAuthorizationFence(b.application.authorization.sql.BeginMutation))
	if err != nil {
		return fmt.Errorf("open identity repositories: %w", err)
	}
	acquisition, err := b.config.IdentityAcquisition()
	if err != nil {
		return fmt.Errorf("open identity acquisition: %w", err)
	}
	if acquisition.CallbackBaseURL == "" {
		// The bind address is the one URL this gateway certainly serves. An
		// operator fronting it with a proxy sets the base explicitly.
		acquisition.CallbackBaseURL = fmt.Sprintf("http://%s:%d",
			b.config.Server.Host, b.config.Server.Port)
	}
	authenticator, err := identity.NewAuthenticator(acquisition, repositories)
	if err != nil {
		return fmt.Errorf("open identity acquisition: %w", err)
	}
	b.gate.UseIdentityProvider(authenticator)
	resolver, err := identity.NewAccountResolver(repositories.Users, repositories.AccountGrants)
	if err != nil {
		return fmt.Errorf("open identity account resolver: %w", err)
	}
	b.gate.UseAccountResolver(resolver)
	directory, err := identity.NewDirectory(repositories, acquisition.Roles)
	if err != nil {
		return fmt.Errorf("open identity directory: %w", err)
	}
	b.identityAuth = authenticator
	b.identityRepos = repositories
	b.directory = directory
	b.scimBaseURL = strings.TrimRight(strings.TrimSpace(acquisition.CallbackBaseURL), "/") + server.SCIMBasePath
	log.Info().
		Strs("providers", authenticator.Providers()).
		Msg("Identity acquisition ready")
	// Discovery runs in the background and bounds itself. A provider that
	// fails refuses requests and retries later; startup continues.
	go func() {
		for provider, failure := range authenticator.Prepare(context.Background()) {
			log.Warn().Err(failure).Str("provider", provider).
				Msg("Identity provider is unavailable; it retries on the next request")
		}
	}()
	return nil
}

// identityAuthenticator hands the acquisition seam across as the server's
// contract. The nil check matters: a nil *identity.Authenticator wrapped in a
// non-nil interface would make the routes call a nil receiver instead of
// reading "not configured".
func (b *runtimeBuilder) identityAuthenticator() controllers.IdentityAuthenticator {
	if b.identityAuth == nil {
		return nil
	}
	return b.identityAuth
}

// eventEmitter hands the dispatcher across as the server's contract, with
// the same nil check identityAuthenticator makes: a nil *events.Dispatcher
// wrapped in a non-nil interface would defeat every emit-site guard.
func (b *runtimeBuilder) eventEmitter() controllers.EventEmitter {
	if b.application.events == nil {
		return nil
	}
	return b.application.events
}

// webhookReporter hands the dispatcher to the admin summary under the same
// nil rule eventEmitter keeps: no dispatcher, no reporter.
func (b *runtimeBuilder) webhookReporter() controllers.WebhookReporter {
	if b.application.events == nil {
		return nil
	}
	return b.application.events
}

// deployment projects the loaded configuration onto what the admin surface
// states. It carries values and live readers only, so the controller never
// reads the environment and never holds the configuration itself.
func (b *runtimeBuilder) deployment() controllers.Deployment {
	cfg := b.config
	deployment := controllers.Deployment{
		ResponseCache:     func() controllers.CacheFillStatus { return cacheStatus(b.application.cacheManager.FillStatus()) },
		ExtractionCache:   func() controllers.CacheFillStatus { return cacheStatus(b.application.extractionCache.FillStatus()) },
		StorageMode:       cmp.Or(cfg.Storage.Mode, storage.StorageTypeBadger),
		RelationalMode:    cmp.Or(cfg.Storage.SQL.Mode, sqlstore.TypeSQLite),
		MetricsMode:       cmp.Or(cfg.Telemetry.Metrics, config.TelemetryMetricsOn),
		TracesEndpoint:    cfg.Telemetry.TracesEndpoint,
		UsageExportKind:   usageExportKind(cfg.Telemetry.UsageExport),
		GuardrailChecks:   cfg.Guardrails.Names(),
		PIIMode:           cfg.Guardrails.PIIMode,
		ModerationModel:   strings.TrimSpace(cfg.Guardrails.ModerationModel),
		AuditRetention:    cfg.Audit.RetentionWindow(),
		FileRetention:     cfg.Files.RetentionWindow(),
		JobAssetRetention: cfg.Jobs.AssetRetentionWindow(),
	}
	if b.usageSink != nil {
		deployment.UsageExport = b.usageSink
	}
	return deployment
}

func (b *runtimeBuilder) openHTTPServer() error {
	// Workers stop before the registry and storage close. HTTP drains first.
	b.application.own("video workers", b.jobs.Close)
	serverCfg := serverConfig(b.config, b.auth)
	serverCfg.TLSCertificate = b.serverCertificate
	serverCfg.Build = b.application.build
	serverCfg.Listener = b.listener
	configuration, err := b.configurationOperations()
	if err != nil {
		return fmt.Errorf("open configuration operations: %w", err)
	}
	b.application.configurationOps = configuration
	httpServer, err := b.factories.newServer(serverCfg, server.Dependencies{
		Readiness:           b.application.admissionReady,
		RecoveryAdmission:   b.application.recoveryAdmission,
		AuthorizationStatus: b.application.authorizationStatus,
		Service:             b.gateway, APIKeys: b.apiKeys, Accounts: b.accounts,
		Authorization:   b.application.authorization.cache,
		PermissionClock: b.application.authorization.clock,
		ProviderKeys:    b.providerKeys,
		RateLimits:      b.rateLimits, ProviderOperations: b.application, Console: b.console,
		Usage: b.usageRecords, Catalog: b.application, Configuration: configuration, Presets: b.presets,
		DiscoveryRegistry: b.application.registry,
		Templates:         b.templates,
		Files:             b.files,
		Jobs:              b.jobs,
		Batches:           b.batches,
		FileBackend:       b.fileBackend(),
		LocalGate:         b.gate,
		IdentityAuth:      b.identityAuthenticator(),
		Identity:          b.identityRepos,
		Directory:         b.directory,
		SCIMBaseURL:       b.scimBaseURL,
		Telemetry:         b.metrics,
		Tracing:           b.tracing,
		Audit:             b.audit,
		Events:            b.eventEmitter(),
		Webhooks:          b.webhookReporter(),
		Deployment:        b.deployment(),
	})
	if err != nil {
		if httpServer != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), b.config.Server.ShutdownTimeout)
			shutdownErr := closeHTTPServer(shutdownCtx, httpServer)
			cancel()
			if shutdownErr != nil {
				err = errors.Join(err, fmt.Errorf("close failed HTTP server: %w", shutdownErr))
			}
		}
		return fmt.Errorf("open HTTP server: %w", err)
	}
	if httpServer == nil {
		return errors.New("server factory returned no HTTP server")
	}
	b.application.httpServer = httpServer
	b.application.own("HTTP server", func(ctx context.Context) error { return closeHTTPServer(ctx, httpServer) })
	b.ownEndpointRecord()
	return nil
}

// closeHTTPServer drains a serving server and releases a listener that never
// served.
func closeHTTPServer(ctx context.Context, httpServer httpRuntime) error {
	return errors.Join(httpServer.Shutdown(ctx), httpServer.Close())
}

// requireAPIKey refuses to start a gateway no one can reach. A deployment
// that requires a gateway API key and holds none serves 401 to every request,
// which is a misconfiguration worth failing on rather than a state worth
// running in.
//
// With authentication disabled the same empty store is the expected state:
// there is nothing to authenticate, and an operator trying Starport for the
// first time has not issued a key yet. That is the whole point of the mode.
func requireAPIKey(ctx context.Context, apiKeys apikey.Repository, mode authmode.Mode) error {
	if mode.Effective() == authmode.Disabled {
		return nil
	}
	records, err := apiKeys.List(ctx, 1, 0)
	if err != nil {
		return fmt.Errorf("list gateway API keys: %w", err)
	}
	if len(records) == 0 {
		return ErrAPIKeyRequired
	}
	return nil
}

// resolveAuthMode decides the authentication mode this process runs in, from
// what the operator stated and what a previous console change stored.
//
// It runs before requireAPIKey because the two answer one question in
// sequence: what mode is this, and given that mode is this gateway reachable.
// Reading the raw configuration value here instead would judge a deployment by
// a mode it is not running in.
func (b *runtimeBuilder) resolveAuthMode(ctx context.Context) error {
	store, err := authmode.Open(b.application.store)
	if err != nil {
		return fmt.Errorf("open authentication mode repository: %w", err)
	}
	var persisted authmode.Setting
	record, err := store.Get(ctx)
	switch {
	case err == nil:
		persisted = record.Setting
	case errors.Is(err, authmode.ErrNotFound):
		// Nothing stored is the ordinary first-boot state.
	default:
		return fmt.Errorf("read the stored authentication mode: %w", err)
	}

	setting := authmode.Resolve(b.config.Security.AuthMode, b.config.AuthModeSource(), persisted).Effective()
	// A stored "disabled" is validated against this process's bind address and
	// not the one it was stored on. An operator who disabled authentication on
	// a laptop and redeployed the same data directory behind a public address
	// would otherwise carry an open gateway across with it. A stated mode is
	// not repaired here, because startup validation already refused it.
	if setting.Mode == authmode.Disabled && setting.Source == authmode.SourceConsole &&
		!authmode.AllowsDisabled(b.config.Server.Host, b.config.Security.AllowRemoteNoAuth) {
		log.Warn().
			Str("bind_host", b.config.Server.Host).
			Msg("Ignoring the stored disabled authentication mode: the bind address is not loopback")
		setting = authmode.Setting{Mode: authmode.Required, Source: authmode.SourceDefault}
	}
	b.auth = authRuntime{setting: setting, store: store}
	return nil
}

// resolveLocalToken mints this machine's local admin token if it does not exist
// yet, and refuses to start when serving it would expose it.
//
// Minting at startup rather than on first use is what makes the credential
// available to an operator who has just installed Starport: the file is there
// before they need it, and `starport auth token` prints the same value the
// gateway is holding. Two gateways starting at once take a file lock and agree
// on one token, so the value an operator reads is the value both processes
// accept.
func (b *runtimeBuilder) resolveLocalToken(ctx context.Context) error {
	// A development gateway never writes the token file. It reads the
	// machine's token when one exists, so `starport auth token` and the
	// console paste path agree with it; a machine that holds none gets an
	// ephemeral in-memory token, minted at startup and gone with the
	// process, because writing the file would break the development promise
	// that nothing lands on disk.
	if b.config.Security.LocalTokenReadOnly() {
		token, held, err := peekMachineToken(ctx, b.config.Security.LocalTokenPath)
		if err != nil {
			return err
		}
		if !localauth.AllowsExposure(b.config.Server.Host, token) {
			return fmt.Errorf(
				"%w and this gateway binds %s: a read-only token is never rotated here, so it serves loopback alone",
				ErrLocalTokenExposed, b.config.Server.Host,
			)
		}
		b.gate = localauth.NewGate(token, b.config.Server.Host)
		b.application.localGate = b.gate
		log.Info().
			Uint64("generation", token.Generation).
			Bool("machine_token", held).
			Msg("Local admin token ready: read-only, nothing written to disk")
		return nil
	}
	if b.config.Security.LocalTokenPath == "" {
		return ErrLocalTokenPathRequired
	}
	store, err := localauth.NewStore(b.config.Security.LocalTokenPath)
	if err != nil {
		return fmt.Errorf("open the local admin token: %w", err)
	}
	token, minted, err := store.LoadOrMint(ctx, time.Now())
	if err != nil {
		return fmt.Errorf("read the local admin token: %w", err)
	}
	// The refusal is here rather than in configuration validation because it
	// depends on what is on disk: the same configuration is safe with a rotated
	// token and unsafe with a first-boot one, and validation does not read files.
	if !localauth.AllowsExposure(b.config.Server.Host, token) {
		return fmt.Errorf(
			"%w and this gateway binds %s: the first-boot token was printed to this machine's "+
				"terminal, so it is safe only where it was born. Run %q and start again",
			ErrLocalTokenExposed, b.config.Server.Host, localauth.RotateCommand,
		)
	}
	// The gate holds the token the gateway just read, so a launch ticket minted
	// by the CLI from the same file verifies here. It is the only thing that
	// keeps the secret after this function returns; nothing else in the runtime
	// needs it, and the value is never logged.
	b.gate = localauth.NewGate(token, b.config.Server.Host)
	b.application.localGate = b.gate
	log.Info().
		Str("token_file", store.Path()).
		Uint64("generation", token.Generation).
		Bool("minted", minted).
		Msg("Local admin token ready")
	return nil
}

// peekMachineToken reads the machine's local admin token without touching the
// disk, and mints an ephemeral one when the machine holds none. The second
// return value reports whether the token is the machine's, so the log can say
// which credential the paste path will accept. A token file that exists but
// does not read is an error, not a mint: an ephemeral token would silently
// disagree with the one `starport auth token` refuses to print.
func peekMachineToken(ctx context.Context, path string) (localauth.Token, bool, error) {
	if path != "" {
		store, err := localauth.NewStore(path)
		if err != nil {
			return localauth.Token{}, false, fmt.Errorf("open the local admin token: %w", err)
		}
		token, err := store.Peek(ctx)
		switch {
		case err == nil:
			return token, true, nil
		case !errors.Is(err, localauth.ErrNotFound):
			return localauth.Token{}, false, fmt.Errorf("read the local admin token: %w", err)
		}
	}
	token, err := localauth.Mint(1, time.Now())
	if err != nil {
		return localauth.Token{}, false, fmt.Errorf("mint an ephemeral local admin token: %w", err)
	}
	return token, false, nil
}

// Run starts explicit runtime work and closes all dependencies on exit.
func (a *App) Run(ctx context.Context) error {
	if ctx == nil {
		return errors.New("application run context is required")
	}
	// The gateway holds its address before any background work starts, so a
	// busy port fails here and names the port.
	if _, err := a.Bind(); err != nil {
		return errors.Join(err, a.closeWithTimeout())
	}
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	if err := a.registry.Start(runCtx); err != nil {
		return errors.Join(fmt.Errorf("start registry: %w", err), a.closeWithTimeout())
	}
	if a.providerReconciler != nil {
		a.runtimeWG.Add(1)
		go func() {
			defer a.runtimeWG.Done()
			a.providerReconcileLoop(runCtx)
		}()
	}
	if a.files != nil && a.config.Files.SweepEvery() > 0 {
		a.runtimeWG.Add(1)
		go func() {
			defer a.runtimeWG.Done()
			a.fileSweepLoop(runCtx)
		}()
	}
	if a.jobs != nil && a.config.Jobs.SweepEvery() > 0 {
		a.runtimeWG.Add(1)
		go func() {
			defer a.runtimeWG.Done()
			a.jobSweepLoop(runCtx)
		}()
	}
	if a.providerStates != nil && a.catalog != nil {
		incidentPoller, err := statuspage.New(
			statuspage.DefaultConfig(),
			catalogHealthAPISource{catalog: a.catalog},
			providerIncidentPublisher{
				states:      a.providerStates,
				transitions: a.incidentTransitions,
				events:      a.events,
			},
		)
		if err != nil {
			return errors.Join(fmt.Errorf("open status-page poller: %w", err), a.closeWithTimeout())
		}
		a.runtimeWG.Add(1)
		go func() {
			defer a.runtimeWG.Done()
			incidentPoller.Run(runCtx)
		}()
	}
	if a.catalogRuntime != nil {
		if err := a.catalogRuntime.Start(runCtx); err != nil {
			return errors.Join(
				fmt.Errorf("start catalog runtime: %w", err),
				a.closeWithTimeout(),
			)
		}
		candidate, err := a.catalogRuntime.CurrentCandidate(runCtx)
		switch {
		case err != nil:
			log.Warn().Err(err).Msg(
				"catalog runtime reports no candidate yet; waiting for the first one",
			)
		default:
			// activateRuntimeState owns the sanitized log line, so the
			// startup path only keeps serving what it already has.
			_ = a.activateRuntimeState(runCtx, candidate)
		}
		a.runtimeWG.Add(1)
		go func() {
			defer a.runtimeWG.Done()
			a.catalogCandidateLoop(runCtx)
		}()
	}

	if a.authorization != nil {
		a.authorization.monitor.Start(runCtx)
	}

	if a.advisory != nil {
		a.advisory.Start(runCtx)
	}
	if a.budget != nil && a.budget.recovery != nil {
		a.runtimeWG.Go(func() { a.budgetRecoveryLoop(runCtx) })
	}
	if a.budget != nil && a.budget.shared != nil {
		a.runtimeWG.Go(func() { a.recoveryObservationLoop(runCtx) })
	}
	if a.configuration != nil {
		a.runtimeWG.Go(func() { a.configurationObservationLoop(runCtx) })
	}

	serverResult := make(chan error, 1)
	go func() { serverResult <- a.httpServer.Serve() }()

	var runErr error
	select {
	case <-runCtx.Done():
	case err := <-serverResult:
		if err == nil {
			runErr = errors.New("HTTP server stopped before application cancellation")
		} else {
			runErr = fmt.Errorf("HTTP server: %w", err)
		}
	}
	cancelRun()
	a.runtimeWG.Wait()
	return errors.Join(runErr, a.closeWithTimeout())
}

// Bind holds the HTTP listen address, writes the endpoint record, and returns
// the bound address. A second call returns the same address. A busy port fails
// with an error that names the port.
func (a *App) Bind() (net.Addr, error) {
	address, err := a.httpServer.Bind()
	if err != nil {
		return nil, BindFailure(err)
	}
	a.recordOnce.Do(func() { a.writeEndpointRecord(address) })
	return address, nil
}

// BindFailure states a failed HTTP bind for the operator. A busy port names
// the port and the remedy.
func BindFailure(err error) error {
	if _, busy := errors.AsType[*endpoint.BusyError](err); busy {
		return fmt.Errorf("HTTP server: %w; stop the process that holds it or set STARPORT_SERVER_PORT to a free port", err)
	}
	return fmt.Errorf("HTTP server: %w", err)
}

// Close stops owned dependencies in reverse construction order.
func (a *App) Close(ctx context.Context) error {
	if a.batches != nil {
		if err := a.batches.Close(ctx); err != nil {
			return fmt.Errorf("drain batch workers: %w", err)
		}
	}
	a.closeOnce.Do(func() { a.closeErr = a.closeLifecycle(ctx) })
	return a.closeErr
}

func (a *App) own(name string, closeResource func(context.Context) error) {
	a.lifecycle = append(a.lifecycle, lifecycleEntry{name: name, close: closeResource})
}

func (a *App) closeLifecycle(ctx context.Context) error {
	var closeErrors []error
	for index := len(a.lifecycle) - 1; index >= 0; index-- {
		entry := a.lifecycle[index]
		if err := entry.close(ctx); err != nil {
			closeErrors = append(closeErrors, fmt.Errorf("close %s: %w", entry.name, err))
		}
	}
	a.lifecycle = nil
	return errors.Join(closeErrors...)
}

func (a *App) closeWithTimeout() error {
	timeout := a.config.Server.ShutdownTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return a.Close(ctx)
}

func defaultRuntimeFactories() runtimeFactories {
	return runtimeFactories{
		openStorage:        openStorage,
		openSQL:            openSQL,
		inspectRecoverySQL: inspectRecoverySQL,
		openBlob:           openBlob,
		// One source, one runtime. The composition root names no
		// local-or-remote choice: the operator selects a source kind, and
		// every kind reaches the same connected runtime.
		openCatalog: func(
			ctx context.Context,
			store storage.KVStore,
			db *sqlstore.DB,
			settings runtimecatalog.Settings,
			lookup runtimecatalog.DeploymentLookup,
		) (catalogRuntime, error) {
			runtime, err := runtimecatalog.OpenRuntimeWithRecovery(ctx, store, db, settings, lookup)
			if err != nil {
				return nil, err
			}
			return runtime, nil
		},
		openReadOnlyStorage: storage.OpenReadOnly,
		openPromotionRequests: func(ctx context.Context, store storage.KVStore, db *sqlstore.DB, deployment string) (promotionRequests, error) {
			requests, err := runtimecatalog.OpenPromotionRequests(ctx, store, db, deployment)
			if err != nil {
				return nil, err
			}
			return requests, nil
		},
		openBaselineObserver: func(
			ctx context.Context,
			store storage.KVStore,
			db *sqlstore.DB,
			settings runtimecatalog.Settings,
			lookup runtimecatalog.DeploymentLookup,
		) (baselineObserver, error) {
			observer, err := runtimecatalog.OpenBaselineObserver(ctx, store, db, settings, lookup)
			if err != nil {
				return nil, err
			}
			return observer, nil
		},
		newConnector: func(
			provider string,
			endpointTypes []catalogs.EndpointType,
			config connectors.ProviderConfig,
		) (connectors.Connector, error) {
			transportRegistry, err := connectors.ProductionTransportRegistry()
			if err != nil {
				return nil, err
			}
			return transportRegistry.NewProviderConnector(
				catalogs.ProviderID(provider),
				endpointTypes,
				config,
			)
		},
		newCache: cache.NewCacheManager,
		newServer: func(cfg *server.Config, dependencies server.Dependencies) (httpRuntime, error) {
			httpServer, err := server.New(cfg, dependencies)
			if err != nil {
				return nil, err
			}
			return httpServer, nil
		},
	}
}

// catalogSettings translates the deployment catalog settings into the plain
// settings the catalog package owns. The configuration package holds no
// Starmap option, and this is the only place composition restates the map.
//
// The listen address comes from the server settings, because the instance
// identity has to separate two gateway processes on one host.
func catalogSettings(deployment *config.Config) runtimecatalog.Settings {
	cfg := deployment.Catalog
	paths := deployment.EffectivePaths()
	baseline := paths.BaselineDir
	return runtimecatalog.Settings{
		BaselineDirectory:         baseline,
		CredentialPolicyDirectory: deployment.CatalogCredentialPolicyDirectory(),
		SourceCacheDirectory:      paths.CacheDir,
		InstanceID:                paths.InstanceID,
		DeploymentID:              paths.DeploymentID,
		Values:                    cfg.CatalogValues(),
		AppliedPolicyChecksum:     deployment.AppliedRevision().Checksum,
		ListenAddress: net.JoinHostPort(
			deployment.Server.Host, strconv.Itoa(deployment.Server.Port),
		),
		StateDirectory:       cfg.StateDirectory,
		PermissionClock:      cfg.PermissionClock,
		Source:               cfg.Source,
		SourceURL:            cfg.SourceURL,
		SourceAPIKey:         cfg.SourceAPIKey,
		SourceRepository:     cfg.SourceRepository,
		SourceChannel:        cfg.SourceChannel,
		SourceSignerWorkflow: cfg.SourceSignerWorkflow,
		SourceToken:          cfg.SourceToken,
		SourcePollInterval:   cfg.SourcePollInterval,
		SourceStartupPolicy:  cfg.SourceStartupPolicy,
		SourceAuthorityID:    cfg.SourceAuthorityID,
		SourcePolicyID:       cfg.SourcePolicyID,
		SourceMaxAge:         cfg.SourceMaxAge,
		SourceMaxHops:        cfg.SourceMaxHops,
		AcquisitionEnabled:   cfg.AcquisitionEnabled,
		AcquisitionInterval:  cfg.AcquisitionInterval,
		WorkspacePath:        cfg.WorkspacePath,
		StartupSpread:        cfg.StartupSpread,
		TransferIdleTimeout:  cfg.TransferIdleTimeout,
		TransferMaxDuration:  cfg.TransferMaxDuration,
		RefreshTimeout:       cfg.RefreshTimeout,
	}
}

func (a *App) syncCatalog(ctx context.Context) (runtimecatalog.Candidate, error) {
	if a == nil || a.catalogRuntime == nil {
		return runtimecatalog.Candidate{}, ErrCatalogRequired
	}
	return a.catalogRuntime.RefreshCandidate(ctx, a.config.Catalog.RefreshTimeout)
}

// activateRuntimeState validates one candidate and advances the routable head.
// A candidate that fails leaves the accepted head where it is, and the refusal
// is recorded with its safe cause so the admin surface separates a refused
// candidate from the retained generation. Catalog permission controls new attempts.
func (a *App) activateRuntimeState(ctx context.Context, candidate runtimecatalog.Candidate) error {
	err := a.applyCandidate(ctx, candidate)
	if err == nil {
		return nil
	}
	if a.catalogRuntime != nil {
		a.catalogRuntime.Reject(candidate, err)
	}
	// The log carries the closed-set reason and the generation, never the
	// failure text, because a provider or source failure can hold an address.
	log.Warn().
		Str("reason", string(runtimecatalog.ClassifyOperationFailure(err))).
		Str("candidate_generation_id", candidate.State.GenerationID).
		Bool("new_attempts_allowed", a.catalog.Current().AllowsNewAttempt()).
		Msg("catalog candidate refused; accepted metadata retained")
	return err
}

// applyCandidate performs the validation and the acceptance of one candidate.
func (a *App) applyCandidate(ctx context.Context, candidate runtimecatalog.Candidate) error {
	a.runtimeMu.Lock()
	defer a.runtimeMu.Unlock()
	state := candidate.State
	if state.Catalog == nil || strings.TrimSpace(state.GenerationID) == "" {
		return ErrCatalogRequired
	}
	current := a.catalog.Current()
	if current != nil &&
		current.GenerationID() == state.GenerationID &&
		current.PayloadChecksum() == state.PayloadChecksum {
		// Matching bootstrap bytes can precede durable acceptance. Recheck the
		// original publication fence without rebuilding unchanged routes.
		if a.catalogRuntime != nil {
			return a.catalogRuntime.Accept(ctx, candidate)
		}
		return nil
	}
	resolved, failures, err := a.config.ResolveProviderSetLocalIsolated(
		ctx,
		state.Catalog.Providers(),
		a.providerSettings,
	)
	if err != nil {
		return fmt.Errorf("resolve provider runtime configuration: %w", err)
	}
	registrations, err := buildRegistrations(
		state.Catalog,
		a.transports,
		a.authentication,
		providers.Configurations(resolved),
		a.newConnector,
	)
	if err != nil {
		return err
	}
	prepared, err := a.registry.Prepare(registrations)
	if err != nil {
		return err
	}
	availability := prepared.Availability()
	if err := a.catalog.ValidateRuntime(state, availability); err != nil {
		return errors.Join(
			fmt.Errorf("%w: %w", runtimecatalog.ErrRouteValidationFailed, err),
			prepared.Close(),
		)
	}
	if a.catalogRuntime != nil {
		if err := a.catalogRuntime.Accept(ctx, candidate); err != nil {
			return errors.Join(
				fmt.Errorf("record accepted catalog generation: %w", err),
				prepared.Close(),
			)
		}
	}
	snapshot, err := a.catalog.ReplaceRuntime(state, availability)
	if err != nil {
		return errors.Join(err, prepared.Close())
	}
	if err := a.registry.Publish(prepared, snapshot); err != nil {
		return errors.Join(err, prepared.Close())
	}
	if err := a.publishProviderCatalogState(); err != nil {
		return err
	}
	a.config.Providers = config.CloneProvidersConfig(resolved)
	if a.providerReconciler != nil {
		if err := a.providerReconciler.Adopt(providerCatalogView(state), resolved); err != nil {
			return err
		}
	}
	logProviderFailureIDs(
		"catalog provider reconciliation",
		resolutionFailureIDs(failures),
	)
	return nil
}

// fileSweepLoop reclaims expired and abandoned file storage on an interval.
//
// The pass runs once at startup, because a deployment that restarts more often
// than the interval would otherwise never reclaim anything. Every later pass
// waits for the tick.
func (a *App) fileSweepLoop(ctx context.Context) {
	interval := a.config.Files.SweepEvery()
	a.sweepFiles(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.sweepFiles(ctx)
		}
	}
}

// sweepFiles runs one pass and reports what it reclaimed.
//
// A quiet pass logs nothing. An operator reading a log for the reason a disk
// filled needs to see the passes that removed something, and a line every hour
// saying zero would bury them.
func (a *App) sweepFiles(ctx context.Context) {
	result, err := a.files.Sweep(ctx)
	if err != nil {
		log.Warn().Err(err).
			Int("reclaimed", result.Total()).
			Msg("file sweep did not finish; the next pass retries the rest")
	}
	if result.Total() == 0 {
		return
	}
	log.Info().
		Int("expired", result.Expired).
		Int("abandoned", result.Abandoned).
		Int("resumed", result.Resumed).
		Msg("file sweep reclaimed storage")
}

// jobSweepLoop closes the books on jobs nobody came back for, on an interval.
// It follows the file sweep: one pass at startup, then one per tick.
func (a *App) jobSweepLoop(ctx context.Context) {
	interval := a.config.Jobs.SweepEvery()
	a.sweepJobAssets(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.sweepJobAssets(ctx)
		}
	}
}

// sweepJobAssets runs one pass and reports what it reclaimed. A quiet pass logs
// nothing, for the reason the file sweep gives.
func (a *App) sweepJobAssets(ctx context.Context) {
	if a.jobClaims != nil {
		result, err := a.jobClaims.RecoverPending(ctx)
		if err != nil {
			log.Warn().Err(err).Int("failed", result.Failed).Msg("pending job claims require recovery")
		}
		if result.Released > 0 {
			log.Info().Int("released", result.Released).Msg("recovered unattached job claims")
		}
	}
	if a.batches != nil {
		result, err := a.batches.Sweep(ctx)
		if err != nil {
			log.Warn().Err(err).Int("scanned", result.Scanned).Int("failed", result.Failed).
				Msg("batch recovery requires another pass")
		}
		if result.Released > 0 {
			log.Info().Int("released", result.Released).Msg("batch recovery released finished work")
		}
	}
	result, err := a.jobs.Sweep(ctx)
	if err != nil {
		log.Warn().Err(err).
			Int("reclaimed", result.Expired).
			Msg("job sweep did not finish; the next pass retries the rest")
	}
	if result.Expired == 0 && result.AwaitingReconciliation == 0 && result.Accounted == 0 && result.Released == 0 {
		return
	}
	log.Info().
		Int("expired", result.Expired).
		Int("awaiting_reconciliation", result.AwaitingReconciliation).
		Int("accounted", result.Accounted).
		Int("released", result.Released).
		Msg("job sweep checked retained work and storage")
}

// catalogCandidateLoop validates and accepts every candidate the connected
// runtime publishes. The runtime owns the source and acquisition schedules, so
// composition keeps no interval of its own.
func (a *App) catalogCandidateLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case candidate, ok := <-a.catalogRuntime.Updates():
			if !ok {
				return
			}
			_ = a.activateRuntimeState(ctx, candidate)
		}
	}
}

func validateFactories(factories runtimeFactories) error {
	if factories.openStorage == nil || factories.openSQL == nil ||
		factories.openBlob == nil || factories.inspectRecoverySQL == nil ||
		factories.openCatalog == nil || factories.newConnector == nil ||
		factories.newCache == nil || factories.newServer == nil {
		return errors.New("application runtime factories are incomplete")
	}
	return nil
}

func openStorage(cfg storage.Config) (storage.KVStore, error) {
	return storage.OpenForStartup(cfg)
}

func openSQL(cfg config.StorageConfig) (*sqlstore.DB, error) {
	return sqlstore.Open(cfg.RuntimeSQL())
}

// openBlob selects the backend from configuration. The filesystem is the
// default, and it needs nothing configured. Validation has already refused an
// incomplete object store selection, so this function reads a decision rather
// than making one.
func openBlob(ctx context.Context, cfg config.FilesConfig) (blob.Store, error) {
	switch cfg.SelectedBackend() {
	case config.BlobBackendObjectStore:
		return openObjectBlob(ctx, cfg)
	default:
		return blob.NewFilesystem(cfg.Path)
	}
}

func openObjectBlob(ctx context.Context, cfg config.FilesConfig) (*blob.ObjectStore, error) {
	return blob.NewObjectStore(ctx, blob.ObjectStoreOptions{
		Bucket:          cfg.ObjectStore.Bucket,
		Region:          cfg.ObjectStore.Region,
		Endpoint:        cfg.ObjectStore.Endpoint,
		Prefix:          cfg.ObjectStore.Prefix,
		AccessKeyID:     cfg.ObjectStore.AccessKeyID,
		SecretAccessKey: cfg.ObjectStore.SecretAccessKey,
	})
}

func serverConfig(cfg *config.Config, auth authRuntime) *server.Config {
	allowedOrigins := splitCommaSeparated(cfg.Security.AllowedOrigins)
	if !cfg.Security.EnableCORS {
		allowedOrigins = nil
	}
	allowCredentials := len(allowedOrigins) > 0 && !containsString(allowedOrigins, "*")
	requestTimeout := cfg.Server.RequestTimeout
	if requestTimeout == 0 {
		requestTimeout = 60 * time.Second
	}
	maxRequestSize := cfg.Server.MaxRequestSize
	if maxRequestSize == 0 {
		maxRequestSize = config.DefaultMaxRequestSize
	}
	return &server.Config{
		Port: cfg.Server.Port, Host: cfg.Server.Host,
		ReadTimeout: cfg.Server.ReadTimeout, WriteTimeout: cfg.Server.WriteTimeout,
		IdleTimeout: cfg.Server.IdleTimeout, RequestTimeout: requestTimeout,
		ShutdownTimeout: cfg.Server.ShutdownTimeout, MaxRequestSize: maxRequestSize,
		MaxFileUploadSize:          cfg.Files.UploadBound(),
		MaxHeaderBytes:             cfg.Server.MaxHeaderBytes,
		AuthMode:                   auth.setting.Effective().Mode,
		AuthModeSource:             auth.setting.Effective().Source,
		AuthModeStore:              auth.store,
		AllowRemoteNoAuth:          cfg.Security.AllowRemoteNoAuth,
		UnauthenticatedScopes:      cfg.Security.UnauthenticatedScopes,
		MetricsMode:                cfg.Telemetry.Metrics,
		EnableRateLimiting:         cfg.Security.EnableRateLimiting,
		RateLimitRequestsPerWindow: int64(cfg.RateLimiting.DefaultRequestsPerMinute),
		RateLimitWindow:            cfg.RateLimiting.WindowSize,
		SCIMRequestsPerMinute:      cfg.Identity.SCIM.RequestLimit(),
		CORS: server.CORSConfig{
			AllowedOrigins:   allowedOrigins,
			AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
			AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-API-Key", "X-Starport-Account-ID"},
			AllowCredentials: allowCredentials, MaxAge: 300,
		},
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func splitCommaSeparated(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

type connectorRegistryAdapter struct{ registry *registry.Registry }

var _ connectors.LeasingRegistry = connectorRegistryAdapter{}

func (a connectorRegistryAdapter) AcquireRuntime() (connectors.RuntimeLease, error) {
	return a.registry.AcquireRuntime()
}

func (a connectorRegistryAdapter) Get(provider string) connectors.Connector {
	connector, _ := a.registry.Get(provider)
	return connector
}

func (a connectorRegistryAdapter) List() []string { return a.registry.ListProviders() }

func (a connectorRegistryAdapter) ResolveMaterial(
	ctx context.Context,
	provider string,
) (credentials.Material, error) {
	return a.registry.ResolveMaterial(ctx, provider)
}
