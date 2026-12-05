package upgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/blob"
	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
)

// V12PathID is the path from a v1.2.1 shared deployment.
const V12PathID = "v1.2"

// The store names of a planned write, and the evidence name of the converted
// bundle digest.
const (
	storeSQL                = "sql"
	storeValkey             = "valkey"
	storeObjects            = "objects"
	evidenceConvertedDigest = "converted_digest"
)

// The steps of the v1.2 path, in order. The names are stable across releases.
const (
	stepFence          = "fence"
	stepSQLSchema      = "sql-schema"
	stepClosedBoundary = "closed-boundary"
	stepCaptureSource  = "capture-source"
	stepConvert        = "convert"
	stepInstallKV      = "install-kv"
	stepInstallFiles   = "install-files"
	stepProof          = "proof"
	stepApprove        = "approve"
)

// Journal files and bindings of the v1.2 path. Each large value is a file in
// the operation directory, and a binding holds its digest. A bundle
// directory without its binding is incomplete, and the step writes it again.
const (
	fenceKeyspaceFile  = "fence-keyspace.json"
	layoutManifestFile = "layout-manifest.json"
	capturedKeysFile   = "captured-keys.json"
	teamRowsFile       = "team-rows.json"
	teamRowsBeforeFile = "team-rows-before.json"
	sourceObjectsTar   = "source-objects.tar"
	sourceObjectsDir   = "source-objects"
	sourceBundleDir    = "source-bundle"
	convertedBundleDir = "converted-bundle"
	proofBundleDir     = "proof-bundle"

	bindFenceKeyspace  = "fence-keyspace"
	bindLayoutManifest = "layout-manifest"
	bindSource         = "source"
	bindConversionTime = "conversion-time"
	bindConverted      = "converted"
	bindProof          = "proof"
	bindTeamRowsBefore = "team-rows-before"

	// bundleKVFile is the KV image path inside a recovery bundle.
	bundleKVFile = "kv/kv.db"
	// maxJournalFileBytes bounds each journal file that a step reads back.
	maxJournalFileBytes = 256 << 20
	// authorityKey is the namespaced KV record that the approve step writes.
	// The install and proof compares ignore it, and the rollback deletes it.
	authorityKey = "recovery:authority:v1"
)

func init() { registered = append(registered, newV12Path) }

// v12Path holds the stores of one v1.2 upgrade.
type v12Path struct {
	stores Stores
}

// newV12Path returns the v1.2 path over the stores.
//
// It accepts the v1.2.1 stores and the stores that a rollback of this path
// leaves: the full schema and the closed epoch-1 witness. The first step,
// fence, changes no fingerprint field.
func newV12Path(stores Stores) Path {
	p := &v12Path{stores: stores}
	step := func(name string, inspect func(context.Context, *Operation) (Inspection, error), apply func(context.Context, *Operation) (map[string]string, error), verify func(context.Context, *Operation, map[string]string) error) Step {
		return Step{Name: name, Inspect: inspect, Apply: apply, Verify: verify}
	}
	return Path{
		ID: V12PathID,
		Sources: []Fingerprint{
			{Migrations: sqlstore.UpgradeV12Migrations(), Recovery: RecoveryAbsent},
			{Migrations: sqlstore.UpgradeRolledBackMigrations(), Recovery: RecoveryClosedInitial},
		},
		Steps: []Step{
			step(stepFence, p.inspectFence, p.applyFence, requireEvidence),
			step(stepSQLSchema, p.inspectSchema, p.applySchema, p.verifySchema),
			step(stepClosedBoundary, p.inspectBoundary, p.applyBoundary, p.verifyBoundary),
			step(stepCaptureSource, p.inspectCapture, p.applyCapture, requireEvidence),
			step(stepConvert, p.inspectConvert, p.applyConvert, requireEvidence),
			step(stepInstallKV, p.inspectInstallKV, p.applyInstallKV, p.verifyInstallKV),
			step(stepInstallFiles, p.inspectInstallFiles, p.applyInstallFiles, p.verifyInstallFiles),
			step(stepProof, p.inspectProof, p.applyProof, requireEvidence),
			step(stepApprove, p.inspectApprove, p.applyApprove, p.verifyApprove),
		},
		Rollback: p.rollback,
		Commit:   stepApprove,
		DryRun:   p.dryRun,
		Finish:   p.finish,
	}
}

func requireEvidence(_ context.Context, _ *Operation, evidence map[string]string) error {
	if len(evidence) == 0 {
		return errors.New("the step returned no evidence")
	}
	return nil
}

func pending() (Inspection, error) { return Inspection{State: StepPending}, nil }

func refused(format string, args ...any) (Inspection, error) {
	return Inspection{State: StepRefused, Reason: fmt.Sprintf(format, args...)}, nil
}

func done(evidence map[string]string) (Inspection, error) {
	return Inspection{State: StepDone, Evidence: evidence}, nil
}

// fence

// keyspaceEntry is the journal form of one fenced source record. It holds the
// record digest and the absolute expiry, not the value.
type keyspaceEntry struct {
	Key             string `json:"key"`
	Record          string `json:"record"`
	ExpiresAtMillis int64  `json:"expires_at_ms,omitzero"`
}

func keyspaceEntries(records []storage.TransferRecord) []keyspaceEntry {
	entries := make([]keyspaceEntry, len(records))
	for i, record := range records {
		sum := recordDigest(record)
		entries[i] = keyspaceEntry{Key: record.Key, Record: hex.EncodeToString(sum[:]), ExpiresAtMillis: record.ExpiresAtMillis}
	}
	slices.SortFunc(entries, func(a, b keyspaceEntry) int { return strings.Compare(a.Key, b.Key) })
	return entries
}

// compareKeyspace applies the expiry rule. The actual keyspace matches the
// expected one when each difference is an expected record whose absolute
// expiry has passed and that is now absent. Ignored keys never differ.
func compareKeyspace(expected, actual []keyspaceEntry, now time.Time, ignore func(string) bool) error {
	want := make(map[string]keyspaceEntry, len(expected))
	for _, entry := range expected {
		want[entry.Key] = entry
	}
	differences := 0
	var first string
	note := func(key string) {
		differences++
		if first == "" {
			sum := sha256.Sum256([]byte(key))
			first = hex.EncodeToString(sum[:])
		}
	}
	for _, entry := range actual {
		if ignore != nil && ignore(entry.Key) {
			continue
		}
		expectedEntry, ok := want[entry.Key]
		delete(want, entry.Key)
		if !ok || expectedEntry.Record != entry.Record {
			note(entry.Key)
		}
	}
	for key, entry := range want {
		if ignore != nil && ignore(key) {
			continue
		}
		if entry.ExpiresAtMillis == 0 || entry.ExpiresAtMillis > now.UnixMilli() {
			note(key)
		}
	}
	if differences > 0 {
		return fmt.Errorf("%d records differ, the first has key SHA-256 %s", differences, first)
	}
	return nil
}

