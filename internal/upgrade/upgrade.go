// Package upgrade owns in-place upgrades of a fenced shared deployment.
//
// It recognizes the source stores by their fingerprint, selects one registered
// path, and runs the ordered steps of that path. A private journal records each
// step result before the next step starts, so a rerun with the same operation
// ID resumes. The package owns no record format. Each record format keeps its
// owner, and that owner exports the converter for its own records.
package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/agentstation/starport/internal/recovery"
)

// ClientName is the connection name of the upgrade tool on each store.
// The fence check requires it on the connection that reads the client lists.
const ClientName = "starport-upgrade"

var (
	// ErrUnknownFingerprint refuses stores that no registered path accepts.
	// The runner writes nothing when it returns this error.
	ErrUnknownFingerprint = errors.New("upgrade source is not a supported release")
	// ErrFingerprintChanged refuses a resume when the stores changed before the first step finished.
	ErrFingerprintChanged = errors.New("upgrade source changed since the operation started")
	// ErrFlagsChanged refuses a resume with flags that differ from the journal.
	ErrFlagsChanged = errors.New("upgrade flags differ from the journal")
	// ErrJournalMismatch refuses a resume when a step that the journal records as done does not inspect as done.
	ErrJournalMismatch = errors.New("upgrade stores differ from the journal")
	// ErrStepRefused reports a step that inspected as refused. A rerun inspects the step again.
	ErrStepRefused = errors.New("upgrade step refused")
	// ErrRolledBack refuses a resume of an operation that a rollback closed.
	ErrRolledBack = errors.New("upgrade operation was rolled back")
	// ErrRollbackClosed refuses a rollback after the path's commit step.
	ErrRollbackClosed = errors.New("upgrade rollback is not available after the commit step")
	// ErrNoOperation refuses a rollback of an operation that has no journal.
	ErrNoOperation = errors.New("upgrade operation has no journal")
	// ErrPathRemoved refuses a resume when this release does not register the journal's path.
	ErrPathRemoved = errors.New("upgrade path is not registered in this release")
)

// RecoveryState is the recovery witness part of a fingerprint.
type RecoveryState string

const (
	// RecoveryAbsent means no catalog_recovery table, or a table with no row.
	RecoveryAbsent RecoveryState = "absent"
	// RecoveryClosedInitial means a closed epoch-1 record: the deployment was never approved.
	RecoveryClosedInitial RecoveryState = "closed_initial"
	// RecoveryOther means any other witness record.
	RecoveryOther RecoveryState = "other"
)

// Fingerprint identifies a source release from the stores alone.
type Fingerprint struct {
	// Migrations is the exact set of names in schema_migrations.
	Migrations []string `json:"migrations"`
	// Recovery is the state of the catalog_recovery witness.
	Recovery RecoveryState `json:"recovery"`
	// Namespaced reports a Valkey key that starts with "{starport:".
	Namespaced bool `json:"namespaced"`
	// LayoutReceipt reports the file store layout receipt.
	LayoutReceipt bool `json:"layout_receipt"`
}

// Validate checks the fingerprint form. It does not decide whether a path accepts it.
func (f Fingerprint) Validate() error {
	switch f.Recovery {
	case RecoveryAbsent, RecoveryClosedInitial, RecoveryOther:
	default:
		return fmt.Errorf("upgrade fingerprint has unknown recovery state %q", f.Recovery)
	}
	seen := make(map[string]bool, len(f.Migrations))
	for _, name := range f.Migrations {
		if name == "" || strings.ContainsFunc(name, unicode.IsControl) || seen[name] {
			return fmt.Errorf("upgrade fingerprint has an empty, invalid, or repeated migration name %q", name)
		}
		seen[name] = true
	}
	return nil
}

// canonical returns the fingerprint with its migration set in sorted order.
func (f Fingerprint) canonical() Fingerprint {
	f.Migrations = slices.Sorted(slices.Values(f.Migrations))
	return f
}

// Equal reports whether two fingerprints name the same store state.
func (f Fingerprint) Equal(other Fingerprint) bool {
	a, b := f.canonical(), other.canonical()
	return slices.Equal(a.Migrations, b.Migrations) && a.Recovery == b.Recovery &&
		a.Namespaced == b.Namespaced && a.LayoutReceipt == b.LayoutReceipt
}

