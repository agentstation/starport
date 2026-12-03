package config

import (
	"path/filepath"
	"strconv"

	catalogconfig "github.com/agentstation/starmap/pkg/catalogs/config"
	"github.com/agentstation/starmap/pkg/productpaths"
	"github.com/agentstation/starmap/pkg/productpaths/policy"
	"github.com/agentstation/starport/internal/catalog/sourcecache"
)

// InferenceCredentialPolicyRole identifies the canonical inference selection policy tree.
const InferenceCredentialPolicyRole = "inference-credential-policy"

// BaselineRole identifies completed catalog baseline exports.
const BaselineRole = pathRoleBaseline

// BaselineRecoveryRole identifies baseline publication journals and writer metadata.
const BaselineRecoveryRole = fileRoleBaselineRecovery

// RuntimeEvidenceRole identifies private runtime identity and retained catalog inputs.
const RuntimeEvidenceRole = fileRoleRuntimeEvidence

// AcquisitionPolicyRole identifies the canonical catalog credential selection policy tree.
const AcquisitionPolicyRole = "credential-policy"

const (
	fileRoleAcquisitionPolicy = AcquisitionPolicyRole
	fileRoleInferencePolicy   = InferenceCredentialPolicyRole
	fileRoleWorkspace         = "workspace"
	fileKindPatterns          = "patterns"

	fileKindRegular         = "file"
	fileRoleSourceCheckout  = "source-checkout"
	fileRoleSourceHTTP      = "source-http"
	fileRoleSourceFile      = "source-file"
	fileRoleLocalToken      = "local-token"
	fileRoleWelcome         = "welcome-stamp"
	fileRoleEndpoint        = "gateway-endpoint"
	fileRoleEndpointLock    = "gateway-endpoint-lock"
	fileRoleRuntimeEvidence = "runtime-evidence"
	fileRoleTLSCertificate  = "tls-certificate"
	fileRoleTLSKey          = "tls-key"
	fileRoleLogs            = "logs"

	// fileRoleOperationJournal names the local save journal in the manifest.
	fileRoleOperationJournal = "config-operation-journal"

	fileKindTree             = "tree"
	fileRoleBaselineRecovery = "baseline-recovery"
	fileAvailable            = "available"
	fileDisabled             = "disabled"
	filePlanned              = "planned"
)

// configurationFile records the policy that the loader used before it read any values.
type configurationFile struct {
	location productpaths.Path
	primary  bool
	access   string
	digest   [32]byte
	loaded   bool
}

