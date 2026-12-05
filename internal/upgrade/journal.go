package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"

	"github.com/agentstation/starmap/pkg/productfiles"
)

// The journal uses the private-directory rules of catalog.RuntimeMigration:
// the operator selects an absolute root outside the stores, the host directory
// is a fixed child of that root, and each operation directory is the hex
// SHA-256 of its operation ID. Each record is published by compare-and-publish,
// and every open recovers abandoned publications first.
const (
	journalVersion      = 1
	journalHost         = "starport-upgrade"
	journalBindingFile  = "operation.json"
	journalProgressFile = "progress.json"
	maxBindingBytes     = 1 << 20
	maxProgressBytes    = 4 << 20
)

// binding is written once when an operation starts. It never changes.
type binding struct {
	Version     int               `json:"version"`
	OperationID string            `json:"operation_id"`
	PathID      string            `json:"path_id"`
	Source      Fingerprint       `json:"source"`
	Flags       map[string]string `json:"flags"`
}

// progress holds the step results and the bound values. Each change replaces
// the previous bytes by compare-and-publish.
type progress struct {
	Version  int               `json:"version"`
	Status   Status            `json:"status"`
	Steps    []StepResult      `json:"steps"`
	Bindings map[string]string `json:"bindings"`
}

func (p progress) clone() progress {
	p.Steps = slices.Clone(p.Steps)
	for index := range p.Steps {
		p.Steps[index].Evidence = maps.Clone(p.Steps[index].Evidence)
	}
	p.Bindings = maps.Clone(p.Bindings)
	return p
}

type journal struct {
	dir      *productfiles.Directory
	path     string
	binding  binding
	progress progress
	// published is the current progress.json bytes. Nil means absent.
	published []byte
}

func operationDirectoryName(operationID string) string {
	sum := sha256.Sum256([]byte(operationID))
	return hex.EncodeToString(sum[:])
}

// openJournal opens the journal of an operation. It returns nil and no error
// when the operation has no binding. It creates no directory.
func openJournal(ctx context.Context, root, operationID string) (*journal, error) {
	directory, err := productfiles.ExistingDirectory(root)
	if err == nil {
		directory, err = directory.ExistingChild(journalHost)
	}
	if err == nil {
		directory, err = directory.ExistingChild(operationDirectoryName(operationID))
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open upgrade journal: %w", err)
	}
	if err := directory.RecoverPublications(ctx); err != nil {
		return nil, fmt.Errorf("recover upgrade journal: %w", err)
	}
	encoded, err := directory.ReadFile(journalBindingFile, maxBindingBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read upgrade journal: %w", err)
	}
	var bound binding
	if err := json.Unmarshal(encoded, &bound, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("decode upgrade journal binding: %w", err)
	}
	if bound.Version != journalVersion || bound.OperationID != operationID || bound.PathID == "" {
		return nil, fmt.Errorf("upgrade journal binding does not match operation %q", operationID)
	}
	if err := bound.Source.Validate(); err != nil {
		return nil, fmt.Errorf("upgrade journal binding: %w", err)
	}
	if bound.Flags == nil {
		bound.Flags = map[string]string{}
	}
	opened := &journal{dir: directory, path: journalPath(root, operationID), binding: bound}
	if err := opened.load(); err != nil {
		return nil, err
	}
	return opened, nil
}

// createJournal creates the operation directory and publishes its binding.
// It fails when another process published a binding first.
func createJournal(ctx context.Context, root string, bound binding) (*journal, error) {
	directory, err := productfiles.NewDirectory(root)
	if err == nil {
		directory, err = directory.Child(journalHost)
	}
	if err == nil {
		directory, err = directory.Child(operationDirectoryName(bound.OperationID))
	}
	if err != nil {
		return nil, fmt.Errorf("create upgrade journal: %w", err)
	}
	if err := directory.RecoverPublications(ctx); err != nil {
		return nil, fmt.Errorf("recover upgrade journal: %w", err)
	}
	encoded, err := json.Marshal(bound, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	if err := directory.CompareAndPublish(ctx, journalBindingFile, nil, encoded); err != nil {
		return nil, fmt.Errorf("publish upgrade journal binding: %w", err)
	}
	created := &journal{dir: directory, path: journalPath(root, bound.OperationID), binding: bound}
	if err := created.load(); err != nil {
		return nil, err
	}
	return created, nil
}

func journalPath(root, operationID string) string {
	return filepath.Join(root, journalHost, operationDirectoryName(operationID))
}

func (j *journal) load() error {
	encoded, err := j.dir.ReadFile(journalProgressFile, maxProgressBytes)
	if errors.Is(err, fs.ErrNotExist) {
		j.progress = progress{Version: journalVersion, Status: StatusRunning}
		j.published = nil
		return nil
	}
	if err != nil {
		return fmt.Errorf("read upgrade journal progress: %w", err)
	}
	var loaded progress
	if err := json.Unmarshal(encoded, &loaded, json.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("decode upgrade journal progress: %w", err)
	}
	if loaded.Version != journalVersion {
		return fmt.Errorf("upgrade journal progress has version %d", loaded.Version)
	}
	switch loaded.Status {
	case StatusRunning, StatusCompleted, StatusRolledBack:
	default:
		return fmt.Errorf("upgrade journal progress has unknown status %q", loaded.Status)
	}
	for _, step := range loaded.Steps {
		if step.State != StepDone && step.State != StepRefused {
			return fmt.Errorf("upgrade journal step %q has state %q", step.Name, step.State)
		}
	}
	j.progress, j.published = loaded, encoded
	return nil
}

// update applies change to a copy of the progress and publishes it. The
// publication compares the previous bytes, so a concurrent writer fails.
func (j *journal) update(ctx context.Context, change func(*progress)) error {
	next := j.progress.clone()
	change(&next)
	encoded, err := json.Marshal(next, json.Deterministic(true))
	if err != nil {
		return err
	}
	if err := j.dir.CompareAndPublish(ctx, journalProgressFile, j.published, encoded); err != nil {
		return fmt.Errorf("publish upgrade journal progress: %w", err)
	}
	j.progress, j.published = next, encoded
	return nil
}

// record writes the result of the step at index. The journal keeps results in
// path order: a result replaces the entry at its index or follows the last entry.
func (j *journal) record(ctx context.Context, index int, result StepResult) error {
	steps := j.progress.Steps
	switch {
	case index < len(steps) && steps[index].Name == result.Name:
	case index == len(steps):
	default:
		return fmt.Errorf("%w: step %s is out of path order", ErrJournalMismatch, result.Name)
	}
	return j.update(ctx, func(p *progress) {
		if index < len(p.Steps) {
			p.Steps[index] = result
			p.Steps = p.Steps[:index+1]
			return
		}
		p.Steps = append(p.Steps, result)
	})
}

func (j *journal) step(name string) (StepResult, bool) {
	for _, step := range j.progress.Steps {
		if step.Name == name {
			return step, true
		}
	}
	return StepResult{}, false
}

func (j *journal) doneCount() int {
	count := 0
	for _, step := range j.progress.Steps {
		if step.State == StepDone {
			count++
		}
	}
	return count
}

func (j *journal) steps() []StepResult {
	return j.progress.clone().Steps
}