// collect returns every record of an enumeration.
func collect(ctx context.Context, enumerate func(context.Context, func(storage.TransferRecord) error) error) ([]storage.TransferRecord, error) {
	var records []storage.TransferRecord
	err := enumerate(ctx, func(record storage.TransferRecord) error {
		records = append(records, record)
		return nil
	})
	return records, err
}

// tee returns a record source that also keeps each record that it yields.
func tee(enumerate func(context.Context, func(storage.TransferRecord) error) error, kept *[]storage.TransferRecord) storage.RecordSource {
	return enumerateFunc(func(ctx context.Context, yield func(storage.TransferRecord) error) error {
		*kept = (*kept)[:0]
		return enumerate(ctx, func(record storage.TransferRecord) error {
			*kept = append(*kept, record)
			return yield(record)
		})
	})
}

func (p *v12Path) inspectFence(ctx context.Context, operation *Operation) (Inspection, error) {
	s := p.stores
	if err := s.validate(); err != nil {
		return Inspection{}, err
	}
	if recorded, ok := operation.Evidence(stepFence); ok {
		// A resume repeats the fence over the source keys beside the namespace
		// that the install wrote, and compares them with the fenced capture.
		var observed []storage.TransferRecord
		if _, err := CheckFence(ctx, p.fence(operation, tee(s.Valkey.EnumerateBesideNamespace, &observed))); err != nil {
			return refused("the fence check failed again: %v", err)
		}
		var fenced []keyspaceEntry
		if err := readBoundJSON(operation, fenceKeyspaceFile, bindFenceKeyspace, &fenced); err != nil {
			return Inspection{}, err
		}
		if err := compareKeyspace(fenced, keyspaceEntries(observed), time.Now(), nil); err != nil {
			return refused("the source keyspace changed after the fence: %v", err)
		}
		// That enumeration skips this deployment's namespace. Until the
		// conversion is done, no step writes there, so any key in it is a
		// writer that the fence did not stop.
		if _, converted := operation.Evidence(stepConvert); !converted {
			namespaced, err := s.namespaced(ctx)
			if err != nil {
				return Inspection{}, err
			}
			if namespaced {
				return refused("the Valkey database holds a key in a deployment namespace before the conversion")
			}
		}
		return done(recorded)
	}
	records, err := collect(ctx, s.Valkey.Enumerate)
	if err != nil {
		if strings.Contains(err.Error(), namespaceRefusal) {
			return refused("the Valkey database holds a key in a deployment namespace")
		}
		return Inspection{}, err
	}
	if refusals := route(records).refusals; len(refusals) > 0 {
		return refused("%d source records refuse. The first has key SHA-256 %s: %s", len(refusals), refusals[0].KeySHA256, refusals[0].Reason)
	}
	return pending()
}

func (p *v12Path) fence(operation *Operation, keyspace storage.RecordSource) Fence {
	return Fence{OperatorEvidence: operation.Flag(FlagFenceEvidence), Valkey: p.stores.Valkey, SQL: p.stores.SQL, Keyspace: keyspace}
}

func (p *v12Path) applyFence(ctx context.Context, operation *Operation) (map[string]string, error) {
	var fenced []storage.TransferRecord
	result, err := CheckFence(ctx, p.fence(operation, tee(p.stores.Valkey.Enumerate, &fenced)))
	if err != nil {
		return nil, err
	}
	if refusals := route(fenced).refusals; len(refusals) > 0 {
		return nil, fmt.Errorf("%w: %d source records refuse", errConversionRefused, len(refusals))
	}
	digest, err := publishJSON(ctx, operation, fenceKeyspaceFile, bindFenceKeyspace, keyspaceEntries(fenced))
	if err != nil {
		return nil, err
	}
	evidence := result.Record()
	evidence["keyspace_file"] = digest
	return evidence, nil
}

// sql-schema

func (p *v12Path) inspectSchema(ctx context.Context, _ *Operation) (Inspection, error) {
	source, err := p.stores.SQL.ReadUpgradeSource(ctx)
	if err != nil {
		return Inspection{}, err
	}
	full, v12 := sqlstore.UpgradeRolledBackMigrations(), sqlstore.UpgradeV12Migrations()
	applied := source.Migrations
	switch {
	case slices.Equal(applied, full):
		return done(map[string]string{"migrations": fmt.Sprint(len(full))})
	case len(applied) >= len(v12) && len(applied) < len(full) && slices.Equal(applied, full[:len(applied)]):
		return pending()
	default:
		return refused("the SQL schema history of %d migrations is not a v1.2.1 history or a prefix of this release", len(applied))
	}
}

func (p *v12Path) applySchema(ctx context.Context, _ *Operation) (map[string]string, error) {
	if err := p.stores.SQL.UpgradeSchema(ctx); err != nil {
		return nil, err
	}
	return map[string]string{"migrations": fmt.Sprint(len(sqlstore.UpgradeRolledBackMigrations()))}, nil
}

func (p *v12Path) verifySchema(ctx context.Context, operation *Operation, _ map[string]string) error {
	inspection, err := p.inspectSchema(ctx, operation)
	if err == nil && inspection.State != StepDone {
		err = errors.New("the SQL schema is not complete")
	}
	return err
}

// closed-boundary

func (p *v12Path) closedBoundary() recovery.Record {
	return recovery.Record{DeploymentID: p.stores.DeploymentID, Epoch: 1}
}