// FileManifest describes selected storage without opening databases or reading credentials.
// Access policies state requirements. Only an explicit inspection observes filesystem metadata.
func (c *Config) FileManifest(version string) (productpaths.FileManifest, error) {
	p := c.EffectivePaths()
	report := productpaths.FileManifest{
		SchemaVersion: 1, Product: productpaths.Starport, BuildVersion: version,
		DeploymentID: p.DeploymentID, InstanceID: p.InstanceID,
		RelativePathBase: p.RelativePathBase, RelativePathBaseOrigin: p.RelativePathBaseOrigin,
		Roots: productpaths.Roots{},
	}
	for root, path := range map[productpaths.Root]string{
		productpaths.Config: p.ConfigDir, productpaths.Data: p.DataDir,
		productpaths.State: p.StateDir, productpaths.Cache: p.CacheDir,
	} {
		report.Roots[root] = manifestPath(p, string(root), path)
	}
	add := func(id, path, kind, availability, access, creation, recovery string, selectors ...string) {
		entry := productpaths.FileEntry{
			ID: id, Location: manifestPath(p, id, path), Kind: kind, Availability: availability,
			Creation: creation, Recovery: recovery,
			Policy: productpaths.FilePolicy{
				Selectors: selectors, Applicability: "The selected backend and operation control file creation.", Access: access,
				Retention: "Preserve until the owning storage or recovery procedure permits removal.",
				Removal:   "This report does not authorize deletion or change retention.",
			},
		}
		if kind == fileKindTree {
			entry.Patterns = []string{"**"}
		}
		report.Files = append(report.Files, entry)
	}
	add(pathRoleConfiguration, p.ConfigFile, fileKindRegular, fileDisabled, policy.OwnerOnly,
		"The loader reads the selected primary file.", "Preserve configuration and required secret access.", "STARPORT_CONFIG_FILE", "STARPORT_CONFIG_DIR", "STARPORT_CONFIG_ACCESS")
	for index, input := range c.fileInputs {
		if input.primary {
			report.Files[0].Location = input.location
			report.Files[0].Availability = fileAvailable
			report.Files[0].Policy.Access = input.access
			continue
		}
		add("dotenv-"+strconv.Itoa(index), input.location.Path, fileKindRegular, fileAvailable, input.access,
			"The caller explicitly selects this environment file.", "Preserve required values privately.", "explicit environment file")
		report.Files[len(report.Files)-1].Location = input.location
	}
	badger := selectedAvailability(c.Storage.Mode == storageModeBadger && !c.Storage.Badger.inMemory)
	add(pathRoleBadger, p.BadgerDir, fileKindTree, badger, policy.OwnerOnly,
		"The local KV backend opens this directory.", "Back up durable KV records and accepted catalog generations consistently. Do not share this directory between processes.", badgerPathEnvironment)
	for _, item := range []struct{ id, path, kind, origin, creation string }{
		{"setup-transaction", siblingPath(p.ConfigFile, ".starport-setup"), fileKindTree, pathRoleConfiguration, "Local setup retains its transaction and stable lock."},
		{"setup-config-publications", siblingPath(p.ConfigFile, ".record-publications"), fileKindTree, pathRoleConfiguration, "Local setup publishes configuration through private records."},
		{"setup-storage-guard", siblingPath(p.BadgerDir, ".starport-setup-"+filepath.Base(p.BadgerDir)), fileKindTree, pathRoleBadger, "Local setup and gateway startup coordinate database ownership."},
		{"setup-database-stage", siblingPath(p.BadgerDir, ""), fileKindPatterns, pathRoleBadger, "Local setup stages databases and retains interrupted rollback state."},
	} {
		add(item.id, item.path, item.kind, badger, policy.OwnerOnly, item.creation,
			"Preserve stable locks and pending records. Recovery must verify ownership before removal.", "STARPORT_CONFIG_FILE", badgerPathEnvironment)
		entry := &report.Files[len(report.Files)-1]
		entry.Location = manifestPath(p, item.origin, item.path)
		if item.kind == fileKindPatterns {
			entry.Patterns = []string{".starport-init-*/**"}
		}
	}
	// The local writer keeps its operation journal next to the one file it
	// saves. The manifest mirrors the writer's selection, so a backup
	// captures the receipts that a retry reads.
	journal := siblingPath(p.ConfigFile, localJournalName)
	localSave := !c.SharedManagement() && len(c.fileInputs) == 1
	if localSave {
		journal = siblingPath(c.fileInputs[0].location.Path, localJournalName)
	}
	add(fileRoleOperationJournal, journal, fileKindRegular, selectedAvailability(localSave), policy.OwnerOnly,
		"A local configuration save records its operation receipts next to the file.",
		"Keep the journal with the configuration file. A retry reads it to complete an interrupted save or to return the first receipt.",
		"STARPORT_CONFIG_FILE", managementEnvironment)
	report.Files[len(report.Files)-1].Location = manifestPath(p, pathRoleConfiguration, journal)
	sqlite := selectedAvailability(c.Storage.SQL.Mode == sqlModeSQLite && !c.Storage.Badger.inMemory)
	add(pathRoleSQLite, p.SQLiteFile, fileKindRegular, sqlite, policy.OwnerOnly,
		"The local SQL backend opens this database.", "Use a consistent SQLite backup with the matching KV records and encryption key access.", sqlitePathEnvironment)
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		path := ""
		if p.SQLiteFile != "" {
			path = p.SQLiteFile + suffix
		}
		add(pathRoleSQLite+suffix, path, fileKindRegular, sqlite, policy.OwnerOnly,
			"SQLite creates sidecars when its journal mode requires them.", "Keep database sidecars with the live database. Do not delete them during operation.", sqlitePathEnvironment)
	}
	add(pathRoleFiles, p.FilesDir, fileKindTree, selectedAvailability(c.Files.SelectedBackend() == BlobBackendFilesystem && p.FilesDir != ""), policy.OwnerOnly,
		"The filesystem blob backend stores uploaded bytes.", "Restore file records and bytes together. File retention controls normal removal.", filesPathEnvironment)
	add(fileRoleLocalToken, p.LocalTokenFile, fileKindRegular, selectedAvailability(p.LocalTokenFile != ""), policy.OwnerOnly,
		"Persistent startup creates the local administrator token. Development only reads an existing token.", "Treat this file as an administrator credential.")
	localLock := ""
	if p.LocalTokenFile != "" {
		localLock = p.LocalTokenFile + ".lock"
	}
	add("local-token-lock", localLock, fileKindRegular, selectedAvailability(localLock != "" && !c.Storage.Badger.inMemory), policy.OwnerOnly,
		"Persistent token reads and writes acquire this stable lock.", "Preserve the lock while token operations can run.")
	report.Files[len(report.Files)-1].Location = manifestPath(p, fileRoleLocalToken, localLock)
	add(fileRoleWelcome, p.WelcomeStampFile, fileKindRegular, selectedAvailability(!c.Catalog.StateDirectoryIsScratch()), policy.OwnerOnly,
		"Persistent onboarding records completion.", "Removal repeats the first-use notice.")
	for _, item := range []struct{ id, path, kind, creation, recovery string }{
		{pathRoleBaseline, p.BaselineDir, fileKindTree, "Persistent catalog startup exports the embedded catalog.", "Reproduce from the same binary or preserve the verified export."},
		{fileRoleBaselineRecovery, childPath(p.BaselineDir, ".starmap-baseline"), fileKindTree, "Embedded export records publication and recovery state.", "Keep locks and journals until verified recovery completes."},
		{fileRoleRuntimeEvidence, p.RuntimeDir, fileKindTree, "The connected catalog runtime saves private identity and acquisition evidence.", "Preserve runtime identity, layer evidence, replay floors, migration records, and locks. Accepted generations live in the selected KV backend."},
	} {
		access, err := policy.ForRole(item.id)
		if err != nil {
			return productpaths.FileManifest{}, err
		}
		var selectors []string
		if item.id == fileRoleRuntimeEvidence {
			selectors = []string{stateDirectoryEnvironment}
		}
		add(item.id, item.path, item.kind, selectedAvailability(item.path != ""), access, item.creation, item.recovery, selectors...)
		if item.id == pathRoleBaseline {
			report.Files[len(report.Files)-1].Patterns = []string{"*/manifest.json", "*/catalog.json", ".baseline-*/**"}
		}
	}

	policyDirectory := c.CatalogCredentialPolicyDirectory()
	add(fileRoleAcquisitionPolicy, policyDirectory, fileKindTree, selectedAvailability(policyDirectory != ""), policy.OwnerOnly,
		"Catalog startup records the acquisition policy before it creates catalog state.", "Preserve policy records with the deployment. Resolve conflicts through explicit credential references.", "STARPORT_STATE_ROOT", "STARPORT_INSTANCE_ID")

	inferencePolicyDirectory := c.InferenceCredentialPolicyDirectory()
	add(fileRoleInferencePolicy, inferencePolicyDirectory, fileKindTree, selectedAvailability(inferencePolicyDirectory != ""), policy.OwnerOnly,
		"Gateway startup records inference selection policy before provider activation.", "Preserve accepted policy records. Resolve conflicts with explicit inference references.", "STARPORT_STATE_ROOT", "STARPORT_INSTANCE_ID")
	endpointRecord := c.EndpointRecordFile()
	add(fileRoleEndpoint, endpointRecord, fileKindRegular, selectedAvailability(endpointRecord != ""), policy.OwnerOnly,
		"A running gateway records its bound address and removes the record on close.", "Do not restore this record. The next gateway writes its own record.", "STARPORT_STATE_ROOT")
	endpointLock := c.EndpointLockFile()
	add(fileRoleEndpointLock, endpointLock, fileKindRegular, selectedAvailability(endpointLock != ""), policy.OwnerOnly,
		"A running gateway holds this lock from before storage opens until it removes its record, so one gateway serves the state root.", "Do not restore this lock. The operating system releases it when the gateway exits.", "STARPORT_STATE_ROOT")
	workspaceFiles, err := productpaths.WorkspaceFiles(manifestPath(p, fileRoleWorkspace, c.Catalog.WorkspacePath), "STARPORT_CATALOG_WORKSPACE_PATH")
	if err != nil {
		return productpaths.FileManifest{}, err
	}
	report.Files = append(report.Files, workspaceFiles...)
	if c.Catalog.Source == CatalogSourceFile {
		add(fileRoleSourceFile, c.Catalog.SourceURL, fileKindRegular, fileAvailable, policy.DeploymentControlled,
			"The operator selects a file catalog source.", "Preserve the source catalog and its access policy.", "STARPORT_CATALOG_SOURCE_URL")
	}
	for _, item := range []struct{ id, path, access, selector string }{
		{fileRoleTLSCertificate, c.Security.TLSCertPath, policy.DeploymentControlled, tlsCertificateEnvironment},
		{fileRoleTLSKey, c.Security.TLSKeyPath, policy.OwnerOnly, tlsKeyEnvironment},
	} {
		add(item.id, item.path, fileKindRegular, selectedAvailability(c.Security.EnableTLS && item.path != ""), item.access,
			"The operator supplies TLS material.", "Renew through the deployment certificate procedure.", item.selector)
	}
	add(cacheCAFileRole, c.Cache.CAFile, fileKindRegular, selectedAvailability(c.Cache.Enabled, c.Cache.Backend == "valkey", c.Cache.CAFile != ""), policy.DeploymentControlled,
		"The operator supplies cache trust roots.", "Replace the trust bundle and restart the gateway to apply it.", cacheCAFileEnvironment)
	add(valkeyCAFileRole, c.Storage.Valkey.CAFile, fileKindRegular, selectedAvailability(c.Storage.Distributed(), c.Storage.Valkey.CAFile != ""), policy.DeploymentControlled,
		"The operator supplies durable KV trust roots.", "Replace the trust bundle and restart the gateway to apply it.", valkeyCAFileEnvironment)
	add(fileRoleLogs, c.Logging.FilePath, fileKindRegular, selectedAvailability(c.Logging.Output == logOutputFile, c.Logging.FilePath != ""), policy.OwnerOnly,
		"The gateway appends log lines when STARPORT_LOGGING_OUTPUT is file.", "The gateway does not rotate the file. Rotate or truncate it outside Starport.",
		"STARPORT_LOGGING_FILE_PATH")
	selection, present := c.Catalog.canonicalValues[catalogconfig.AcquisitionSources]
	layout, err := sourcecache.Plan(p.CacheDir, selection, present)
	if err != nil {
		return productpaths.FileManifest{}, err
	}
	for _, source := range []struct {
		role string
		tree sourcecache.Tree
	}{
		{fileRoleSourceHTTP, layout.HTTP},
		{fileRoleSourceCheckout, layout.Checkout},
	} {
		access, err := policy.ForRole(source.role)
		if err != nil {
			return productpaths.FileManifest{}, err
		}
		selected := source.tree.Selected && c.Catalog.SourceStartupPolicy != CatalogStartupRequireAuthority
		add(source.role, source.tree.Path, fileKindTree, selectedAvailability(selected), access,
			"Permitted explicit or scheduled source acquisition creates this cache.", "Rebuild only through permitted source access. Preserve accepted catalog evidence in runtime state.", "STARPORT_CACHE_DIR", "STARPORT_CATALOG_ACQUISITION_SOURCES")
	}
	c.addExternalStorage(&report)
	return report, nil
}

