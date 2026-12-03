package upgrade

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"unicode"

	"github.com/agentstation/starmap/pkg/productfiles"
)

// StepState is the result of a step inspection.
type StepState string

const (
	// StepPending means the step has work to apply.
	StepPending StepState = "pending"
	// StepDone means the stores already show the step's end state.
	StepDone StepState = "done"
	// StepRefused means the step cannot run on these stores.
	StepRefused StepState = "refused"
)

// Inspection reports what a step finds on the stores.
type Inspection struct {
	State StepState
	// Evidence is the record of a done step. When it is not nil, a resume
	// requires it to equal the journal's evidence.
	Evidence map[string]string
	// Reason explains a refusal to the operator.
	Reason string
}

func (i Inspection) validate() error {
	switch i.State {
	case StepPending, StepDone:
		return nil
	case StepRefused:
		if strings.TrimSpace(i.Reason) == "" {
			return errors.New("a refusal requires a reason")
		}
		return nil
	default:
		return fmt.Errorf("unknown inspection state %q", i.State)
	}
}

// Step is one idempotent unit of a path.
type Step struct {
	// Name is unique in its path and stable across releases.
	Name string
	// Inspect reads the stores and changes nothing except journal bindings.
	Inspect func(context.Context, *Operation) (Inspection, error)
	// Apply changes the stores and returns the step evidence.
	Apply func(context.Context, *Operation) (map[string]string, error)
	// Verify checks the stores against the evidence before the journal records the step.
	Verify func(context.Context, *Operation, map[string]string) error
}

// Path is one ordered upgrade from the source fingerprints it accepts.
//
// A resume compares the source fingerprint until the journal records the
// first step as done. The first step must therefore change no fingerprint
// field, or a process exit after its Apply blocks every resume.
type Path struct {
	// ID is unique in the registry and stable across releases.
	ID string
	// Sources are the fingerprints that select this path.
	Sources []Fingerprint
	// Steps run in order.
	Steps []Step
	// Rollback reverses the applied steps before Commit. It must be idempotent.
	// A nil Rollback means the path cannot roll back.
	Rollback func(context.Context, *Operation) error
	// Commit names the step after which Rollback refuses.
	Commit string
	// DryRun plans the path on the stores and changes no store. It may write
	// only below scratch, a private directory that the runner removes. Nil
	// means the path has no dry run.
	DryRun func(ctx context.Context, operationID, scratch string) (Plan, error)
	// Finish removes the source records that a completed operation replaced.
	// It must be idempotent. Nil means the path has nothing to finish.
	Finish func(context.Context, *Operation) (FinishResult, error)
}

// Accepts reports whether the path accepts the fingerprint.
func (p Path) Accepts(source Fingerprint) bool {
	for _, accepted := range p.Sources {
		if accepted.Equal(source) {
			return true
		}
	}
	return false
}

func (p Path) step(name string) (Step, bool) {
	for _, step := range p.Steps {
		if step.Name == name {
			return step, true
		}
	}
	return Step{}, false
}

func validName(name string) bool {
	return name != "" && len(name) <= 64 && !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == ':'
	})
}

func (p Path) validate() error {
	if !validName(p.ID) {
		return fmt.Errorf("upgrade path ID %q is invalid", p.ID)
	}
	if len(p.Sources) == 0 || len(p.Steps) == 0 {
		return fmt.Errorf("upgrade path %s requires a source fingerprint and a step", p.ID)
	}
	for _, source := range p.Sources {
		if err := source.Validate(); err != nil {
			return fmt.Errorf("upgrade path %s: %w", p.ID, err)
		}
	}
	names := make(map[string]bool, len(p.Steps))
	for _, step := range p.Steps {
		if !validName(step.Name) || names[step.Name] {
			return fmt.Errorf("upgrade path %s has an invalid or repeated step name %q", p.ID, step.Name)
		}
		if step.Inspect == nil || step.Apply == nil || step.Verify == nil {
			return fmt.Errorf("upgrade path %s step %s requires Inspect, Apply, and Verify", p.ID, step.Name)
		}
		names[step.Name] = true
	}
	if p.Rollback != nil && !names[p.Commit] {
		return fmt.Errorf("upgrade path %s requires a commit step for its rollback", p.ID)
	}
	return nil
}