func (p *v12Path) inspectBoundary(ctx context.Context, operation *Operation) (Inspection, error) {
	current, err := p.stores.Witness.Current(ctx, p.stores.DeploymentID)
	switch {
	case errors.Is(err, recovery.ErrClosed):
		return pending()
	case err != nil:
		return Inspection{}, err
	}
	evidence := map[string]string{"epoch": "1"}
	if current == p.closedBoundary() {
		return done(evidence)
	}
	// After the approve step the record is open. Only this operation's
	// approval keeps the boundary step done.
	if approval, ok := p.approvalEvidence(operation); ok && current.Epoch == 1 && current.Open && current.Evidence == approval {
		return done(evidence)
	}
	return refused("the recovery witness holds epoch %d, open %t, not the closed epoch 1 of an upgrade", current.Epoch, current.Open)
}

func (p *v12Path) applyBoundary(ctx context.Context, _ *Operation) (map[string]string, error) {
	if _, err := p.stores.Witness.Initialize(ctx, p.stores.DeploymentID); err != nil {
		return nil, err
	}
	return map[string]string{"epoch": "1"}, nil
}

func (p *v12Path) verifyBoundary(ctx context.Context, _ *Operation, _ map[string]string) error {
	current, err := p.stores.Witness.Current(ctx, p.stores.DeploymentID)
	if err == nil && current != p.closedBoundary() {
		err = errors.New("the recovery witness is not the closed epoch 1")
	}
	return err
}

// capture-source

// sourceBinding is the bound result of the capture: the source bundle digest
// and the digest of the captured key list that Finish reads.
type sourceBinding struct {
	bundle   string
	captured string
}

func parseDigestPair(value string) (string, string, bool) {
	first, second, ok := strings.Cut(value, " ")
	return first, second, ok && validDigest(first) && validDigest(second)
}

func validDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && strings.ToLower(value) == value
}

func (p *v12Path) source(operation *Operation) (sourceBinding, bool, error) {
	value, ok := operation.journal.progress.Bindings[bindSource]
	if !ok {
		return sourceBinding{}, false, nil
	}
	bundle, captured, valid := parseDigestPair(value)
	if !valid {
		return sourceBinding{}, false, errors.New("the journal source binding is invalid")
	}
	return sourceBinding{bundle: bundle, captured: captured}, true, nil
}

func (b sourceBinding) evidence() map[string]string {
	return map[string]string{"source_digest": b.bundle, "captured_keys": b.captured}
}

func (p *v12Path) inspectCapture(ctx context.Context, operation *Operation) (Inspection, error) {
	bound, ok, err := p.source(operation)
	if err != nil {
		return Inspection{}, err
	}
	if ok {
		if _, err := recovery.VerifyBundle(ctx, filepath.Join(operation.DirectoryPath(), sourceBundleDir), bound.bundle, p.stores.Encryption); err != nil {
			return refused("the source bundle does not verify: %v", err)
		}
		return done(bound.evidence())
	}
	namespaced, err := p.stores.namespaced(ctx)
	if err != nil {
		return Inspection{}, err
	}
	if namespaced {
		return refused("the Valkey database holds a key in a deployment namespace. The capture requires the unprefixed v1.2.1 keyspace alone")
	}
	if _, planned := operation.journal.progress.Bindings[bindLayoutManifest]; !planned {
		receipt, err := p.stores.layoutReceipt(ctx)
		if err != nil {
			return Inspection{}, err
		}
		if receipt {
			return refused("the object store prefix already holds the portable layout receipt")
		}
	}
	return pending()
}

// layoutManifest returns the bound layout manifest. Only the first capture
// plans the layout, because after the layout move starts a new plan cannot
// describe the original objects.
func (p *v12Path) layoutManifest(ctx context.Context, operation *Operation) (blob.UpgradeLayoutManifest, error) {
	var manifest blob.UpgradeLayoutManifest
	if _, ok := operation.journal.progress.Bindings[bindLayoutManifest]; ok {
		err := readBoundJSON(operation, layoutManifestFile, bindLayoutManifest, &manifest)
		return manifest, err
	}
	manifest, err := blob.PlanUpgradeLayout(ctx, p.stores.Objects)
	if err != nil {
		return manifest, err
	}
	_, err = publishJSON(ctx, operation, layoutManifestFile, bindLayoutManifest, manifest)
	return manifest, err
}

func (p *v12Path) applyCapture(ctx context.Context, operation *Operation) (map[string]string, error) {
	s := p.stores
	manifest, err := p.layoutManifest(ctx, operation)
	if err != nil {
		return nil, err
	}
	staging, legacy, err := p.stageObjects(ctx, operation, manifest)
	if err != nil {
		return nil, err
	}
	destination := filepath.Join(operation.DirectoryPath(), sourceBundleDir)
	if err := os.RemoveAll(destination); err != nil {
		return nil, err
	}
	bundle, err := p.backup(ctx, operation, destination, s.Valkey, staging, true)
	if err != nil {
		return nil, fmt.Errorf("capture the source: %w", err)
	}
	// The legacy archive holds the flat names and the bundle holds the
	// portable addresses, so only the object counts compare. copyObject
	// already checked each staged object against the layout plan.
	if bundle.Blobs.Objects != legacy.Objects || legacy.Objects != int64(len(manifest.Objects)) {
		return nil, fmt.Errorf("the source bundle holds %d objects, the legacy snapshot %d, and the layout plan %d", bundle.Blobs.Objects, legacy.Objects, len(manifest.Objects))
	}
	digest, err := bundle.Digest()
	if err != nil {
		return nil, err
	}
	records, err := readBundleKV(ctx, operation, destination, digest, s)
	if err != nil {
		return nil, err
	}
	captured := make([]storage.UpgradeCapturedKey, len(records))
	for i, record := range records {
		captured[i] = storage.UpgradeCapturedKey{Key: record.Key, ValueSHA256: storage.UpgradeValueSHA256(record.Value)}
	}
	capturedDigest, err := writeJSON(ctx, operation, capturedKeysFile, captured)
	if err != nil {
		return nil, err
	}
	bound := sourceBinding{bundle: digest, captured: capturedDigest}
	if _, err := operation.Bind(ctx, bindSource, bound.bundle+" "+bound.captured); err != nil {
		return nil, err
	}
	return bound.evidence(), nil
}