func (c *Config) addExternalStorage(report *productpaths.FileManifest) {
	add := func(id, selection, recovery string) {
		report.External = append(report.External, productpaths.ExternalFiles{
			ID: id, Selection: selection, Recovery: recovery,
			Policy: productpaths.FilePolicy{Access: policy.ExternalSystem,
				Applicability: "Only the explicitly selected service owns these records.",
				Retention:     "The service and record owner control retention.", Removal: "This report does not authorize deletion."},
		})
	}
	if c.Storage.Mode == storageModeValkey {
		add("kv", storageModeValkey, "Preserve durable records and accepted catalog generations. Do not fall back to local Badger on an outage.")
	} else if c.Storage.Badger.inMemory {
		add("kv", selectionProcessMemory, "Development records expire with the process.")
	}
	if c.Storage.SQL.Mode != sqlModeSQLite {
		add("sql", c.Storage.SQL.Mode, "Restore SQL and KV records consistently. Do not fall back to SQLite on an outage.")
	} else if c.Storage.Badger.inMemory {
		add("sql", selectionProcessMemory, "Development records expire with the process.")
	}
	if c.Files.SelectedBackend() == BlobBackendObjectStore {
		add("blobs", BlobBackendObjectStore, "Restore object bytes and file records together. Endpoints and credentials are omitted.")
	}
}

