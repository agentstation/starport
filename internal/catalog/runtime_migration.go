package catalog

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"strings"

	catalogconfig "github.com/agentstation/starmap/pkg/catalogs/config"
	"github.com/agentstation/starmap/runtime"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
)

// RuntimeMigration selects a stopped runtime directory and its replacement.
// It does not move the gateway databases, catalog store, or authoring workspace.
type RuntimeMigration struct {
	recoveryDB      *sqlstore.DB
	OperationID     string
	SourceDirectory string
	TargetDirectory string
	JournalRoot     string
	SourceIdentity  string
	StoreSelection  string
}

// WithRecoveryWitness selects the independent witness for a shared catalog directory move.
func (m RuntimeMigration) WithRecoveryWitness(db *sqlstore.DB) RuntimeMigration {
	m.recoveryDB = db
	return m
}

// RuntimeMigrationResult reports the durable phase of a runtime directory move.
type RuntimeMigrationResult struct {
	Phase                string `json:"phase"`
	HostJournalDirectory string `json:"host_journal_directory"`
	JournalDirectory     string `json:"journal_directory"`
	TargetDirectory      string `json:"target_directory"`
	SchedulerIdentity    string `json:"scheduler_identity"`
	FileCount            int    `json:"file_count,omitempty"`
	IdentityVerified     *bool  `json:"identity_verified,omitempty"`
}

func (m RuntimeMigration) request(settings Settings) runtime.DirectoryMigrationRequest {
	return runtime.DirectoryMigrationRequest{OperationID: m.OperationID, SourceDirectory: m.SourceDirectory, TargetDirectory: m.TargetDirectory, JournalRoot: m.JournalRoot, SourceIdentity: m.SourceIdentity, Owner: settings.directoryOwner()}
}

// InspectUpgradeSource checks that the original runtime records the selected owner.
func (s Settings) InspectUpgradeSource(ctx context.Context) error {
	status, err := runtime.InspectDirectoryOwnerRecord(ctx, s.StateDirectory, s.directoryOwner(), s.Values[catalogconfig.SchedulerIdentity])
	if err != nil {
		return err
	}
	if status != runtime.OwnerRecordMatches {
		return fmt.Errorf("catalog runtime ownership is %s at %q. Verify the original identity before migrating the runtime", status, s.StateDirectory)
	}
	return nil
}

// RetainedSchedulerIdentity reports the scheduler identity that the selected
// runtime directory retains. A runtime migration names this identity.
type RetainedSchedulerIdentity struct {
	// Status is retained, absent, conflict, unavailable, or unverified.
	Status string `json:"status"`
	// Identity is the value for the migration --identity flag when Status is retained.
	Identity string `json:"identity,omitempty"`
	// Origin is configured or instance_seed when Status is retained.
	Origin string `json:"origin,omitempty"`
}

// InspectRetainedSchedulerIdentity reads the runtime owner record and the
// instance seed. It creates no file, takes no lock, and accepts an active runtime.
func (s Settings) InspectRetainedSchedulerIdentity(ctx context.Context) (RetainedSchedulerIdentity, error) {
	retained, err := runtime.InspectRetainedSchedulerIdentity(ctx, s.StateDirectory, s.directoryOwner(), s.Values[catalogconfig.SchedulerIdentity])
	report := RetainedSchedulerIdentity{Status: string(retained.Status), Identity: retained.Identity, Origin: string(retained.Origin)}
	if retained.Status == runtime.OwnerRecordMatches {
		report.Status = "retained"
	}
	return report, err
}

// ReadUpgradeSourceIdentity reads the identity of an owned, stopped runtime offline.
func (s Settings) ReadUpgradeSourceIdentity(ctx context.Context, store storage.KVStore) (string, error) {
	if err := s.InspectUpgradeSource(ctx); err != nil {
		return "", err
	}
	if identity := s.Values[catalogconfig.SchedulerIdentity]; identity != "" {
		return identity, nil
	}
	connected, err := openRuntime(ctx, store, s.offlineMigrationSettings(), runtimeCollectors{})
	if err != nil {
		return "", err
	}
	identity := connected.Status().InstanceIdentity
	return identity, connected.Close(ctx)
}

func (s Settings) offlineMigrationSettings() Settings {
	s.Values = maps.Clone(s.Values)
	if s.Values == nil {
		s.Values = make(map[string]string)
	}
	s.Values[catalogconfig.NetworkMode] = "offline"
	s.AcquisitionEnabled = false
	s.SourcePollInterval = 0
	return s
}

