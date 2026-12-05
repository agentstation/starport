package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	urfavecli "github.com/urfave/cli/v3"

	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/app"
	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	starportcli "github.com/agentstation/starport/internal/cli"
	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/console"
	"github.com/agentstation/starport/internal/diagnosis"
	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/setup"
	"github.com/agentstation/starport/internal/storage"
	"github.com/agentstation/starport/internal/upgrade"
)

// Build-time variables injected through linker flags.
var (
	version   = "dev"
	buildTime = "unknown"
	gitCommit = "unknown"
	gitBranch = "unknown"
	goVersion = "unknown"
)

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runContext(
		ctx,
		args,
		stdin,
		stdout,
		stderr,
		runServer,
		startDevelopment,
		runInitializer,
	)
}

func runContext(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	server starportcli.ServerRunner,
	development starportcli.DevelopmentStarter,
	initializer starportcli.Initializer,
) int {
	err := starportcli.Run(ctx, args, starportcli.Dependencies{
		Stdin: stdin, Stdout: stdout, Stderr: stderr,
		Build: buildInformation(), RunServer: server,
		StartDevelopment: development, Initialize: initializer,
		ExtraCommands: processCommands(),
		Docs:          console.DocsFS,
		LoadConfig: func(loadCtx context.Context) (*config.Config, error) {
			return config.LoadWithDefaults(loadCtx)
		},
		ResolvePaths:                  config.ConfiguredPaths,
		Diagnose:                      diagnosis.Run,
		MigrateRuntime:                app.MigrateRuntime,
		InspectSchedulerIdentity:      app.InspectSchedulerIdentity,
		InitializeFleet:               app.InitializeFleet,
		InitializeSharedConfiguration: app.InitializeSharedConfiguration,
		MigrateConfiguration:          app.MigrateConfiguration,
		ApplyConfiguration:            app.ApplyConfiguration,
		EffectiveConfiguration:        app.EffectiveConfiguration,
		CloseBackupBoundary:           app.CloseBackupBoundary,
		CaptureBackup:                 app.CaptureBackup,
		VerifyBackup:                  app.VerifyBackup,
		PrepareBackup:                 app.PrepareBackup,
		InspectImportedBackup:         app.InspectImportedBackup,
		ApplyImportedHistory:          app.ApplyImportedHistory,
		WriteImportedHistory:          app.WriteImportedHistory,
		PublishBackupFiles:            app.PublishBackupFiles,
		ActivateRecovery:              app.ActivateRecovery,
		InspectRecoveryActivation:     app.InspectRecoveryActivation,
		VerifyAudit:                   app.VerifyAudit,
		InspectUpgrade: func(ctx context.Context, cfg *config.Config, request starportcli.UpgradeRequest) (upgrade.Plan, error) {
			return app.InspectUpgrade(ctx, cfg, app.UpgradeRequest(request))
		},
		RunUpgrade: func(ctx context.Context, cfg *config.Config, request starportcli.UpgradeRequest) (upgrade.Result, error) {
			return app.RunUpgrade(ctx, cfg, app.UpgradeRequest(request))
		},
		RollbackUpgrade: func(ctx context.Context, cfg *config.Config, request starportcli.UpgradeRequest) (upgrade.Result, error) {
			return app.RollbackUpgrade(ctx, cfg, app.UpgradeRequest(request))
		},
		FinishUpgrade: func(ctx context.Context, cfg *config.Config, request starportcli.UpgradeRequest) (upgrade.FinishResult, error) {
			return app.FinishUpgrade(ctx, cfg, app.UpgradeRequest(request))
		},
		PreparePopulatedRecovery: func(ctx context.Context, cfg *config.Config, request starportcli.PopulatedRecoveryRequest) (starportcli.PopulatedRecoveryPreparation, error) {
			result, err := app.PreparePopulatedRecovery(ctx, cfg, app.PopulatedRecoveryRequest(request))
			return starportcli.PopulatedRecoveryPreparation(result), err
		},
		ActivatePopulatedRecovery: func(ctx context.Context, cfg *config.Config, request starportcli.PopulatedRecoveryRequest) (recovery.ActivationResult, error) {
			return app.ActivatePopulatedRecovery(ctx, cfg, app.PopulatedRecoveryRequest(request))
		},
		InspectPopulatedRecovery: func(ctx context.Context, cfg *config.Config, request starportcli.PopulatedRecoveryRequest) (recovery.ActivationResult, error) {
			return app.InspectPopulatedRecovery(ctx, cfg, app.PopulatedRecoveryRequest(request))
		},
		PromoteCatalogBaseline: func(
			ctx context.Context,
			cfg *config.Config,
			request runtimecatalog.PromotionRequest,
			wait time.Duration,
			recorded starportcli.PromotionRecorded,
		) (runtimecatalog.PromotionReceipt, error) {
			return app.PromoteCatalogBaseline(ctx, cfg, request, wait, app.PromotionRecorded(recorded))
		},
		CatalogBaselineStatus: func(ctx context.Context, cfg *config.Config) (runtimecatalog.BaselineReport, error) {
			return app.CatalogBaselineStatus(ctx, cfg)
		},
	})
	if err == nil {
		return 0
	}
	_, _ = fmt.Fprintln(stderr, err)
	return starportcli.ExitCode(err)
}

// processCommands names the commands that this process boundary owns.
// The agent surface binds to the build. Its embedded skill and catalog generation ship inside this binary.
func processCommands() []*urfavecli.Command {
	return []*urfavecli.Command{
		newModelsCommand(loadRoutableModels),
		newAgentCommand(),
	}
}