// stageObjects copies the v1.2.1 objects into a private filesystem store under
// their logical keys, so that a bundle can capture them. The staged store is
// the object set of the source and the converted bundles.
func (p *v12Path) stageObjects(ctx context.Context, operation *Operation, manifest blob.UpgradeLayoutManifest) (*blob.Filesystem, blob.Snapshot, error) {
	archive := filepath.Join(operation.DirectoryPath(), sourceObjectsTar)
	stagingPath := filepath.Join(operation.DirectoryPath(), sourceObjectsDir)
	for _, path := range []string{archive, stagingPath} {
		if err := os.RemoveAll(path); err != nil {
			return nil, blob.Snapshot{}, err
		}
	}
	legacy, err := blob.BackupLegacyObjects(ctx, p.stores.Objects, archive)
	if err != nil {
		return nil, blob.Snapshot{}, err
	}
	if legacy.Retired > 0 {
		return nil, blob.Snapshot{}, fmt.Errorf("the object store holds %d retired objects. The v1.2 path does not convert retired objects", legacy.Retired)
	}
	scratch, cleanup, err := scratchDirectory(operation)
	if err != nil {
		return nil, blob.Snapshot{}, err
	}
	defer cleanup()
	view, err := blob.OpenSnapshot(ctx, archive, scratch, legacy)
	if err != nil {
		return nil, blob.Snapshot{}, err
	}
	defer func() { _ = view.Close() }()
	if err := os.Mkdir(stagingPath, 0o700); err != nil {
		return nil, blob.Snapshot{}, err
	}
	staging, err := blob.NewFilesystem(stagingPath)
	if err != nil {
		return nil, blob.Snapshot{}, err
	}
	for _, object := range manifest.Objects {
		if err := copyObject(ctx, view, staging, object); err != nil {
			return nil, blob.Snapshot{}, err
		}
	}
	return staging, legacy, nil
}

func copyObject(ctx context.Context, view blob.SnapshotView, staging *blob.Filesystem, object blob.UpgradeLayoutObject) error {
	reader, err := view.Get(ctx, object.Name)
	if err != nil {
		return fmt.Errorf("stage object %q: the legacy snapshot does not hold it under its logical key: %w", object.Name, err)
	}
	defer func() { _ = reader.Close() }()
	hash := sha256.New()
	info, err := staging.Publish(ctx, object.Name, io.TeeReader(reader, hash))
	if err != nil {
		return fmt.Errorf("stage object %q: %w", object.Name, err)
	}
	if info.Size != object.Size || hex.EncodeToString(hash.Sum(nil)) != object.SHA256 {
		return fmt.Errorf("stage object %q: the legacy snapshot differs from the layout plan", object.Name)
	}
	return nil
}

// backup writes one recovery bundle at the closed boundary.
func (p *v12Path) backup(ctx context.Context, operation *Operation, destination string, kv storage.RecordSource, objects blob.Store, unprefixed bool) (recovery.BundleManifest, error) {
	s := p.stores
	boundary, err := s.Witness.Current(ctx, s.DeploymentID)
	if err != nil {
		return recovery.BundleManifest{}, err
	}
	return recovery.BackupBundle(ctx, destination,
		recovery.BundleSources{KV: kv, SQL: s.SQL, Blobs: objects, Encryption: s.Encryption},
		recovery.BundleRequest{
			OperationID: operation.ID(), Build: s.Build, Boundary: boundary,
			FencingEvidence: operation.Flag(FlagFenceEvidence), KeyReference: s.KeyReference,
			UnprefixedValkey: unprefixed,
		})
}

// readBundleKV verifies a bundle and returns its KV records in key order.
func readBundleKV(ctx context.Context, operation *Operation, directory, digest string, s Stores) ([]storage.TransferRecord, error) {
	manifest, err := recovery.VerifyBundle(ctx, directory, digest, s.Encryption)
	if err != nil {
		return nil, err
	}
	scratch, cleanup, err := scratchDirectory(operation)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	view, err := recovery.OpenKVSnapshot(ctx, filepath.Join(directory, bundleKVFile), scratch, manifest.KV)
	if err != nil {
		return nil, err
	}
	records, err := collect(ctx, view.Enumerate)
	return records, errors.Join(err, view.Close())
}

// convert

// convertedBinding is the bound result of the conversion: the converted
// bundle digest and the digest of the converted team budgets.
type convertedBinding struct {
	bundle string
	teams  string
}

func (b convertedBinding) evidence() map[string]string {
	return map[string]string{evidenceConvertedDigest: b.bundle, "team_rows": b.teams}
}

func (b convertedBinding) claim(operation *Operation) []byte {
	return []byte(operation.ID() + ":" + b.bundle)
}

func (p *v12Path) converted(operation *Operation) (convertedBinding, bool, error) {
	value, ok := operation.journal.progress.Bindings[bindConverted]
	if !ok {
		return convertedBinding{}, false, nil
	}
	bundle, teams, valid := parseDigestPair(value)
	if !valid {
		return convertedBinding{}, false, errors.New("the journal conversion binding is invalid")
	}
	return convertedBinding{bundle: bundle, teams: teams}, true, nil
}

// convertedRecords returns the verified converted keyspace.
func (p *v12Path) convertedRecords(ctx context.Context, operation *Operation) ([]storage.TransferRecord, convertedBinding, error) {
	bound, ok, err := p.converted(operation)
	if err == nil && !ok {
		err = errors.New("the journal has no converted bundle")
	}
	if err != nil {
		return nil, bound, err
	}
	records, err := readBundleKV(ctx, operation, filepath.Join(operation.DirectoryPath(), convertedBundleDir), bound.bundle, p.stores)
	return records, bound, err
}

func (p *v12Path) inspectConvert(ctx context.Context, operation *Operation) (Inspection, error) {
	bound, ok, err := p.converted(operation)
	if err != nil {
		return Inspection{}, err
	}
	if !ok {
		return pending()
	}
	if _, err := recovery.VerifyBundle(ctx, filepath.Join(operation.DirectoryPath(), convertedBundleDir), bound.bundle, p.stores.Encryption); err != nil {
		return refused("the converted bundle does not verify: %v", err)
	}
	return done(bound.evidence())
}

// conversionTime binds the conversion time once. A resume uses the first value.
func (p *v12Path) conversionTime(ctx context.Context, operation *Operation) (time.Time, error) {
	value, err := operation.Bind(ctx, bindConversionTime, p.stores.now().Format(time.RFC3339Nano))
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, value)
}

