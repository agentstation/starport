package server

import (
	"context"
	"testing"
	"time"

	"github.com/agentstation/starmap"
	"github.com/agentstation/starmap/pkg/catalogs"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/authmode"
	"github.com/agentstation/starport/internal/blob"
	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/console"
	"github.com/agentstation/starport/internal/credentials"
	"github.com/agentstation/starport/internal/files"
	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/jobs"
	"github.com/agentstation/starport/internal/limits/jobslots"
	"github.com/agentstation/starport/internal/limits/storedbytes"
	"github.com/agentstation/starport/internal/presets"
	"github.com/agentstation/starport/internal/providers"
	"github.com/agentstation/starport/internal/providers/connectors"
	"github.com/agentstation/starport/internal/providers/keyring"
	providerstate "github.com/agentstation/starport/internal/providers/state"
	"github.com/agentstation/starport/internal/providers/statuspage"
	"github.com/agentstation/starport/internal/proxy"
	"github.com/agentstation/starport/internal/ratelimit"
	"github.com/agentstation/starport/internal/registry"
	"github.com/agentstation/starport/internal/router"
	"github.com/agentstation/starport/internal/server/controllers"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/agentstation/starport/internal/telemetry"
)

type testServerConfig struct {
	runtimeRegistry    *registry.Registry
	cacheManager       proxy.CacheManager
	cacheConfig        *proxy.CacheConfig
	store              storage.KVStore
	masterKey          []byte
	providerOperations controllers.ProviderOperations
	blobs              blob.Store
	// routableCatalog gives the registry the catalog generation a running
	// gateway holds. Without it the registry carries no snapshot, and a route
	// test cannot separate a model name no catalog holds from a gateway that
	// has not read a catalog yet.
	routableCatalog bool
	// catalogOperations answers the catalog read routes and the admin catalog
	// surface. A test that reads them supplies its own.
	catalogOperations controllers.CatalogOperations
	// configurationOperations answers the configuration admin surface.
	configurationOperations controllers.ConfigurationOperations
	// console serves the console pages and the documentation site.
	console console.PageServer
	// directory turns on identity and SCIM provisioning.
	directory *testDirectory
}

// testDirectory turns on the people plane and SCIM provisioning in the test
// server.
type testDirectory struct {
	roles identity.RoleMapping
	// opened receives the identity repositories and the audit trail the
	// server uses.
	opened func(identity.Repositories, *audit.Repository)
}

// testSCIMBaseURL is the SCIM base the test server reports.
const testSCIMBaseURL = "https://gateway.example.com/scim/v2"

func withTestDirectory(directory testDirectory) testServerOption {
	return func(config *testServerConfig) { config.directory = &directory }
}

type testRegistryAdapter struct{ registry *registry.Registry }

func (a testRegistryAdapter) Get(provider string) connectors.Connector {
	connector, _ := a.registry.Get(provider)
	return connector
}

func (a testRegistryAdapter) List() []string { return a.registry.ListProviders() }

func (a testRegistryAdapter) ResolveMaterial(
	context.Context,
	string,
) (credentials.Material, error) {
	return credentials.NewMaterial(
		catalogs.ProviderCredentialProfile{ID: "none", Primitive: catalogs.ProviderAuthenticationNone},
		nil,
		credentials.MaterialMetadata{Version: "test"},
	), nil
}

type leasedTestRegistryAdapter struct{ testRegistryAdapter }

func (a leasedTestRegistryAdapter) AcquireRuntime() (connectors.RuntimeLease, error) {
	return a.registry.AcquireRuntime()
}

type testServerOption func(*testServerConfig)

func withTestStore(store storage.KVStore) testServerOption {
	return func(config *testServerConfig) { config.store = store }
}

func withTestProviderOperations(operations controllers.ProviderOperations) testServerOption {
	return func(config *testServerConfig) { config.providerOperations = operations }
}

// withTestBlobStore replaces the byte store the file service writes to. A test
// that needs a failing store, or one it can inspect, supplies its own.
func withTestBlobStore(store blob.Store) testServerOption {
	return func(config *testServerConfig) { config.blobs = store }
}

// withRoutableCatalog composes the registry against a real catalog generation.
// A test that asserts what the gateway answers for one model name needs it,
// because the answer differs when no generation is loaded.
func withRoutableCatalog() testServerOption {
	return func(config *testServerConfig) { config.routableCatalog = true }
}

// withTestCatalogOperations replaces the catalog surface the routes read. A
// test that asserts what a reader receives, and what an operator receives,
// needs both answers under its own control.
func withTestCatalogOperations(operations controllers.CatalogOperations) testServerOption {
	return func(config *testServerConfig) { config.catalogOperations = operations }
}