// Prepare inventories source files without creating the target directory.
func (m RuntimeMigration) Prepare(ctx context.Context, store storage.KVStore, settings Settings) (RuntimeMigrationResult, error) {
	result, err := runtime.PrepareDirectoryMigration(ctx, m.request(settings))
	if err == nil {
		err = m.bindStore(ctx, store, settings)
	}
	return RuntimeMigrationResult{HostJournalDirectory: m.hostJournalDirectory(settings), Phase: result.Phase, JournalDirectory: result.JournalDirectory, TargetDirectory: m.TargetDirectory, SchedulerIdentity: m.SourceIdentity, FileCount: result.FileCount, IdentityVerified: &result.IdentityVerified}, err
}

// Stage copies and verifies private staging files without publishing the target.
func (m RuntimeMigration) Stage(ctx context.Context, store storage.KVStore, settings Settings) (RuntimeMigrationResult, error) {
	if err := m.verifyStore(ctx, store, settings); err != nil {
		return RuntimeMigrationResult{}, err
	}
	result, err := runtime.StageDirectoryMigration(ctx, m.request(settings))
	return RuntimeMigrationResult{HostJournalDirectory: m.hostJournalDirectory(settings), Phase: result.Phase, JournalDirectory: result.JournalDirectory, TargetDirectory: m.TargetDirectory, SchedulerIdentity: m.SourceIdentity, FileCount: result.FileCount, IdentityVerified: &result.IdentityVerified}, err
}

// Publish installs the verified target and retires the source runtime.
func (m RuntimeMigration) Publish(ctx context.Context, store storage.KVStore, settings Settings) (RuntimeMigrationResult, error) {
	if err := m.verifyStore(ctx, store, settings); err != nil {
		return RuntimeMigrationResult{}, err
	}
	result, err := runtime.PublishDirectoryMigration(ctx, m.request(settings))
	return m.migrationPublication(settings, result), err
}

// OpenReplacement verifies migration evidence before opening the selected runtime.
// The caller must retain the original catalog KV store and persist the target settings.
// Completion remains explicit after the host verifies that saved configuration.
func (m RuntimeMigration) OpenReplacement(ctx context.Context, store storage.KVStore, settings Settings) (*Runtime, error) {
	parsed, err := catalogconfig.Parse(settings.catalogValues())
	if err != nil {
		return nil, err
	}
	if parsed.StateDirectory != m.TargetDirectory || parsed.SchedulerIdentity != m.SourceIdentity {
		return nil, fmt.Errorf("runtime migration requires the target directory and retained scheduler identity")
	}
	request := m.request(settings)
	if err := runtime.VerifyDirectoryMigrationPublication(ctx, request); err != nil {
		return nil, err
	}
	if err := m.verifyStore(ctx, store, settings); err != nil {
		return nil, err
	}
	settings = settings.offlineMigrationSettings()
	fleet, err := openRecoveryFleet(ctx, store, m.recoveryDB, settings.DeploymentID)
	if err != nil {
		return nil, err
	}
	return openRuntimeWithMigration(ctx, store, settings, runtimeCollectors{fleet: fleet}, &request)
}

// Complete records completion for an active replacement after saved selection checks.
func (m RuntimeMigration) Complete(ctx context.Context, connected *Runtime, settings Settings) (RuntimeMigrationResult, error) {
	if connected == nil || connected.runtime == nil {
		return RuntimeMigrationResult{}, fmt.Errorf("runtime migration requires an active replacement")
	}
	if err := m.verifyStore(ctx, connected.accepted.store, settings); err != nil {
		return RuntimeMigrationResult{}, err
	}
	result, err := connected.runtime.CompleteDirectoryMigration(ctx, m.request(settings))
	return m.migrationPublication(settings, result), err
}

func (m RuntimeMigration) migrationPublication(settings Settings, result runtime.DirectoryMigrationPublication) RuntimeMigrationResult {
	return RuntimeMigrationResult{HostJournalDirectory: m.hostJournalDirectory(settings), Phase: result.Phase, JournalDirectory: result.JournalDirectory, TargetDirectory: result.TargetDirectory, SchedulerIdentity: result.SchedulerIdentity}
}

func (m RuntimeMigration) hostJournalDirectory(settings Settings) string {
	return filepath.Join(m.JournalRoot, "starport-runtime", strings.TrimPrefix(m.storeReceiptKey(settings), "catalog_migration:v1:"))
}