func (p *v12Path) applyConvert(ctx context.Context, operation *Operation) (map[string]string, error) {
	s := p.stores
	at, err := p.conversionTime(ctx, operation)
	if err != nil {
		return nil, err
	}
	source, ok, err := p.source(operation)
	if err == nil && !ok {
		err = errors.New("the journal has no source bundle")
	}
	if err != nil {
		return nil, err
	}
	records, err := readBundleKV(ctx, operation, filepath.Join(operation.DirectoryPath(), sourceBundleDir), source.bundle, s)
	if err != nil {
		return nil, err
	}
	routed := route(records)
	if len(routed.refusals) > 0 {
		return nil, fmt.Errorf("%w: %d source records refuse", errConversionRefused, len(routed.refusals))
	}
	// The journal keeps the team rows before the first conversion, so the
	// rollback can put them back. A resume keeps the first snapshot.
	if _, ok := operation.journal.progress.Bindings[bindTeamRowsBefore]; !ok {
		before, err := identity.ReadUpgradeTeamRows(ctx, s.SQL)
		if err != nil {
			return nil, err
		}
		if _, err := publishJSON(ctx, operation, teamRowsBeforeFile, bindTeamRowsBefore, before); err != nil {
			return nil, err
		}
	}
	// The team rows convert in SQL first. A second call with the same
	// operation changes no row and returns the same budgets.
	teams, err := identity.UpgradeTeamBudgets(ctx, s.SQL, teamHistoryIDs(operation.ID()))
	if err != nil {
		return nil, err
	}
	conversion, err := convert(routed, teams, operation.ID(), at)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errConversionRefused, err)
	}
	teamDigest, err := writeJSON(ctx, operation, teamRowsFile, teams)
	if err != nil {
		return nil, err
	}
	staging, err := blob.NewFilesystem(filepath.Join(operation.DirectoryPath(), sourceObjectsDir))
	if err != nil {
		return nil, err
	}
	destination := filepath.Join(operation.DirectoryPath(), convertedBundleDir)
	if err := os.RemoveAll(destination); err != nil {
		return nil, err
	}
	bundle, err := p.backup(ctx, operation, destination, recordSet(conversion.records), staging, false)
	if err != nil {
		return nil, fmt.Errorf("capture the converted keyspace: %w", err)
	}
	digest, err := bundle.Digest()
	if err != nil {
		return nil, err
	}
	if err := p.checkReferences(ctx, operation, destination, digest); err != nil {
		return nil, fmt.Errorf("%w: converted bundle: %w", errConversionRefused, err)
	}
	bound := convertedBinding{bundle: digest, teams: teamDigest}
	if _, err := operation.Bind(ctx, bindConverted, bound.bundle+" "+bound.teams); err != nil {
		return nil, err
	}
	return bound.evidence(), nil
}

func (p *v12Path) checkReferences(ctx context.Context, operation *Operation, directory, digest string) error {
	scratch, cleanup, err := scratchDirectory(operation)
	if err != nil {
		return err
	}
	defer cleanup()
	_, _, err = recovery.InspectBundleReferences(ctx, directory, digest, scratch, p.stores.Encryption, p.stores.Inspectors...)
	return err
}

// install-kv

func ignoreAuthority(key string) bool { return key == authorityKey }

// namespacedKeyspace reads the deployment namespace of the database. It
// returns storage.ErrImportRestricted while the install barrier exists.
func (p *v12Path) namespacedKeyspace(ctx context.Context) (_ []storage.TransferRecord, resultErr error) {
	source, err := storage.OpenSnapshotSource(ctx, storage.Config{Type: storage.StorageTypeValkey, Valkey: p.stores.KV})
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, source.Close()) }()
	return collect(ctx, source.Enumerate)
}

func (p *v12Path) inspectInstallKV(ctx context.Context, operation *Operation) (Inspection, error) {
	expected, bound, err := p.convertedRecords(ctx, operation)
	if err != nil {
		return Inspection{}, err
	}
	actual, err := p.namespacedKeyspace(ctx)
	if errors.Is(err, storage.ErrImportRestricted) {
		return pending()
	}
	if err != nil {
		return Inspection{}, err
	}
	want, have := keyspaceEntries(expected), keyspaceEntries(actual)
	if compareKeyspace(want, have, time.Now(), ignoreAuthority) == nil {
		return done(map[string]string{evidenceConvertedDigest: bound.bundle})
	}
	// A partial install holds a subset of equal records. Any other record refuses.
	if err := compareKeyspace(have, want, time.Now(), ignoreAuthority); err != nil && !subset(have, want) {
		return refused("the deployment namespace holds records that the conversion did not write: %v", err)
	}
	return pending()
}

// subset reports that each entry of part, except the authority record, is in whole.
func subset(part, whole []keyspaceEntry) bool {
	index := make(map[string]string, len(whole))
	for _, entry := range whole {
		index[entry.Key] = entry.Record
	}
	for _, entry := range part {
		if !ignoreAuthority(entry.Key) && index[entry.Key] != entry.Record {
			return false
		}
	}
	return true
}

func (p *v12Path) applyInstallKV(ctx context.Context, operation *Operation) (map[string]string, error) {
	records, bound, err := p.convertedRecords(ctx, operation)
	if err != nil {
		return nil, err
	}
	if _, err := storage.UpgradeNamespaceInstall(ctx, p.stores.KV, bound.claim(operation), records); err != nil {
		return nil, err
	}
	return map[string]string{evidenceConvertedDigest: bound.bundle}, nil
}

func (p *v12Path) verifyInstallKV(ctx context.Context, operation *Operation, _ map[string]string) error {
	inspection, err := p.inspectInstallKV(ctx, operation)
	if err == nil && inspection.State != StepDone {
		err = fmt.Errorf("the deployment namespace does not hold the converted keyspace: %s", inspection.Reason)
	}
	return err
}

// install-files

func (p *v12Path) inspectInstallFiles(ctx context.Context, operation *Operation) (Inspection, error) {
	recorded, ok := operation.Evidence(stepInstallFiles)
	if !ok {
		// A layout move is idempotent, so an interrupted move runs again.
		return pending()
	}
	receipt, err := p.stores.layoutReceipt(ctx)
	if err != nil {
		return Inspection{}, err
	}
	if !receipt {
		return refused("the object store prefix has no portable layout receipt")
	}
	return done(recorded)
}

func (p *v12Path) applyInstallFiles(ctx context.Context, operation *Operation) (map[string]string, error) {
	var manifest blob.UpgradeLayoutManifest
	if err := readBoundJSON(operation, layoutManifestFile, bindLayoutManifest, &manifest); err != nil {
		return nil, err
	}
	if err := blob.UpgradeLayout(ctx, p.stores.Objects, manifest); err != nil {
		return nil, err
	}
	return map[string]string{"layout_manifest": manifest.SHA256, "objects": fmt.Sprint(len(manifest.Objects))}, nil
}