// selectedAvailability enables an entry only when all selection conditions hold.
func selectedAvailability(conditions ...bool) string {
	for _, selected := range conditions {
		if !selected {
			return fileDisabled
		}
	}
	return fileAvailable
}

func childPath(parent string, parts ...string) string {
	if parent == "" {
		return ""
	}
	return filepath.Join(append([]string{parent}, parts...)...)
}

func manifestPath(paths Paths, role, path string) productpaths.Path {
	originRole := role
	switch role {
	case fileRoleAcquisitionPolicy, fileRoleInferencePolicy, fileRoleEndpoint, fileRoleEndpointLock:
		originRole = "state"
	case fileRoleBaselineRecovery:
		originRole = pathRoleBaseline
	case fileRoleRuntimeEvidence:
		originRole = pathRoleRuntime
	case "sqlite-wal", "sqlite-shm", "sqlite-journal":
		originRole = pathRoleSQLite
	}
	selected, ok := paths.Origins[originRole]
	if !ok {
		switch role {
		case pathRoleBaseline, fileRoleBaselineRecovery, fileRoleWelcome:
			selected.Origin = "derived:data"
		case fileRoleSourceHTTP, fileRoleSourceCheckout:
			selected.Origin = "derived:cache"
		default:
			selected.Origin = pathOriginDefault
		}
	}
	selected.Path = path
	return selected
}

func siblingPath(selected, name string) string {
	if selected == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(selected), name)
}