// errFirstRunRoot refuses auth bootstrap --name on a root that dev or serve
// initializes itself. A key in that store without the setup transaction would
// leave a partial root that the first run refuses.
var errFirstRunRoot = errors.New(`the first run of "starport dev" or "starport serve" initializes this local root; ` +
	`"starport auth bootstrap --name" is for configured shared storage`)

// runInitializer composes auth bootstrap: the first key in configured
// storage, or the recovery of an interrupted local setup.
func runInitializer(ctx context.Context, options starportcli.InitOptions) (starportcli.InitResult, error) {
	if options.Recover {
		return recoverLocalSetup(ctx)
	}
	return initializeConfiguredStorage(ctx, options)
}

// recoverLocalSetup retries the interrupted setup of the local root under the
// name that the first run of dev or serve uses.
func recoverLocalSetup(ctx context.Context) (starportcli.InitResult, error) {
	paths, err := config.PlatformPaths()
	if err != nil {
		return starportcli.InitResult{}, fmt.Errorf("resolve setup paths: %w", err)
	}
	service := setup.New(paths)
	result, err := service.Recover(ctx, setup.Request{APIKeyName: setup.DefaultAPIKeyName})
	return localInitResult(service, result), err
}

// localInitResult carries a local setup result to the credential writer with
// the rollback that undoes it. A result without a credential carries nothing.
func localInitResult(service *setup.Service, result setup.Result) starportcli.InitResult {
	if result.APIKey == "" {
		return starportcli.InitResult{}
	}
	return starportcli.InitResult{
		APIKeyName: result.APIKeyName,
		ConfigFile: result.ConfigFile, DataDir: result.DataDir, APIKey: result.APIKey,
		Rollback: func(rollbackCtx context.Context) error {
			return service.Rollback(rollbackCtx, result)
		},
	}
}

// configOverrides translates command line decisions into configuration
// overrides. The translation happens once, here, so both commands reach the
// loader through the same path and meet the same validation.
func configOverrides(options starportcli.GatewayOptions) []config.Override {
	var overrides []config.Override
	if options.DisableAuth {
		overrides = append(overrides, config.DisableAuthentication())
	}
	if options.AllowRemoteNoAuth {
		overrides = append(overrides, config.AllowRemoteWithoutAuthentication())
	}
	return overrides
}

func initializeConfiguredStorage(
	ctx context.Context,
	options starportcli.InitOptions,
) (starportcli.InitResult, error) {
	cfg, err := config.LoadWithDefaults(ctx)
	if err != nil {
		return starportcli.InitResult{}, fmt.Errorf("load configured storage: %w", err)
	}
	if err := cfg.CheckLegacyPaths(ctx); err != nil {
		return starportcli.InitResult{}, err
	}
	paths, err := config.PlatformPaths()
	if err != nil {
		return starportcli.InitResult{}, fmt.Errorf("resolve setup paths: %w", err)
	}
	if setup.FirstRun(cfg, paths) {
		return starportcli.InitResult{}, errFirstRunRoot
	}
	storageConfig := cfg.RuntimeStorage()
	if storageConfig.Type == storage.StorageTypeBadger {
		storageConfig.Badger.SyncWrites = true
	}
	store, err := storage.Open(storageConfig)
	if err != nil {
		return starportcli.InitResult{}, fmt.Errorf("open configured storage: %w", err)
	}
	issued, issueErr := setup.InitializeAPIKey(ctx, store, options.APIKeyName)
	closeErr := store.Close()
	result := configuredInitResult(storageConfig, options.APIKeyName, issued)
	if issueErr != nil {
		return result, errors.Join(issueErr, closeErr)
	}
	if closeErr != nil {
		return result, fmt.Errorf("close configured storage: %w", closeErr)
	}
	return result, nil
}

func configuredInitResult(
	storageConfig storage.Config,
	apiKeyName string,
	issued apikey.IssueResult,
) starportcli.InitResult {
	if issued.Secret == "" {
		return starportcli.InitResult{}
	}
	return starportcli.InitResult{
		APIKeyName: apiKeyName,
		APIKey:     issued.Secret,
		Rollback: func(rollbackCtx context.Context) error {
			return rollbackConfiguredAPIKey(rollbackCtx, storageConfig, issued.APIKey.ID)
		},
	}
}

// configuredRollbackTimeout bounds the release of an unseen key in configured
// storage, which can be a remote database.
const configuredRollbackTimeout = 5 * time.Second

func rollbackConfiguredAPIKey(
	ctx context.Context,
	storageConfig storage.Config,
	apiKeyID string,
) error {
	store, err := storage.Open(storageConfig)
	if err != nil {
		return fmt.Errorf("open configured storage for rollback: %w", err)
	}
	// A remote store can stop answering, so the release has a bound.
	releaseCtx, cancel := context.WithTimeout(ctx, configuredRollbackTimeout)
	releaseErr := setup.ReleaseAPIKey(releaseCtx, store, apiKeyID)
	cancel()
	closeErr := store.Close()
	if releaseErr != nil {
		return errors.Join(releaseErr, closeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close configured storage after rollback: %w", closeErr)
	}
	return nil
}

func buildInformation() starportcli.BuildInfo {
	builtWith := goVersion
	if builtWith == "unknown" {
		builtWith = runtime.Version()
	}
	return starportcli.BuildInfo{
		Version: version, BuildTime: buildTime,
		GitCommit: gitCommit, GitBranch: gitBranch,
		GoVersion: builtWith, OS: runtime.GOOS, Arch: runtime.GOARCH,
	}
}