func (p *v12Path) verifyInstallFiles(ctx context.Context, _ *Operation, _ map[string]string) error {
	receipt, err := p.stores.layoutReceipt(ctx)
	if err == nil && !receipt {
		err = errors.New("the object store prefix has no portable layout receipt")
	}
	return err
}

// proof

func (p *v12Path) inspectProof(ctx context.Context, operation *Operation) (Inspection, error) {
	digest, ok := operation.journal.progress.Bindings[bindProof]
	if !ok {
		return pending()
	}
	if _, err := recovery.VerifyBundle(ctx, filepath.Join(operation.DirectoryPath(), proofBundleDir), digest, p.stores.Encryption); err != nil {
		return refused("the proof bundle does not verify: %v", err)
	}
	return done(map[string]string{"proof_digest": digest})
}

// applyProof captures the installed stores and compares them with the
// conversion and the fence. The approve step opens the deployment only after
// this capture.
func (p *v12Path) applyProof(ctx context.Context, operation *Operation) (_ map[string]string, resultErr error) {
	s := p.stores
	converted, _, err := p.convertedRecords(ctx, operation)
	if err != nil {
		return nil, err
	}
	source, _, err := p.source(operation)
	if err != nil {
		return nil, err
	}
	sourceManifest, err := recovery.VerifyBundle(ctx, filepath.Join(operation.DirectoryPath(), sourceBundleDir), source.bundle, s.Encryption)
	if err != nil {
		return nil, err
	}
	destination := filepath.Join(operation.DirectoryPath(), proofBundleDir)
	if err := os.RemoveAll(destination); err != nil {
		return nil, err
	}
	namespace, err := storage.OpenSnapshotSource(ctx, storage.Config{Type: storage.StorageTypeValkey, Valkey: s.KV})
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, namespace.Close()) }()
	bundle, err := p.backup(ctx, operation, destination, namespace, s.Objects, false)
	if err != nil {
		return nil, fmt.Errorf("capture the proof: %w", err)
	}
	digest, err := bundle.Digest()
	if err != nil {
		return nil, err
	}
	if err := p.checkReferences(ctx, operation, destination, digest); err != nil {
		return nil, fmt.Errorf("proof bundle: %w", err)
	}
	proven, err := readBundleKV(ctx, operation, destination, digest, s)
	if err != nil {
		return nil, err
	}
	if err := compareKeyspace(keyspaceEntries(converted), keyspaceEntries(proven), time.Now(), ignoreAuthority); err != nil {
		return nil, fmt.Errorf("the installed keyspace differs from the conversion: %w", err)
	}
	if bundle.Blobs.SHA256 != sourceManifest.Blobs.SHA256 {
		return nil, errors.New("the installed objects differ from the captured source objects")
	}
	var fenced []keyspaceEntry
	if err := readBoundJSON(operation, fenceKeyspaceFile, bindFenceKeyspace, &fenced); err != nil {
		return nil, err
	}
	beside, err := collect(ctx, s.Valkey.EnumerateBesideNamespace)
	if err != nil {
		return nil, err
	}
	if err := compareKeyspace(fenced, keyspaceEntries(beside), time.Now(), nil); err != nil {
		return nil, fmt.Errorf("the source keyspace changed after the fence: %w", err)
	}
	if _, err := operation.Bind(ctx, bindProof, digest); err != nil {
		return nil, err
	}
	return map[string]string{"proof_digest": digest}, nil
}

// approve

// approvalEvidence returns the witness evidence that this operation's
// approval writes, once the conversion and the proof are bound.
func (p *v12Path) approvalEvidence(operation *Operation) (string, bool) {
	converted, ok, err := p.converted(operation)
	proof, proven := operation.journal.progress.Bindings[bindProof]
	if err != nil || !ok || !proven {
		return "", false
	}
	evidence, err := (recovery.UpgradeApproval{PathID: V12PathID, ConvertedDigest: converted.bundle, ProofDigest: proof}).Evidence()
	return evidence, err == nil
}

func (p *v12Path) inspectApprove(ctx context.Context, operation *Operation) (Inspection, error) {
	approval, ok := p.approvalEvidence(operation)
	if !ok {
		return refused("the journal has no conversion and proof to approve")
	}
	current, err := p.stores.Witness.Current(ctx, p.stores.DeploymentID)
	if err != nil {
		return Inspection{}, err
	}
	switch {
	case current == p.closedBoundary():
		return pending()
	case current.Epoch == 1 && current.Open && current.Evidence == approval:
		return done(map[string]string{"evidence": current.Evidence, "backend_id": current.BackendID})
	default:
		return refused("the recovery witness holds epoch %d, open %t, with other evidence", current.Epoch, current.Open)
	}
}

func (p *v12Path) applyApprove(ctx context.Context, operation *Operation) (_ map[string]string, resultErr error) {
	s := p.stores
	approval, ok := p.approvalEvidence(operation)
	if !ok {
		return nil, errors.New("the journal has no conversion and proof to approve")
	}
	converted, _, _ := p.converted(operation)
	store, err := storage.OpenValkey(s.KV)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, store.Close()) }()
	backend, ok := store.(storage.IncarnationProvider)
	if !ok {
		return nil, errors.New("the Valkey store reports no incarnation")
	}
	incarnation, err := backend.ObserveIncarnation(ctx)
	if err != nil {
		return nil, err
	}
	record, err := s.Witness.ApproveUpgrade(ctx, backend, p.closedBoundary(), incarnation, recovery.UpgradeApproval{
		PathID: V12PathID, ConvertedDigest: converted.bundle, ProofDigest: operation.journal.progress.Bindings[bindProof],
	}, operation.ID())
	if err != nil {
		return nil, err
	}
	if record.Evidence != approval {
		return nil, errors.New("the recovery witness holds other approval evidence")
	}
	return map[string]string{"evidence": record.Evidence, "backend_id": record.BackendID}, nil
}

func (p *v12Path) verifyApprove(ctx context.Context, operation *Operation, _ map[string]string) error {
	inspection, err := p.inspectApprove(ctx, operation)
	if err == nil && inspection.State != StepDone {
		err = errors.New("the recovery witness is not open with this approval")
	}
	return err
}

