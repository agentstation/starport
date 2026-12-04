package upgrade

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	childDirEnv   = "STARPORT_UPGRADE_TEST_CHILD_DIR"
	childPointEnv = "STARPORT_UPGRADE_TEST_CHILD_POINT"
	childExitCode = 7
	testPathID    = "test-path"
	testOperation = "upgrade-2026-12-02"
)

var (
	baseSource       = Fingerprint{Migrations: []string{"0002", "0001"}, Recovery: RecoveryAbsent}
	rolledBackSource = Fingerprint{Migrations: []string{"0001", "0002"}, Recovery: RecoveryClosedInitial}
	testFlags        = map[string]string{"mode": "test"}
	crashPoints      = []string{"applied:fence", "recorded:fence", "applied:convert", "recorded:convert", "applied:commit", "recorded:commit"}
)

// TestMain runs the child side of the kill tests. The child runs one
// operation and exits at the named checkpoint, the same as a killed process.
func TestMain(m *testing.M) {
	if dir := os.Getenv(childDirEnv); dir != "" {
		os.Exit(runChild(dir, os.Getenv(childPointEnv)))
	}
	os.Exit(m.Run())
}

func runChild(dir, point string) int {
	store := fakeStore{path: filepath.Join(dir, "store.json")}
	runner := store.runner()
	runner.crash = func(reached string) {
		if reached == point {
			os.Exit(childExitCode)
		}
	}
	if _, err := runner.Run(context.Background(), store.request(dir, testOperation, testFlags)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 3
}

// fakeStore is a file-backed store, so a child process and the test share it.
type fakeStore struct{ path string }

type fakeState struct {
	Source Fingerprint       `json:"source"`
	Values map[string]string `json:"values"`
	Log    []string          `json:"log"`
}

func newFakeStore(t *testing.T, dir string, source Fingerprint) fakeStore {
	t.Helper()
	store := fakeStore{path: filepath.Join(dir, "store.json")}
	if err := store.save(fakeState{Source: source, Values: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	return store
}

func (s fakeStore) load() (fakeState, error) {
	encoded, err := os.ReadFile(s.path)
	if err != nil {
		return fakeState{}, err
	}
	var state fakeState
	if err := json.Unmarshal(encoded, &state); err != nil {
		return fakeState{}, err
	}
	if state.Values == nil {
		state.Values = map[string]string{}
	}
	return state, nil
}

func (s fakeStore) save(state fakeState) error {
	encoded, err := json.Marshal(state, json.Deterministic(true))
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, encoded, 0o600)
}

func (s fakeStore) change(apply func(*fakeState)) error {
	state, err := s.load()
	if err != nil {
		return err
	}
	apply(&state)
	return s.save(state)
}

func (s fakeStore) observe(context.Context) (Fingerprint, error) {
	state, err := s.load()
	return state.Source, err
}

func (s fakeStore) request(dir, operation string, flags map[string]string) Request {
	return Request{OperationID: operation, JournalRoot: filepath.Join(dir, "journal"), Flags: flags}
}

// valueStep is done when the store holds its value. Apply writes the value
// and appends the step name to the store log, so a repeated Apply shows.
func (s fakeStore) valueStep(name string, value func(context.Context, *Operation) (string, error), effect func(*fakeState)) Step {
	return Step{
		Name: name,
		Inspect: func(_ context.Context, _ *Operation) (Inspection, error) {
			state, err := s.load()
			if err != nil {
				return Inspection{}, err
			}
			if name == "commit" && state.Values["block"] == "yes" {
				return Inspection{State: StepRefused, Reason: "the store is blocked"}, nil
			}
			if recorded := state.Values[name]; recorded != "" {
				return Inspection{State: StepDone, Evidence: map[string]string{name: recorded}}, nil
			}
			return Inspection{State: StepPending}, nil
		},
		Apply: func(ctx context.Context, operation *Operation) (map[string]string, error) {
			written, err := value(ctx, operation)
			if err != nil {
				return nil, err
			}
			err = s.change(func(state *fakeState) {
				state.Values[name] = written
				state.Log = append(state.Log, name)
				if effect != nil {
					effect(state)
				}
			})
			return map[string]string{name: written}, err
		},
		Verify: func(_ context.Context, _ *Operation, evidence map[string]string) error {
			state, err := s.load()
			if err != nil {
				return err
			}
			if state.Values[name] == "" || state.Values[name] != evidence[name] {
				return fmt.Errorf("step %s: store value %q, evidence %q", name, state.Values[name], evidence[name])
			}
			return nil
		},
	}
}

func constant(value string) func(context.Context, *Operation) (string, error) {
	return func(context.Context, *Operation) (string, error) { return value, nil }
}

// path returns a three-step path. The first step changes no fingerprint
// field. The second step binds its time and changes the migration set.
// The third step is the commit step.
func (s fakeStore) upgradePath() Path {
	return Path{
		ID:      testPathID,
		Sources: []Fingerprint{baseSource, rolledBackSource},
		Steps: []Step{
			s.valueStep("fence", constant("fenced"), nil),
			s.valueStep("convert", func(ctx context.Context, operation *Operation) (string, error) {
				bound, err := operation.Bind(ctx, "converted_at", strconv.FormatInt(time.Now().UnixNano(), 10))
				return "converted@" + bound, err
			}, func(state *fakeState) {
				if !slices.Contains(state.Source.Migrations, "0008") {
					state.Source.Migrations = append(state.Source.Migrations, "0008")
				}
			}),
			s.valueStep("commit", constant("committed"), nil),
		},
		Rollback: func(context.Context, *Operation) error {
			return s.change(func(state *fakeState) {
				delete(state.Values, "fence")
				delete(state.Values, "convert")
				state.Source = rolledBackSource
				state.Log = append(state.Log, "rollback")
			})
		},
		Commit: "commit",
	}
}

func (s fakeStore) runner() *Runner {
	registry, err := NewRegistry(s.upgradePath())
	if err != nil {
		panic(err)
	}
	runner, err := NewRunner(registry, s.observe)
	if err != nil {
		panic(err)
	}
	return runner
}

type crashSignal struct{ point string }

// runUntil runs in this process and stops at the named checkpoint.
func runUntil(t *testing.T, runner *Runner, run func() (Result, error), point string) {
	t.Helper()
	runner.crash = func(reached string) {
		if reached == point {
			panic(crashSignal{point})
		}
	}
	defer func() {
		runner.crash = nil
		recovered := recover()
		if signal, ok := recovered.(crashSignal); !ok || signal.point != point {
			t.Fatalf("run did not stop at %s: %v", point, recovered)
		}
	}()
	_, err := run()
	t.Fatalf("run returned before %s: %v", point, err)
}

type endState struct {
	Store  fakeState
	Result Result
}

// normalizedEnd replaces the bound conversion time, which differs per run.
func normalizedEnd(t *testing.T, store fakeStore, result Result, root string) endState {
	t.Helper()
	opened, err := openJournal(t.Context(), root, result.OperationID)
	if err != nil || opened == nil {
		t.Fatalf("open journal: %v", err)
	}
	bound := opened.progress.Bindings["converted_at"]
	if bound == "" {
		t.Fatal("journal has no bound conversion time")
	}
	state, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if state.Values["convert"] != "converted@"+bound {
		t.Fatalf("store conversion %q does not use the journal binding %q", state.Values["convert"], bound)
	}
	state.Values["convert"] = "converted@<bound>"
	result.JournalDirectory = ""
	for index := range result.Steps {
		for name, value := range result.Steps[index].Evidence {
			result.Steps[index].Evidence[name] = strings.ReplaceAll(value, bound, "<bound>")
		}
	}
	return endState{Store: state, Result: result}
}

func TestRunnerCompletesPath(t *testing.T) {
	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	request := store.request(dir, testOperation, testFlags)
	result, err := store.runner().Run(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusCompleted || result.PathID != testPathID || len(result.Steps) != 3 {
		t.Fatalf("result = %+v", result)
	}
	wantDir := filepath.Join(request.JournalRoot, "starport-upgrade", operationDirectoryName(testOperation))
	if result.JournalDirectory != wantDir {
		t.Fatalf("journal directory = %q, want %q", result.JournalDirectory, wantDir)
	}
	again, err := store.runner().Run(t.Context(), request)
	if err != nil || again.Status != StatusCompleted {
		t.Fatalf("rerun of a completed operation = %+v, %v", again, err)
	}
	state, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(state.Log, []string{"fence", "convert", "commit"}) {
		t.Fatalf("apply log = %v", state.Log)
	}
}

// TestRunnerResumesAfterKillAtEachStep kills a child process after each
// step's Apply and Verify (before the journal record) and after each journal
// record. A resume in this process must reach the end state of an
// uninterrupted run, with no repeated Apply.
func TestRunnerResumesAfterKillAtEachStep(t *testing.T) {
	referenceDir := t.TempDir()
	referenceStore := newFakeStore(t, referenceDir, baseSource)
	referenceRequest := referenceStore.request(referenceDir, testOperation, testFlags)
	referenceResult, err := referenceStore.runner().Run(t.Context(), referenceRequest)
	if err != nil {
		t.Fatal(err)
	}
	reference := normalizedEnd(t, referenceStore, referenceResult, referenceRequest.JournalRoot)

	for _, point := range crashPoints {
		t.Run(point, func(t *testing.T) {
			dir := t.TempDir()
			store := newFakeStore(t, dir, baseSource)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			child := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
			child.Env = append(os.Environ(), childDirEnv+"="+dir, childPointEnv+"="+point)
			output, err := child.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != childExitCode {
				t.Fatalf("child did not exit at %s: %v\n%s", point, err, output)
			}
			request := store.request(dir, testOperation, testFlags)
			result, err := store.runner().Run(t.Context(), request)
			if err != nil {
				t.Fatalf("resume after kill at %s: %v", point, err)
			}
			got := normalizedEnd(t, store, result, request.JournalRoot)
			if fmt.Sprint(got) != fmt.Sprint(reference) {
				t.Fatalf("end state after kill at %s:\n got %+v\nwant %+v", point, got, reference)
			}
		})
	}
}

func TestRunnerRefusesChangedFlagsOnResume(t *testing.T) {
	for _, flags := range []map[string]string{nil, {"mode": "other"}, {"mode": "test", "extra": "1"}} {
		t.Run(fmt.Sprint(flags), func(t *testing.T) {
			dir := t.TempDir()
			store := newFakeStore(t, dir, baseSource)
			runner := store.runner()
			request := store.request(dir, testOperation, testFlags)
			runUntil(t, runner, func() (Result, error) { return runner.Run(t.Context(), request) }, "recorded:fence")
			before, err := store.load()
			if err != nil {
				t.Fatal(err)
			}
			_, err = store.runner().Run(t.Context(), store.request(dir, testOperation, flags))
			if !errors.Is(err, ErrFlagsChanged) {
				t.Fatalf("resume with flags %v: %v, want ErrFlagsChanged", flags, err)
			}
			after, err := store.load()
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(before) != fmt.Sprint(after) {
				t.Fatalf("refused resume changed the store: %+v -> %+v", before, after)
			}
		})
	}
}

func TestRunnerRefusesChangedFingerprintBeforeFirstStep(t *testing.T) {
	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	runner := store.runner()
	request := store.request(dir, testOperation, testFlags)
	runUntil(t, runner, func() (Result, error) { return runner.Run(t.Context(), request) }, "applied:fence")
	if err := store.change(func(state *fakeState) { state.Source.Namespaced = true }); err != nil {
		t.Fatal(err)
	}
	if _, err := store.runner().Run(t.Context(), request); !errors.Is(err, ErrFingerprintChanged) {
		t.Fatalf("resume after a fingerprint change = %v, want ErrFingerprintChanged", err)
	}
	if err := store.change(func(state *fakeState) { state.Source.Namespaced = false }); err != nil {
		t.Fatal(err)
	}
	if result, err := store.runner().Run(t.Context(), request); err != nil || result.Status != StatusCompleted {
		t.Fatalf("resume with the journal fingerprint = %+v, %v", result, err)
	}
}

func TestRunnerRefusesStoreThatDivergesFromJournal(t *testing.T) {
	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	runner := store.runner()
	request := store.request(dir, testOperation, testFlags)
	runUntil(t, runner, func() (Result, error) { return runner.Run(t.Context(), request) }, "recorded:convert")

	if err := store.change(func(state *fakeState) { state.Values["convert"] = "converted@other" }); err != nil {
		t.Fatal(err)
	}
	if _, err := store.runner().Run(t.Context(), request); !errors.Is(err, ErrJournalMismatch) {
		t.Fatalf("resume with changed evidence = %v, want ErrJournalMismatch", err)
	}
	if err := store.change(func(state *fakeState) { delete(state.Values, "convert") }); err != nil {
		t.Fatal(err)
	}
	if _, err := store.runner().Run(t.Context(), request); !errors.Is(err, ErrJournalMismatch) {
		t.Fatalf("resume with a removed step result = %v, want ErrJournalMismatch", err)
	}
}

func TestRunnerRefusesUnknownFingerprintWithoutWrites(t *testing.T) {
	for name, source := range map[string]Fingerprint{
		"other migrations": {Migrations: []string{"0001"}, Recovery: RecoveryAbsent},
		"namespaced":       {Migrations: []string{"0001", "0002"}, Recovery: RecoveryAbsent, Namespaced: true},
		"other recovery":   {Migrations: []string{"0001", "0002"}, Recovery: RecoveryOther},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			store := newFakeStore(t, dir, source)
			before, err := os.ReadFile(store.path)
			if err != nil {
				t.Fatal(err)
			}
			request := store.request(dir, testOperation, testFlags)
			_, err = store.runner().Run(t.Context(), request)
			if !errors.Is(err, ErrUnknownFingerprint) || !strings.Contains(err.Error(), source.Digest()) {
				t.Fatalf("run = %v, want ErrUnknownFingerprint with digest %s", err, source.Digest())
			}
			after, err := os.ReadFile(store.path)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatalf("refused run changed the store:\n%s\n%s", before, after)
			}
			if _, err := os.Lstat(request.JournalRoot); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refused run created the journal root: %v", err)
			}
		})
	}
}