// withTestConfigurationOperations supplies the configuration admin surface.
func withTestConfigurationOperations(operations controllers.ConfigurationOperations) testServerOption {
	return func(config *testServerConfig) { config.configurationOperations = operations }
}

// withTestConsole serves console pages and the documentation site from the
// given handler, so a route test needs no frontend build.
func withTestConsole(pages console.PageServer) testServerOption {
	return func(config *testServerConfig) { config.console = pages }
}

type staticTestProviderOperations struct{}

func (staticTestProviderOperations) ProviderStates() providerstate.Snapshot {
	return providerstate.Snapshot{}
}

func (staticTestProviderOperations) RefreshProviders(context.Context) (providers.ReconcileReport, error) {
	return providers.ReconcileReport{}, nil
}

func (staticTestProviderOperations) ProviderIncidentLog(context.Context, catalogs.ProviderID) (statuspage.History, bool) {
	return statuspage.History{}, false
}

func (staticTestProviderOperations) ProviderIncidentTransitions(context.Context, catalogs.ProviderID) ([]providerstate.IncidentTransition, error) {
	return nil, nil
}

// newTestServer is the explicit server test composition root.
func newTestServer(tb testing.TB, config *Config, options ...testServerOption) *Server {
	tb.Helper()
	testConfig := testServerConfig{
		store:              storage.NewMockStore(),
		masterKey:          make([]byte, 32),
		providerOperations: staticTestProviderOperations{},
	}
	for _, option := range options {
		option(&testConfig)
	}

	accounts, err := account.Open(testConfig.store)
	if err != nil {
		tb.Fatal(err)
	}
	// Production composition ensures the canonical account before the first key
	// is read, so a test server that skipped it would not be the real gateway.
	if _, err := accounts.EnsureDefault(context.Background()); err != nil {
		tb.Fatal(err)
	}

	apiKeys, err := apikey.Open(testConfig.store)
	if err != nil {
		tb.Fatal(err)
	}
	credentialsRepository, err := credentials.Open(testConfig.store)
	if err != nil {
		tb.Fatal(err)
	}
	var client *starmap.Client
	var catalog *catalogs.Catalog
	if testConfig.runtimeRegistry != nil {
		catalog = testConfig.runtimeRegistry.Catalog().Current().Catalog()
	} else {
		client, err = starmap.NewContext(context.Background())
		if err != nil {
			tb.Fatal(err)
		}
		catalog = client.CurrentCatalogState().Catalog
	}
	validator, err := keyring.NewCatalogCredentialValidator(func(providerID catalogs.ProviderID) (catalogs.Provider, bool) {
		provider, lookupErr := catalog.Provider(providerID)
		return provider, lookupErr == nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	providerKeys, err := keyring.NewProviderKeys(credentialsRepository, testConfig.masterKey, validator)
	if err != nil {
		tb.Fatal(err)
	}
	rateLimits, err := ratelimit.Open(testConfig.store, nil)
	if err != nil {
		tb.Fatal(err)
	}

	reg := testConfig.runtimeRegistry
	if reg == nil {
		reg = registry.NewEmpty()
		if testConfig.routableCatalog {
			plane, planeErr := runtimecatalog.Open(client)
			if planeErr != nil {
				tb.Fatal(planeErr)
			}
			reg = registry.NewEmptyWithCatalog(plane)
		}
		mockConfig := connectors.ProviderConfig{BaseURL: "http://mock"}
		if err := reg.Register("mock", connectors.NewMockConnector(mockConfig)); err != nil {
			tb.Fatal(err)
		}
	}
	var routerRegistry connectors.Registry = testRegistryAdapter{registry: reg}
	if testConfig.runtimeRegistry != nil {
		routerRegistry = leasedTestRegistryAdapter{testRegistryAdapter{registry: reg}}
	}
	modelRouter := router.New(routerRegistry, router.WithCatalog(reg.Catalog()))
	presetRepository, err := presets.Open(testConfig.store)
	if err != nil {
		tb.Fatal(err)
	}
	if testConfig.blobs == nil {
		byteStore, blobErr := blob.NewFilesystem(tb.TempDir())
		if blobErr != nil {
			tb.Fatal(blobErr)
		}
		testConfig.blobs = byteStore
	}
	fileRecords, err := files.OpenRepository(testConfig.store)
	if err != nil {
		tb.Fatal(err)
	}
	// The meter is part of production composition, so a route test that skipped
	// it would exercise an upload path no deployment runs.
	storedBytes, err := storedbytes.NewStorageMeter(testConfig.store)
	if err != nil {
		tb.Fatal(err)
	}
	fileService, err := files.NewService(fileRecords, testConfig.blobs, files.WithMeter(storedBytes))
	if err != nil {
		tb.Fatal(err)
	}
	// The job store is part of production composition too. A route test that
	// omitted it would read the unconfigured answer on every video path and
	// prove nothing about the surface.
	jobRecords, err := jobs.OpenRepository(testConfig.store)
	if err != nil {
		tb.Fatal(err)
	}
	// The byte store is production composition too: without it a finished job
	// stores no asset, and the content route would answer the same way for a
	// gateway that never fetched one.
	// The outstanding job meter is production composition as well. Without it
	// every submission is admitted, and the refusal this surface publishes
	// would be untestable through the router.
	outstandingJobs, err := jobslots.Open(testConfig.store)
	if err != nil {
		tb.Fatal(err)
	}
	jobService, err := jobs.NewService(jobRecords,
		jobs.WithAssetStore(testConfig.blobs),
		jobs.WithRetention(jobs.DefaultAssetRetention),
		jobs.WithJobMeter(outstandingJobs))
	if err != nil {
		tb.Fatal(err)
	}
	// The batch store is production composition for the same reason the job
	// store is: without it every batch path reads the unconfigured answer.
	batchRecords, err := jobs.OpenBatchRepository(testConfig.store)
	if err != nil {
		tb.Fatal(err)
	}
	batchService, err := jobs.NewBatchService(batchRecords,
		jobs.WithBatchJobMeter(outstandingJobs))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := batchService.Close(ctx); err != nil {
			tb.Errorf("drain test batch workers: %v", err)
		}
	})

	// Match production composition: preset references resolve before routing.
	var proxyOptions []proxy.Option
	if testConfig.cacheManager != nil {
		cacheConfig := testConfig.cacheConfig
		if cacheConfig == nil {
			cacheConfig = &proxy.CacheConfig{EnableModelCache: true, EnableProviderCache: true}
		}
		proxyOptions = append(proxyOptions, proxy.WithCache(testConfig.cacheManager, cacheConfig))
	}
	service := proxy.NewPresetResolver(presetRepository).Wrap(proxy.New(reg, modelRouter, proxyOptions...))

	// Production always composes an authentication-mode store, and whether one
	// exists changes what the switch answers, so the test server composes one
	// too. A test that wants the storage-less answer clears it explicitly.
	if config.AuthModeStore == nil {
		modes, storeErr := authmode.Open(testConfig.store)
		if storeErr != nil {
			tb.Fatal(storeErr)
		}
		config.AuthModeStore = modes
	}

	// Production composition migrates the relational store before any
	// repository rides it, so the test server does the same on an in-memory
	// database.
	sqlDB, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypeSQLite})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = sqlDB.Close() })
	if err := sqlDB.Migrate(context.Background()); err != nil {
		tb.Fatal(err)
	}
	templates, err := account.OpenTemplates(sqlDB)
	if err != nil {
		tb.Fatal(err)
	}

	var people identity.Repositories
	var directory *identity.Directory
	var trail controllers.AuditTrail
	if spec := testConfig.directory; spec != nil {
		if people, err = identity.Open(sqlDB); err != nil {
			tb.Fatal(err)
		}
		if directory, err = identity.NewDirectory(people, spec.roles); err != nil {
			tb.Fatal(err)
		}
		repository, err := audit.Open(sqlDB, 0)
		if err != nil {
			tb.Fatal(err)
		}
		trail = repository
		if spec.opened != nil {
			spec.opened(people, repository)
		}
	}

	result, err := New(config, Dependencies{
		Identity: people, Directory: directory, SCIMBaseURL: testSCIMBaseURL, Audit: trail,
		Service: service, APIKeys: apiKeys, Accounts: accounts,
		ProviderKeys: providerKeys, RateLimits: rateLimits,
		ProviderOperations: testConfig.providerOperations, Presets: presetRepository,
		Catalog:           testConfig.catalogOperations,
		Configuration:     testConfig.configurationOperations,
		Console:           testConfig.console,
		DiscoveryRegistry: reg,
		Templates:         templates,
		Files:             fileService, Jobs: jobService, Batches: batchService,
		// Production composes the metric surface for every mode but "off",
		// so a route test that skipped it would serve a routing table no
		// deployment runs.
		Telemetry: telemetry.NewMetrics(),
	})
	if err != nil {
		tb.Fatal(err)
	}
	return result
}