// rollback

// rollback reverses the store changes before the approve step. It deletes the
// converted namespaced records and the authority record under the install
// claim, gives the object store its original objects, and puts back the team
// rows and team_budget_origins rows that the journal kept before convert. It
// keeps the schema and the closed epoch-1 witness. When the schema changed
// but the witness is absent, it completes the schema and writes the closed
// epoch-1 witness. The stores then match the second source fingerprint of
// this path, so a new operation can start. Each part is idempotent.
//
// It inspects the recovery witness before it writes to a store. When the
// witness holds a record that is not this upgrade's, such as a recovery epoch
// that another operator opened, it refuses and changes nothing. A schema
// without the witness table has no witness yet, so the check passes.
func (p *v12Path) rollback(ctx context.Context, operation *Operation) error {
	s := p.stores
	if err := s.validate(); err != nil {
		return err
	}
	source, err := s.SQL.ReadUpgradeSource(ctx)
	if err != nil {
		return err
	}
	if source.RecoveryTable {
		inspection, err := p.inspectBoundary(ctx, operation)
		if err != nil {
			return err
		}
		if inspection.State == StepRefused {
			return fmt.Errorf("rollback: %s: %s", stepClosedBoundary, inspection.Reason)
		}
	}
	if bound, ok, err := p.converted(operation); err != nil {
		return err
	} else if ok {
		records, _, err := p.convertedRecords(ctx, operation)
		if err != nil {
			return err
		}
		keys := make([]string, 0, len(records)+1)
		for _, record := range records {
			keys = append(keys, record.Key)
		}
		keys = append(keys, authorityKey)
		if _, err := storage.UpgradeNamespaceRollback(ctx, s.KV, bound.claim(operation), keys); err != nil {
			return err
		}
	}
	if _, ok := operation.journal.progress.Bindings[bindLayoutManifest]; ok {
		var manifest blob.UpgradeLayoutManifest
		if err := readBoundJSON(operation, layoutManifestFile, bindLayoutManifest, &manifest); err != nil {
			return err
		}
		if err := blob.RollbackUpgradeLayout(ctx, s.Objects, manifest); err != nil {
			return err
		}
	}
	if _, ok := operation.journal.progress.Bindings[bindTeamRowsBefore]; ok {
		var before identity.UpgradeTeamRows
		if err := readBoundJSON(operation, teamRowsBeforeFile, bindTeamRowsBefore, &before); err != nil {
			return err
		}
		if err := identity.RestoreUpgradeTeamRows(ctx, s.SQL, before); err != nil {
			return err
		}
	}
	return p.restBoundary(ctx, operation)
}

// restBoundary brings SQL to the rest state of a rollback. A v1.2.1 schema
// history stays as it is. A schema that the sql-schema step changed gets the
// rest of its migrations and the closed epoch-1 witness, because no path
// accepts the full schema without the witness.
func (p *v12Path) restBoundary(ctx context.Context, operation *Operation) error {
	source, err := p.stores.SQL.ReadUpgradeSource(ctx)
	if err != nil || slices.Equal(source.Migrations, sqlstore.UpgradeV12Migrations()) {
		return err
	}
	for _, step := range []struct {
		name    string
		inspect func(context.Context, *Operation) (Inspection, error)
		apply   func(context.Context, *Operation) (map[string]string, error)
	}{
		{stepSQLSchema, p.inspectSchema, p.applySchema},
		{stepClosedBoundary, p.inspectBoundary, p.applyBoundary},
	} {
		inspection, err := step.inspect(ctx, operation)
		if err != nil {
			return err
		}
		switch inspection.State {
		case StepDone:
			continue
		case StepPending:
			if _, err := step.apply(ctx, operation); err != nil {
				return fmt.Errorf("rollback: %s: %w", step.name, err)
			}
		default:
			return fmt.Errorf("rollback: %s: %s", step.name, inspection.Reason)
		}
	}
	return nil
}

// finish

// finish deletes each captured unprefixed source key whose value is still the
// captured value. It keeps a key that changed after the capture and counts a
// key that is already absent. It refuses and changes nothing until the first
// gateway start on the upgraded stores (gatewayStarted).
func (p *v12Path) finish(ctx context.Context, operation *Operation) (FinishResult, error) {
	s := p.stores
	if err := s.validate(); err != nil {
		return FinishResult{}, err
	}
	if err := p.gatewayStarted(ctx, operation); err != nil {
		return FinishResult{}, err
	}
	source, ok, err := p.source(operation)
	if err == nil && !ok {
		err = errors.New("the journal has no source capture")
	}
	if err != nil {
		return FinishResult{}, err
	}
	encoded, err := readJournalFile(operation, capturedKeysFile, source.captured)
	if err != nil {
		return FinishResult{}, err
	}
	var captured []storage.UpgradeCapturedKey
	if err := json.Unmarshal(encoded, &captured); err != nil {
		return FinishResult{}, err
	}
	current := map[string]string{}
	err = s.Valkey.EnumerateBesideNamespace(ctx, func(record storage.TransferRecord) error {
		current[record.Key] = storage.UpgradeValueSHA256(record.Value)
		return nil
	})
	if err != nil {
		return FinishResult{}, err
	}
	var result FinishResult
	var equal []storage.UpgradeCapturedKey
	for _, key := range captured {
		switch value, present := current[key.Key]; {
		case !present:
			result.Absent++
		case value == key.ValueSHA256:
			equal = append(equal, key)
		default:
			result.Kept++
		}
	}
	if len(equal) > 0 {
		if result.Deleted, err = storage.UpgradeNamespaceFinish(ctx, s.KV, equal); err != nil {
			return FinishResult{}, err
		}
	}
	return result, nil
}

// gatewayStarted requires that a gateway started on the upgraded stores. The
// first catalog publication of that start consumes the bootstrap permission
// that this operation's approval granted (catalog FleetStore). The witness
// must still hold this operation's approval, so a consumed permission of
// another record does not count.
func (p *v12Path) gatewayStarted(ctx context.Context, operation *Operation) error {
	inspection, err := p.inspectApprove(ctx, operation)
	if err != nil {
		return err
	}
	if inspection.State != StepDone {
		return fmt.Errorf("the recovery witness does not hold this operation's approval: %s", inspection.Reason)
	}
	current, err := p.stores.Witness.Current(ctx, p.stores.DeploymentID)
	if err != nil {
		return err
	}
	switch err := p.stores.Witness.CheckBootstrap(ctx, current); {
	case err == nil:
		return fmt.Errorf("%w: the first catalog publication has not used the approval", ErrGatewayNotStarted)
	case errors.Is(err, recovery.ErrBootstrapConsumed):
		return nil
	default:
		return fmt.Errorf("read the first-start record: %w", err)
	}
}