// Registry holds the paths of one release.
type Registry struct {
	paths []Path
}

// NewRegistry validates paths. Each path ID is unique, and each source
// fingerprint selects at most one path.
func NewRegistry(paths ...Path) (*Registry, error) {
	registry := &Registry{}
	for _, path := range paths {
		if err := path.validate(); err != nil {
			return nil, err
		}
		if _, ok := registry.Lookup(path.ID); ok {
			return nil, fmt.Errorf("upgrade path %s is registered twice", path.ID)
		}
		for _, source := range path.Sources {
			if other, err := registry.Select(source); err == nil {
				return nil, fmt.Errorf("upgrade paths %s and %s accept the same fingerprint", other.ID, path.ID)
			}
		}
		registry.paths = append(registry.paths, path)
	}
	return registry, nil
}

// Select returns the one path that accepts the fingerprint.
func (r *Registry) Select(source Fingerprint) (Path, error) {
	for _, path := range r.paths {
		if path.Accepts(source) {
			return path, nil
		}
	}
	return Path{}, fmt.Errorf("%w: fingerprint %s", ErrUnknownFingerprint, source.Digest())
}

// Lookup returns the path with the ID.
func (r *Registry) Lookup(id string) (Path, bool) {
	for _, path := range r.paths {
		if path.ID == id {
			return path, true
		}
	}
	return Path{}, false
}

// registered is the path table of this release. A path file appends the
// constructor of its path from an init function, and Registered validates the
// table. Removing a path removes its file and its converters.
var registered []func(Stores) Path

// Registered returns the validated path table of this release over the open
// stores. A path step checks the stores when it runs, so a table over empty
// stores still validates.
func Registered(stores Stores) (*Registry, error) {
	paths := make([]Path, 0, len(registered))
	for _, newPath := range registered {
		paths = append(paths, newPath(stores))
	}
	return NewRegistry(paths...)
}

// Operation is the view of one journaled operation that a step receives.
type Operation struct {
	path    Path
	journal *journal
}

// ID returns the operation ID.
func (o *Operation) ID() string { return o.journal.binding.OperationID }

// PathID returns the selected path ID.
func (o *Operation) PathID() string { return o.path.ID }

// Source returns the source fingerprint that the journal binds.
func (o *Operation) Source() Fingerprint { return o.journal.binding.Source }

// Flag returns a bound flag value.
func (o *Operation) Flag(name string) string { return o.journal.binding.Flags[name] }

// Evidence returns the recorded evidence of a done step.
func (o *Operation) Evidence(step string) (map[string]string, bool) {
	result, ok := o.journal.step(step)
	if !ok || result.State != StepDone {
		return nil, false
	}
	return maps.Clone(result.Evidence), true
}

// Bind durably records a named value once and returns the recorded value.
// A later call with any value returns the first value. A step uses it to fix
// an input, such as the conversion time, before its Apply runs.
func (o *Operation) Bind(ctx context.Context, name, value string) (string, error) {
	if !validName(name) || len(value) > maxFlagValueBytes {
		return "", fmt.Errorf("upgrade binding %q is invalid", name)
	}
	if bound, ok := o.journal.progress.Bindings[name]; ok {
		return bound, nil
	}
	err := o.journal.update(ctx, func(p *progress) {
		if p.Bindings == nil {
			p.Bindings = make(map[string]string)
		}
		p.Bindings[name] = value
	})
	if err != nil {
		return "", err
	}
	return o.journal.progress.Bindings[name], nil
}

// Directory returns the private journal directory of this operation.
// A step keeps its large evidence, such as a bundle, in a child of it.
func (o *Operation) Directory() *productfiles.Directory { return o.journal.dir }

// DirectoryPath returns the host path of the private journal directory.
func (o *Operation) DirectoryPath() string { return o.journal.path }

func (o *Operation) result() Result {
	return Result{
		OperationID: o.ID(), PathID: o.path.ID, JournalDirectory: o.journal.path,
		Status: o.journal.progress.Status, Steps: o.journal.steps(),
	}
}