// Digest returns the SHA-256 of the canonical fingerprint encoding.
func (f Fingerprint) Digest() string {
	encoded, err := json.Marshal(f.canonical(), json.Deterministic(true))
	if err != nil {
		panic(fmt.Sprintf("encode upgrade fingerprint: %v", err))
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// Source reads the fingerprint of the selected stores and changes nothing.
type Source func(context.Context) (Fingerprint, error)

// Request selects one upgrade operation.
type Request struct {
	// OperationID is the stable operator ID. A resume uses the same ID.
	OperationID string
	// JournalRoot is the absolute private journal root outside the stores.
	JournalRoot string
	// Flags are the operator choices that a resume must repeat exactly.
	Flags map[string]string
}

const (
	maxFlags          = 32
	maxFlagNameBytes  = 64
	maxFlagValueBytes = 4096
)

// Validate checks the request before any store or journal access.
// The operation ID follows the fenced-operation rule of internal/recovery.
func (r Request) Validate() error {
	if err := (recovery.RestoreOperation{ID: r.OperationID}).Validate(); err != nil {
		return fmt.Errorf("upgrade requires an operation ID of 1–128 bytes without control characters")
	}
	if !filepath.IsAbs(r.JournalRoot) || filepath.Clean(r.JournalRoot) != r.JournalRoot {
		return errors.New("upgrade requires a clean absolute journal directory")
	}
	if len(r.Flags) > maxFlags {
		return fmt.Errorf("upgrade accepts at most %d bound flags", maxFlags)
	}
	for name, value := range r.Flags {
		if name == "" || len(name) > maxFlagNameBytes || strings.ContainsFunc(name, unicode.IsControl) ||
			len(value) > maxFlagValueBytes || strings.ContainsFunc(value, unicode.IsControl) {
			return fmt.Errorf("upgrade flag %q is empty, too long, or has control characters", name)
		}
	}
	return nil
}

// Status is the journal state of an operation.
type Status string

const (
	// StatusRunning means the operation can resume.
	StatusRunning Status = "running"
	// StatusCompleted means every step is done.
	StatusCompleted Status = "completed"
	// StatusRolledBack means a rollback closed the operation. It cannot resume.
	StatusRolledBack Status = "rolled_back"
)

// StepResult is the journal record of one step.
type StepResult struct {
	Name     string            `json:"name"`
	State    StepState         `json:"state"`
	Evidence map[string]string `json:"evidence,omitempty"`
	Reason   string            `json:"reason,omitempty"`
}

// Result reports the journal state of an operation after a call.
type Result struct {
	OperationID      string       `json:"operation_id"`
	PathID           string       `json:"path_id"`
	JournalDirectory string       `json:"journal_directory"`
	Status           Status       `json:"status"`
	Steps            []StepResult `json:"steps"`
}

// Runner runs registered paths against the stores that its source observes.
type Runner struct {
	registry *Registry
	observe  Source
	// crash is a test seam that simulates a process exit at a named point.
	crash func(point string)
}

// NewRunner returns a runner over one registry and one fingerprint source.
func NewRunner(registry *Registry, observe Source) (*Runner, error) {
	if registry == nil || observe == nil {
		return nil, errors.New("upgrade runner requires a path registry and a fingerprint source")
	}
	return &Runner{registry: registry, observe: observe}, nil
}

func (r *Runner) checkpoint(point string) {
	if r.crash != nil {
		r.crash(point)
	}
}

// Run starts or resumes one operation and runs its steps in order.
//
// A new operation observes the source fingerprint and selects the one path
// that accepts it. An unknown fingerprint refuses before any journal write.
// A resume repeats the journal's flags. Until the first step is done, the
// stores must still show the journal's source fingerprint. After that, each
// step that the journal records as done must inspect as done again, with equal
// evidence when the step reports evidence. A step that inspects as done is
// skipped. The runner stops at the first refusal and records it.
func (r *Runner) Run(ctx context.Context, request Request) (Result, error) {
	if err := request.Validate(); err != nil {
		return Result{}, err
	}
	operation, err := r.open(ctx, request)
	if err != nil {
		return Result{}, err
	}
	if operation.journal.progress.Status == StatusCompleted {
		return operation.result(), nil
	}
	for index, step := range operation.path.Steps {
		if err := r.runStep(ctx, operation, index, step); err != nil {
			return operation.result(), err
		}
	}
	if err := operation.journal.update(ctx, func(p *progress) { p.Status = StatusCompleted }); err != nil {
		return operation.result(), err
	}
	return operation.result(), nil
}

// open binds a new operation or reopens a journaled one.
func (r *Runner) open(ctx context.Context, request Request) (*Operation, error) {
	journal, err := openJournal(ctx, request.JournalRoot, request.OperationID)
	if err != nil {
		return nil, err
	}
	created := journal == nil
	if created {
		source, err := r.observe(ctx)
		if err != nil {
			return nil, fmt.Errorf("read upgrade source: %w", err)
		}
		if err := source.Validate(); err != nil {
			return nil, err
		}
		path, err := r.registry.Select(source)
		if err != nil {
			return nil, err
		}
		journal, err = createJournal(ctx, request.JournalRoot, binding{
			Version: journalVersion, OperationID: request.OperationID, PathID: path.ID,
			Source: source.canonical(), Flags: cloneFlags(request.Flags),
		})
		if err != nil {
			return nil, err
		}
	}
	// The terminal state comes first, so any flags get the same guidance.
	if journal.progress.Status == StatusRolledBack {
		return nil, fmt.Errorf("%w: operation %q is closed. Start the upgrade again with a new operation ID", ErrRolledBack, request.OperationID)
	}
	bound := journal.binding
	if !maps.Equal(bound.Flags, cloneFlags(request.Flags)) {
		return nil, fmt.Errorf("%w: rerun with the flags of operation %q", ErrFlagsChanged, request.OperationID)
	}
	path, ok := r.registry.Lookup(bound.PathID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrPathRemoved, bound.PathID)
	}
	operation := &Operation{path: path, journal: journal}
	if !created && journal.progress.Status == StatusRunning && journal.doneCount() == 0 {
		current, err := r.observe(ctx)
		if err != nil {
			return nil, fmt.Errorf("read upgrade source: %w", err)
		}
		if !current.Equal(bound.Source) {
			return nil, fmt.Errorf("%w: fingerprint %s, journal %s", ErrFingerprintChanged, current.Digest(), bound.Source.Digest())
		}
	}
	return operation, nil
}

func (r *Runner) runStep(ctx context.Context, operation *Operation, index int, step Step) error {
	recorded, journaled := operation.journal.step(step.Name)
	inspection, err := step.Inspect(ctx, operation)
	if err != nil {
		return fmt.Errorf("inspect upgrade step %s: %w", step.Name, err)
	}
	if err := inspection.validate(); err != nil {
		return fmt.Errorf("inspect upgrade step %s: %w", step.Name, err)
	}
	if journaled && recorded.State == StepDone {
		if inspection.State != StepDone || (inspection.Evidence != nil && !maps.Equal(inspection.Evidence, recorded.Evidence)) {
			return fmt.Errorf("%w: step %s is done in the journal but inspects as %s", ErrJournalMismatch, step.Name, inspection.State)
		}
		return nil
	}
	var evidence map[string]string
	switch inspection.State {
	case StepRefused:
		refusal := StepResult{Name: step.Name, State: StepRefused, Reason: inspection.Reason}
		if err := operation.journal.record(ctx, index, refusal); err != nil {
			return err
		}
		return fmt.Errorf("%w: %s: %s", ErrStepRefused, step.Name, inspection.Reason)
	case StepDone:
		evidence = inspection.Evidence
	case StepPending:
		evidence, err = step.Apply(ctx, operation)
		if err != nil {
			return fmt.Errorf("apply upgrade step %s: %w", step.Name, err)
		}
	}
	if err := step.Verify(ctx, operation, evidence); err != nil {
		return fmt.Errorf("verify upgrade step %s: %w", step.Name, err)
	}
	r.checkpoint("applied:" + step.Name)
	if err := operation.journal.record(ctx, index, StepResult{Name: step.Name, State: StepDone, Evidence: maps.Clone(evidence)}); err != nil {
		return err
	}
	r.checkpoint("recorded:" + step.Name)
	return nil
}

// Rollback closes a running operation before its path's commit step.
//
// It refuses when the journal records the commit step as done or when the
// commit step inspects as done. It then runs the path's rollback and records
// the terminal rolled-back state. A retry after an interruption runs the
// rollback again, so the path's rollback must be idempotent. A later upgrade
// must use a new operation ID. Rollback does not compare flags.
func (r *Runner) Rollback(ctx context.Context, request Request) (Result, error) {
	request.Flags = nil
	if err := request.Validate(); err != nil {
		return Result{}, err
	}
	journal, err := openJournal(ctx, request.JournalRoot, request.OperationID)
	if err != nil {
		return Result{}, err
	}
	if journal == nil {
		return Result{}, fmt.Errorf("%w: %q", ErrNoOperation, request.OperationID)
	}
	path, ok := r.registry.Lookup(journal.binding.PathID)
	if !ok {
		return Result{}, fmt.Errorf("%w: %q", ErrPathRemoved, journal.binding.PathID)
	}
	operation := &Operation{path: path, journal: journal}
	switch journal.progress.Status {
	case StatusRolledBack:
		return operation.result(), nil
	case StatusCompleted:
		return operation.result(), fmt.Errorf("%w: operation %q is complete", ErrRollbackClosed, request.OperationID)
	}
	if path.Rollback == nil {
		return operation.result(), fmt.Errorf("upgrade path %q has no rollback", path.ID)
	}
	commit, _ := path.step(path.Commit)
	if recorded, ok := journal.step(commit.Name); ok && recorded.State == StepDone {
		return operation.result(), fmt.Errorf("%w: step %s is done", ErrRollbackClosed, commit.Name)
	}
	inspection, err := commit.Inspect(ctx, operation)
	if err != nil {
		return operation.result(), fmt.Errorf("inspect upgrade step %s: %w", commit.Name, err)
	}
	if inspection.State == StepDone {
		return operation.result(), fmt.Errorf("%w: step %s inspects as done", ErrRollbackClosed, commit.Name)
	}
	if err := path.Rollback(ctx, operation); err != nil {
		return operation.result(), fmt.Errorf("roll back upgrade path %s: %w", path.ID, err)
	}
	r.checkpoint("rolled-back")
	if err := journal.update(ctx, func(p *progress) { p.Status = StatusRolledBack }); err != nil {
		return operation.result(), err
	}
	return operation.result(), nil
}

// cloneFlags copies flags so that nil and empty sets compare equal.
func cloneFlags(flags map[string]string) map[string]string {
	copied := make(map[string]string, len(flags))
	maps.Copy(copied, flags)
	return copied
}