func TestRunnerStopsAtFirstRefusalAndRecordsIt(t *testing.T) {
	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	if err := store.change(func(state *fakeState) { state.Values["block"] = "yes" }); err != nil {
		t.Fatal(err)
	}
	request := store.request(dir, testOperation, testFlags)
	result, err := store.runner().Run(t.Context(), request)
	if !errors.Is(err, ErrStepRefused) || !strings.Contains(err.Error(), "the store is blocked") {
		t.Fatalf("run = %v, want ErrStepRefused", err)
	}
	if result.Status != StatusRunning || len(result.Steps) != 3 || result.Steps[2].State != StepRefused || result.Steps[2].Reason != "the store is blocked" {
		t.Fatalf("result after refusal = %+v", result)
	}
	if err := store.change(func(state *fakeState) { delete(state.Values, "block") }); err != nil {
		t.Fatal(err)
	}
	result, err = store.runner().Run(t.Context(), request)
	if err != nil || result.Status != StatusCompleted || result.Steps[2].State != StepDone {
		t.Fatalf("rerun after the refusal cleared = %+v, %v", result, err)
	}
	state, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(state.Log, []string{"fence", "convert", "commit"}) {
		t.Fatalf("apply log = %v", state.Log)
	}
}

func TestRollbackClosesOperation(t *testing.T) {
	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	runner := store.runner()
	request := store.request(dir, testOperation, testFlags)
	runUntil(t, runner, func() (Result, error) { return runner.Run(t.Context(), request) }, "recorded:convert")

	result, err := store.runner().Rollback(t.Context(), request)
	if err != nil || result.Status != StatusRolledBack {
		t.Fatalf("rollback = %+v, %v", result, err)
	}
	state, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if !state.Source.Equal(rolledBackSource) || state.Values["convert"] != "" {
		t.Fatalf("store after rollback = %+v", state)
	}
	if again, err := store.runner().Rollback(t.Context(), request); err != nil || again.Status != StatusRolledBack {
		t.Fatalf("second rollback = %+v, %v", again, err)
	}
	for _, resume := range []Request{request, store.request(dir, testOperation, nil)} {
		_, err = store.runner().Run(t.Context(), resume)
		if !errors.Is(err, ErrRolledBack) || !strings.Contains(err.Error(), "new operation ID") {
			t.Fatalf("resume of a rolled-back operation with flags %v = %v, want ErrRolledBack that names a new operation ID", resume.Flags, err)
		}
	}
}