// dry run

// dryRun reads the source keyspace and the object layout and runs the prefix
// table and the converters in memory. It changes no store. It cannot run the
// SQL conversion of the team budgets or the bundle reference check, so the
// plan names them as unchecked.
func (p *v12Path) dryRun(ctx context.Context, operationID, _ string) (Plan, error) {
	s := p.stores
	if err := s.validate(); err != nil {
		return Plan{}, err
	}
	records, err := collect(ctx, s.Valkey.Enumerate)
	if err != nil {
		return Plan{}, err
	}
	source, err := s.SQL.ReadUpgradeSource(ctx)
	if err != nil {
		return Plan{}, err
	}
	layout, err := blob.PlanUpgradeLayout(ctx, s.Objects)
	if err != nil {
		return Plan{}, err
	}
	routed := route(records)
	plan := Plan{Sources: routed.sourceCounts(), Refusals: routed.refusals}
	if plan.Refusals == nil {
		plan.Refusals = []Refusal{}
	}
	converted := 0
	if len(routed.refusals) == 0 {
		conversion, err := convert(routed, nil, operationID, s.now())
		if err != nil {
			return Plan{}, fmt.Errorf("dry-run conversion: %w", err)
		}
		plan.Outputs, converted = conversion.outputCounts(), len(conversion.records)
	}
	var objectBytes, valueBytes int64
	for _, object := range layout.Objects {
		objectBytes += object.Size
	}
	for _, record := range records {
		valueBytes += int64(len(record.Key) + len(record.Value))
	}
	// The source, converted, and proof bundles each hold the objects and the
	// keyspace. The staged objects and the legacy archive hold the objects again.
	plan.JournalBytes = 3*(objectBytes+valueBytes) + 2*objectBytes
	migrations := len(sqlstore.UpgradeRolledBackMigrations()) - len(source.Migrations)
	boundary := 0
	if source.Recovery == nil {
		boundary = 1
	}
	plan.Writes = []PlannedWrite{
		{Step: stepSQLSchema, Store: storeSQL, Action: "apply migrations", Records: migrations},
		{Step: stepClosedBoundary, Store: storeSQL, Action: "insert the closed epoch-1 recovery record", Records: boundary},
		{Step: stepConvert, Store: storeSQL, Action: "set team budget history IDs", Records: 0},
		{Step: stepInstallKV, Store: storeValkey, Action: "write namespaced records", Records: converted},
		{Step: stepInstallFiles, Store: storeObjects, Action: "move objects to the portable layout", Records: len(layout.Objects)},
		{Step: stepApprove, Store: storeSQL, Action: "open the recovery record", Records: 1},
		{Step: stepApprove, Store: storeValkey, Action: "write " + authorityKey, Records: 1},
	}
	plan.Unchecked = []string{
		"fence: other Valkey clients and SQL sessions",
		"convert: team budget history IDs, which the run writes in SQL",
		"convert: the reference check of the converted bundle",
	}
	return plan, nil
}

// journal files

// writeJSON publishes a journal file and returns its digest. It replaces an
// earlier unbound version of the file.
func writeJSON(ctx context.Context, operation *Operation, name string, value any) (string, error) {
	body, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	if err := checkJournalFileSize(name, len(body)); err != nil {
		return "", err
	}
	directory := operation.Directory()
	existing, err := directory.ReadFile(name, maxJournalFileBytes)
	if errors.Is(err, fs.ErrNotExist) {
		existing, err = nil, nil
	}
	if err != nil {
		return "", err
	}
	if existing == nil || !bytes.Equal(existing, body) {
		if err := directory.CompareAndPublish(ctx, name, existing, body); err != nil {
			return "", fmt.Errorf("publish upgrade journal file %s: %w", name, err)
		}
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

// checkJournalFileSize refuses a journal file that a later read cannot read,
// because each read stops at maxJournalFileBytes. The convert step writes the
// team-row snapshot before the first conversion, so a snapshot over the limit
// refuses before any team row changes, and the operation can still roll back.
func checkJournalFileSize(name string, size int) error {
	if size > maxJournalFileBytes {
		return fmt.Errorf("upgrade journal file %s is %d bytes, more than the limit of %d bytes", name, size, maxJournalFileBytes)
	}
	return nil
}

// publishJSON publishes a journal file and binds its digest. A later call
// with other content fails, because the binding keeps the first digest.
func publishJSON(ctx context.Context, operation *Operation, name, binding string, value any) (string, error) {
	digest, err := writeJSON(ctx, operation, name, value)
	if err != nil {
		return "", err
	}
	bound, err := operation.Bind(ctx, binding, digest)
	if err != nil {
		return "", err
	}
	if bound != digest {
		return "", fmt.Errorf("upgrade journal file %s differs from its binding", name)
	}
	return digest, nil
}

// readJournalFile reads a journal file and checks its digest.
func readJournalFile(operation *Operation, name, digest string) ([]byte, error) {
	body, err := operation.Directory().ReadFile(name, maxJournalFileBytes)
	if err != nil {
		return nil, fmt.Errorf("read upgrade journal file %s: %w", name, err)
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != digest {
		return nil, fmt.Errorf("upgrade journal file %s differs from its binding", name)
	}
	return body, nil
}

// readBoundJSON reads a journal file whose digest a binding holds.
func readBoundJSON(operation *Operation, name, binding string, value any) error {
	digest, ok := operation.journal.progress.Bindings[binding]
	if !ok {
		return fmt.Errorf("the upgrade journal has no binding %s", binding)
	}
	body, err := readJournalFile(operation, name, digest)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, value)
}

// scratchDirectory makes a private scratch directory in the operation
// directory. The cleanup removes it.
func scratchDirectory(operation *Operation) (string, func(), error) {
	scratch, err := os.MkdirTemp(operation.DirectoryPath(), "scratch-")
	if err != nil {
		return "", nil, err
	}
	return scratch, func() { _ = os.RemoveAll(scratch) }, nil
}