func TestRollbackInterruptedBeforeRecordRunsAgain(t *testing.T) {
	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	runner := store.runner()
	request := store.request(dir, testOperation, testFlags)
	runUntil(t, runner, func() (Result, error) { return runner.Run(t.Context(), request) }, "recorded:fence")
	runUntil(t, runner, func() (Result, error) { return runner.Rollback(t.Context(), request) }, "rolled-back")
	result, err := store.runner().Rollback(t.Context(), request)
	if err != nil || result.Status != StatusRolledBack {
		t.Fatalf("rollback retry = %+v, %v", result, err)
	}
}

func TestRollbackRefusesAfterCommit(t *testing.T) {
	for _, point := range []string{"applied:commit", "recorded:commit", "completed"} {
		t.Run(point, func(t *testing.T) {
			dir := t.TempDir()
			store := newFakeStore(t, dir, baseSource)
			runner := store.runner()
			request := store.request(dir, testOperation, testFlags)
			if point == "completed" {
				if _, err := runner.Run(t.Context(), request); err != nil {
					t.Fatal(err)
				}
			} else {
				runUntil(t, runner, func() (Result, error) { return runner.Run(t.Context(), request) }, point)
			}
			before, err := os.ReadFile(store.path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.runner().Rollback(t.Context(), request); !errors.Is(err, ErrRollbackClosed) {
				t.Fatalf("rollback after %s = %v, want ErrRollbackClosed", point, err)
			}
			after, err := os.ReadFile(store.path)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatal("refused rollback changed the store")
			}
		})
	}
}

func TestRollbackRefusesUnknownOperation(t *testing.T) {
	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	if _, err := store.runner().Rollback(t.Context(), store.request(dir, testOperation, nil)); !errors.Is(err, ErrNoOperation) {
		t.Fatalf("rollback without a journal = %v, want ErrNoOperation", err)
	}
}

// TestPathAcceptsEachDeclaredFingerprint shows that one path selects from
// more than one source fingerprint. After a rollback, the stores show the
// second fingerprint, and a new operation ID selects the same path.
func TestPathAcceptsEachDeclaredFingerprint(t *testing.T) {
	for _, source := range []Fingerprint{baseSource, rolledBackSource} {
		dir := t.TempDir()
		store := newFakeStore(t, dir, source)
		result, err := store.runner().Run(t.Context(), store.request(dir, testOperation, testFlags))
		if err != nil || result.PathID != testPathID || result.Status != StatusCompleted {
			t.Fatalf("run from %+v = %+v, %v", source, result, err)
		}
	}

	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	runner := store.runner()
	first := store.request(dir, "upgrade-first", testFlags)
	runUntil(t, runner, func() (Result, error) { return runner.Run(t.Context(), first) }, "recorded:convert")
	if _, err := runner.Rollback(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	result, err := store.runner().Run(t.Context(), store.request(dir, "upgrade-second", testFlags))
	if err != nil || result.PathID != testPathID || result.Status != StatusCompleted {
		t.Fatalf("new operation after rollback = %+v, %v", result, err)
	}
	opened, err := openJournal(t.Context(), first.JournalRoot, "upgrade-second")
	if err != nil || opened == nil || !opened.binding.Source.Equal(rolledBackSource) {
		t.Fatalf("second operation binding = %+v, %v", opened, err)
	}
}

func TestRunnerRefusesRemovedPath(t *testing.T) {
	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	runner := store.runner()
	request := store.request(dir, testOperation, testFlags)
	runUntil(t, runner, func() (Result, error) { return runner.Run(t.Context(), request) }, "recorded:fence")
	other := store.upgradePath()
	other.ID = "other-path"
	registry, err := NewRegistry(other)
	if err != nil {
		t.Fatal(err)
	}
	replaced, err := NewRunner(registry, store.observe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := replaced.Run(t.Context(), request); !errors.Is(err, ErrPathRemoved) {
		t.Fatalf("resume without the journal's path = %v, want ErrPathRemoved", err)
	}
}

func TestBindKeepsFirstValue(t *testing.T) {
	dir := t.TempDir()
	store := newFakeStore(t, dir, baseSource)
	runner := store.runner()
	request := store.request(dir, testOperation, testFlags)
	runUntil(t, runner, func() (Result, error) { return runner.Run(t.Context(), request) }, "recorded:fence")
	opened, err := openJournal(t.Context(), request.JournalRoot, testOperation)
	if err != nil {
		t.Fatal(err)
	}
	operation := &Operation{path: store.upgradePath(), journal: opened}
	if got, err := operation.Bind(t.Context(), "converted_at", "first"); err != nil || got != "first" {
		t.Fatalf("first bind = %q, %v", got, err)
	}
	reopened, err := openJournal(t.Context(), request.JournalRoot, testOperation)
	if err != nil {
		t.Fatal(err)
	}
	operation = &Operation{path: store.upgradePath(), journal: reopened}
	if got, err := operation.Bind(t.Context(), "converted_at", "second"); err != nil || got != "first" {
		t.Fatalf("second bind = %q, %v, want the first value", got, err)
	}
	if _, err := operation.Bind(t.Context(), "bad name", "x"); err == nil {
		t.Fatal("bind accepted an invalid name")
	}
}

func TestRequestValidation(t *testing.T) {
	root := t.TempDir()
	for name, request := range map[string]Request{
		"empty ID":       {OperationID: "", JournalRoot: root},
		"blank ID":       {OperationID: "   ", JournalRoot: root},
		"control ID":     {OperationID: "a\nb", JournalRoot: root},
		"long ID":        {OperationID: strings.Repeat("a", 129), JournalRoot: root},
		"relative root":  {OperationID: "op", JournalRoot: "journal"},
		"unclean root":   {OperationID: "op", JournalRoot: root + "/../x"},
		"empty flag":     {OperationID: "op", JournalRoot: root, Flags: map[string]string{"": "x"}},
		"control flag":   {OperationID: "op", JournalRoot: root, Flags: map[string]string{"a": "x\ty"}},
		"oversized flag": {OperationID: "op", JournalRoot: root, Flags: map[string]string{"a": strings.Repeat("x", maxFlagValueBytes+1)}},
	} {
		if err := request.Validate(); err == nil {
			t.Errorf("%s: request was accepted", name)
		}
	}
	if err := (Request{OperationID: strings.Repeat("a", 128), JournalRoot: root}).Validate(); err != nil {
		t.Fatalf("valid request: %v", err)
	}
}

func TestRegistryValidation(t *testing.T) {
	store := fakeStore{path: filepath.Join(t.TempDir(), "store.json")}
	valid := store.upgradePath()
	cases := map[string][]Path{
		"duplicate path ID": {valid, valid},
		"shared fingerprint": {valid, func() Path {
			other := store.upgradePath()
			other.ID = "other"
			other.Sources = []Fingerprint{{Migrations: []string{"0001", "0002"}, Recovery: RecoveryAbsent}}
			return other
		}()},
		"no source": {func() Path { p := store.upgradePath(); p.Sources = nil; return p }()},
		"no step":   {func() Path { p := store.upgradePath(); p.Steps = nil; return p }()},
		"invalid fingerprint": {func() Path {
			p := store.upgradePath()
			p.Sources = []Fingerprint{{Recovery: "unknown"}}
			return p
		}()},
		"repeated step": {func() Path { p := store.upgradePath(); p.Steps = append(p.Steps, p.Steps[0]); return p }()},
		"missing verify": {func() Path {
			p := store.upgradePath()
			p.Steps = slices.Clone(p.Steps)
			p.Steps[1].Verify = nil
			return p
		}()},
		"rollback without commit": {func() Path { p := store.upgradePath(); p.Commit = "absent"; return p }()},
		"invalid path ID":         {func() Path { p := store.upgradePath(); p.ID = "bad id"; return p }()},
	}
	for name, paths := range cases {
		if _, err := NewRegistry(paths...); err == nil {
			t.Errorf("%s: registry was accepted", name)
		}
	}
	if _, err := NewRegistry(valid); err != nil {
		t.Fatalf("valid registry: %v", err)
	}
}

// TestProductionRegistryHoldsV12 pins the SU5 release state: the table holds
// exactly the v1.2 path, and a fingerprint that no path accepts refuses.
func TestProductionRegistryHoldsV12(t *testing.T) {
	registry, err := Registered(Stores{})
	if err != nil {
		t.Fatal(err)
	}
	if len(registry.paths) != 1 || registry.paths[0].ID != V12PathID {
		t.Fatalf("registered paths = %d, want only %s", len(registry.paths), V12PathID)
	}
	if _, err := registry.Select(baseSource); !errors.Is(err, ErrUnknownFingerprint) {
		t.Fatalf("select = %v, want ErrUnknownFingerprint", err)
	}
}

// TestRegisteredValidatesTable shows that the path table that path files
// fill goes through the same validation as NewRegistry.
func TestRegisteredValidatesTable(t *testing.T) {
	saved := registered
	t.Cleanup(func() { registered = saved })
	store := fakeStore{path: filepath.Join(t.TempDir(), "store.json")}
	registered = nil
	registered = append(registered, func(Stores) Path { return store.upgradePath() })
	registry, err := Registered(Stores{})
	if err != nil {
		t.Fatal(err)
	}
	if selected, err := registry.Select(baseSource); err != nil || selected.ID != testPathID {
		t.Fatalf("select = %+v, %v", selected.ID, err)
	}
	registered = append(registered, func(Stores) Path { return store.upgradePath() })
	if _, err := Registered(Stores{}); err == nil {
		t.Fatal("a table with one path registered twice was accepted")
	}
}

func TestFingerprintEqualityIgnoresMigrationOrder(t *testing.T) {
	reordered := Fingerprint{Migrations: []string{"0001", "0002"}, Recovery: RecoveryAbsent}
	if !baseSource.Equal(reordered) || baseSource.Digest() != reordered.Digest() {
		t.Fatal("migration order changed fingerprint equality")
	}
	for _, other := range []Fingerprint{
		{Migrations: []string{"0001"}, Recovery: RecoveryAbsent},
		{Migrations: []string{"0001", "0002"}, Recovery: RecoveryClosedInitial},
		{Migrations: []string{"0001", "0002"}, Recovery: RecoveryAbsent, Namespaced: true},
		{Migrations: []string{"0001", "0002"}, Recovery: RecoveryAbsent, LayoutReceipt: true},
	} {
		if baseSource.Equal(other) || baseSource.Digest() == other.Digest() {
			t.Errorf("fingerprint %+v equals the base source", other)
		}
	}
	if err := (Fingerprint{Migrations: []string{"0001", "0001"}, Recovery: RecoveryAbsent}).Validate(); err == nil {
		t.Fatal("repeated migration name was accepted")
	}
}
