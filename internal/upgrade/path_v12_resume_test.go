package upgrade

import (
	"context"
	"encoding/json/v2"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/storage"
)

// v12ChildEnv holds the JSON v12Child of one child process run.
const v12ChildEnv = "STARPORT_UPGRADE_TEST_V12_CHILD"

// v12ResumePoints are the process exits of the resume test: after each step's
// Apply and Verify (before the journal record), and after its journal record.
// The exit at recorded:approve comes before the runner records the completed
// status.
var v12ResumePoints = []string{
	"applied:" + stepFence, "recorded:" + stepFence,
	"applied:" + stepSQLSchema, "recorded:" + stepSQLSchema,
	"applied:" + stepClosedBoundary, "recorded:" + stepClosedBoundary,
	"applied:" + stepCaptureSource, "recorded:" + stepCaptureSource,
	"applied:" + stepConvert, "recorded:" + stepConvert,
	"applied:" + stepInstallKV, "recorded:" + stepInstallKV,
	"applied:" + stepInstallFiles, "recorded:" + stepInstallFiles,
	"applied:" + stepProof, "recorded:" + stepProof,
	"applied:" + stepApprove, "recorded:" + stepApprove,
}

// v12Child names the stores and the exit point of one child process.
type v12Child struct {
	Postgres  string `json:"postgres"`
	Valkey    string `json:"valkey"`
	Endpoint  string `json:"endpoint"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	Root      string `json:"root"`
	Operation string `json:"operation"`
	Point     string `json:"point"`
}

// TestV12ExitChild is the child side of the v1.2 exit tests. It runs one
// operation and exits the process at the named checkpoint, so no deferred
// call, cleanup, or connection close runs. It skips unless a parent test
// starts it.
func TestV12ExitChild(t *testing.T) {
	encoded := os.Getenv(v12ChildEnv)
	if encoded == "" {
		t.Skip("runs only as the child process of TestRunV12ResumesAfterExitAtEachStep")
	}
	var child v12Child
	if err := json.Unmarshal([]byte(encoded), &child); err != nil {
		t.Fatal(err)
	}
	f := upgradeFixture{
		dir: os.Getenv("STARPORT_UPGRADE_FIXTURE"), postgresURL: child.Postgres, valkeyURL: child.Valkey,
		endpoint: child.Endpoint, accessKey: child.AccessKey, secretKey: child.SecretKey,
		bucket: child.Bucket, prefix: child.Prefix,
	}
	f.masterKey = fixtureMasterKey(t, f.dir)
	h := &v12Harness{f: f, root: child.Root}
	h.open(t)
	h.runner.crash = func(reached string) {
		if reached == child.Point {
			os.Exit(childExitCode)
		}
	}
	result, err := h.run(t, child.Operation)
	t.Fatalf("the child returned before %s: %+v, %v", child.Point, result.Steps, err)
}

// exitAt runs the operation in a child process that exits at the point. The
// harness must not have its stores open, because the fence refuses a second
// tool client.
func (h *v12Harness) exitAt(t *testing.T, operationID, point string) {
	t.Helper()
	if h.runner != nil {
		t.Fatal("exitAt requires a harness with closed stores")
	}
	config, err := json.Marshal(v12Child{
		Postgres: h.f.postgresURL, Valkey: h.f.valkeyURL, Endpoint: h.f.endpoint,
		AccessKey: h.f.accessKey, SecretKey: h.f.secretKey, Bucket: h.f.bucket, Prefix: h.f.prefix,
		Root: h.root, Operation: operationID, Point: point,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestV12ExitChild$", "-test.count=1")
	child.Env = append(os.Environ(), v12ChildEnv+"="+string(config))
	output, err := child.CombinedOutput()
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != childExitCode {
		t.Fatalf("the child did not exit at %s: %v\n%s", point, err, output)
	}
}

// operation reopens the journal of an operation.
func (h *v12Harness) operation(t *testing.T, operationID string) *Operation {
	t.Helper()
	journal, err := openJournal(t.Context(), h.root, operationID)
	if err != nil || journal == nil {
		t.Fatalf("open journal %s: %v", operationID, err)
	}
	path, ok := h.runner.registry.Lookup(journal.binding.PathID)
	if !ok {
		t.Fatalf("path %s is not registered", journal.binding.PathID)
	}
	return &Operation{path: path, journal: journal}
}

// v12End is the end state of one v1.2 run in a form that two fixture loads
// can compare. A bundle manifest holds its start and finish times, so two
// runs never write the same bundle digest. The end state holds the bundle's
// KV records in place of its digest. Each expiry is relative to the base of
// its fixture load, because six fixture keys live for less than a minute and
// one shared base would let them expire between the rows of a table.
type v12End struct {
	Status    Status
	Steps     []StepResult
	Bindings  map[string]string
	Error     string
	Source    []keyspaceEntry
	Converted []keyspaceEntry
	Store     storeState
	Teams     teamState
}

// bundleDigest is the placeholder of a bundle digest in a v12End.
const bundleDigest = "<bundle>"

func (h *v12Harness) end(t *testing.T, base time.Time, result Result, runErr error) v12End {
	t.Helper()
	// relative moves each expiry to the load base before the digest, because
	// a record digest holds the absolute expiry.
	relative := func(records []storage.TransferRecord) []keyspaceEntry {
		for i := range records {
			if records[i].ExpiresAtMillis > 0 {
				records[i].ExpiresAtMillis -= base.UnixMilli()
			}
		}
		return keyspaceEntries(records)
	}
	operation := h.operation(t, result.OperationID)
	p := &v12Path{stores: h.stores}
	end := v12End{Status: result.Status, Store: h.state(t), Teams: h.f.teams(t), Bindings: map[string]string{}}
	// The approval evidence holds the converted and proof bundle digests. Check
	// it against the digests that the journal binds, then replace it.
	approval, approved := p.approvalEvidence(operation)
	for key, value := range end.Store.Keys {
		digest, expiry, _ := strings.Cut(value, " ")
		if strings.HasSuffix(key, "kv:"+authorityKey) {
			if !approved {
				t.Fatalf("the store holds %s, but the journal binds no proof", key)
			}
			digest = "<authority>"
		}
		if millis, err := strconv.ParseInt(expiry, 10, 64); err == nil && millis > 0 {
			expiry = strconv.FormatInt(millis-base.UnixMilli(), 10)
		}
		end.Store.Keys[key] = digest + " " + expiry
	}
	if runErr != nil {
		end.Error = strings.NewReplacer(h.root, "<journal>", h.f.bucket, "<bucket>").Replace(runErr.Error())
	}
	for _, step := range result.Steps {
		evidence := maps.Clone(step.Evidence)
		for name := range evidence {
			switch name {
			case "source_digest", evidenceConvertedDigest, "proof_digest":
				evidence[name] = bundleDigest
			case "sql_database":
				evidence[name] = "<database>"
			case "keyspace_digest", "keyspace_file":
				// The fenced keyspace digests hold absolute expiries.
				evidence[name] = "<keyspace>"
			case "evidence":
				if !approved || evidence[name] != approval {
					t.Fatalf("the approve record holds evidence %q, want %q from the journal", evidence[name], approval)
				}
				evidence[name] = "<approval>"
			}
		}
		end.Steps = append(end.Steps, StepResult{Name: step.Name, State: step.State, Evidence: evidence, Reason: step.Reason})
	}
	for name, value := range operation.journal.progress.Bindings {
		switch name {
		case bindSource, bindConverted:
			_, second, _ := strings.Cut(value, " ")
			value = bundleDigest + " " + second
		case bindProof:
			value = bundleDigest
		case bindFenceKeyspace:
			// The fenced keyspace digest holds absolute expiries. Source and
			// Store compare the same records with relative expiries.
			value = "<keyspace>"
		}
		end.Bindings[name] = value
	}
	if bound, ok, err := p.source(operation); err != nil {
		t.Fatal(err)
	} else if ok {
		records, err := readBundleKV(t.Context(), operation, filepath.Join(operation.DirectoryPath(), sourceBundleDir), bound.bundle, h.stores)
		if err != nil {
			t.Fatal(err)
		}
		end.Source = relative(records)
	}
	if _, ok, err := p.converted(operation); err != nil {
		t.Fatal(err)
	} else if ok {
		records, _, err := p.convertedRecords(t.Context(), operation)
		if err != nil {
			t.Fatal(err)
		}
		end.Converted = relative(records)
	}
	return end
}

// progress returns the journal progress of an operation as it is on disk.
func (h *v12Harness) progress(t *testing.T, operationID string) progress {
	t.Helper()
	journal, err := openJournal(t.Context(), h.root, operationID)
	if err != nil || journal == nil {
		t.Fatalf("open journal %s: %v", operationID, err)
	}
	return journal.progress.clone()
}

// convertedDigest returns the converted bundle digest that a progress binds,
// or "" before the conversion.
func convertedDigest(p progress) string {
	bundle, _, _ := strings.Cut(p.Bindings[bindConverted], " ")
	return bundle
}

// absoluteKeys moves each relative expiry of an end-state keyspace back to an
// absolute expiry from base, the inverse of the move in end.
func absoluteKeys(keys map[string]string, base time.Time) map[string]string {
	absolute := make(map[string]string, len(keys))
	for key, value := range keys {
		digest, expiry, _ := strings.Cut(value, " ")
		if millis, err := strconv.ParseInt(expiry, 10, 64); err == nil && millis > 0 {
			expiry = strconv.FormatInt(millis+base.UnixMilli(), 10)
		}
		absolute[key] = digest + " " + expiry
	}
	return absolute
}

// diffEnd names each field of two end states that differs. Each field must be
// equal, except that a key of want may be absent from got when its expiry,
// relative to base (the fixture load of got), has passed at now. The keys
// use the rule of keptKeys (lead decision on finding 15). A key that is
// absent before its expiry, a changed value, and an extra key still differ.
func diffEnd(got, want v12End, base, now time.Time) []string {
	var fields []string
	gotValue, wantValue := reflect.ValueOf(got), reflect.ValueOf(want)
	for i := range gotValue.NumField() {
		name := gotValue.Type().Field(i).Name
		if name == "Store" {
			lost := keptKeys(absoluteKeys(want.Store.Keys, base), absoluteKeys(got.Store.Keys, base), now)
			if len(lost) > 0 || !maps.Equal(got.Store.SQL, want.Store.SQL) || !maps.Equal(got.Store.Objects, want.Store.Objects) {
				fields = append(fields, name)
			}
			continue
		}
		if !reflect.DeepEqual(gotValue.Field(i).Interface(), wantValue.Field(i).Interface()) {
			fields = append(fields, name)
		}
	}
	return fields
}

// TestDiffEndKeyExpiry checks the key rule of diffEnd with no store. Only a
// reference key whose expiry passed may be absent. Each other key change and
// each other field change differs.
func TestDiffEndKeyExpiry(t *testing.T) {
	base := time.UnixMilli(1_000_000)
	reference := v12End{Status: StatusCompleted, Store: storeState{
		Keys:    map[string]string{"kept": "d1 0", "short": "d2 60000", "long": "d3 600000"},
		SQL:     map[string]int64{"teams": 2},
		Objects: map[string]string{"retained-v1/a": "o1"},
	}}
	afterShort, beforeShort := base.Add(61*time.Second), base.Add(30*time.Second)
	for _, row := range []struct {
		name   string
		change func(end *v12End)
		now    time.Time
		want   []string
	}{
		{name: "equal", change: func(*v12End) {}, now: afterShort},
		{name: "absent after its expiry", change: func(end *v12End) { delete(end.Store.Keys, "short") }, now: afterShort},
		{name: "absent before its expiry", change: func(end *v12End) { delete(end.Store.Keys, "short") }, now: beforeShort, want: []string{"Store"}},
		{name: "absent with no expiry", change: func(end *v12End) { delete(end.Store.Keys, "kept") }, now: afterShort, want: []string{"Store"}},
		{name: "longer expiry absent", change: func(end *v12End) { delete(end.Store.Keys, "long") }, now: afterShort, want: []string{"Store"}},
		{name: "changed value", change: func(end *v12End) { end.Store.Keys["kept"] = "d9 0" }, now: afterShort, want: []string{"Store"}},
		{name: "changed expiry", change: func(end *v12End) { end.Store.Keys["long"] = "d3 600001" }, now: afterShort, want: []string{"Store"}},
		{name: "extra key", change: func(end *v12End) { end.Store.Keys["extra"] = "d4 0" }, now: afterShort, want: []string{"Store"}},
		{name: "SQL count", change: func(end *v12End) { end.Store.SQL["teams"] = 3 }, now: afterShort, want: []string{"Store"}},
		{name: "object", change: func(end *v12End) { end.Store.Objects["retained-v1/b"] = "o2" }, now: afterShort, want: []string{"Store"}},
		{name: "other field", change: func(end *v12End) { end.Status = StatusRunning }, now: afterShort, want: []string{"Status"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			got := reference
			got.Store = storeState{Keys: maps.Clone(reference.Store.Keys), SQL: maps.Clone(reference.Store.SQL), Objects: maps.Clone(reference.Store.Objects)}
			row.change(&got)
			if fields := diffEnd(got, reference, base, row.now); !slices.Equal(fields, row.want) {
				t.Errorf("diffEnd = %v, want %v", fields, row.want)
			}
		})
	}
}

// TestRunV12ResumesAfterExitAtEachStep exits a child process after each step's
// Apply and after its journal record, then resumes the operation in this
// process with the same operation ID. The resume must reach the end state of
// an uninterrupted run of the same operation ID on its own fixture load: the
// same step records, journal bindings, error, source and converted records,
// stores, and team rows. Within the operation, the resume keeps each binding
// and each step record that the exited process wrote, with no normalization.
// From the exit after convert's Apply on, that includes the exact converted
// bundle digest.
//
// Both runs reach approve and the completed status. Each row loads its own
// fixture and compares relative expiries (finding 11). A fixture key whose
// expiry passed during the row may be absent (finding 15).
func TestRunV12ResumesAfterExitAtEachStep(t *testing.T) {
	const operationID = "su5-resume"
	var reference v12End
	if !t.Run("uninterrupted", func(t *testing.T) {
		base := time.Now()
		h := newV12HarnessAt(t, base)
		result, err := h.run(t, operationID)
		if err != nil || result.Status != StatusCompleted {
			t.Fatalf("the uninterrupted run = %s after %d steps, %v; want completed", result.Status, len(result.Steps), err)
		}
		reference = h.end(t, base, result, err)
	}) {
		t.FailNow()
	}
	converts := slices.Index(v12ResumePoints, "applied:"+stepConvert)
	for i, point := range v12ResumePoints {
		t.Run(point, func(t *testing.T) {
			base := time.Now()
			h := loadV12Harness(t, base)
			h.exitAt(t, operationID, point)
			h.open(t)
			before := h.progress(t, operationID)
			if i >= converts && convertedDigest(before) == "" {
				t.Fatalf("the journal binds no converted bundle after an exit at %s", point)
			}
			result, err := h.run(t, operationID)
			got := h.end(t, base, result, err)
			for _, field := range diffEnd(got, reference, base, time.Now()) {
				t.Errorf("after an exit at %s, %s differs:\n got %+v\nwant %+v", point, field,
					reflect.ValueOf(got).FieldByName(field), reflect.ValueOf(reference).FieldByName(field))
			}
			// Within one operation, the resume keeps each binding and each step
			// record of the exited process exactly, with no normalization.
			after := h.progress(t, operationID)
			for name, value := range before.Bindings {
				if after.Bindings[name] != value {
					t.Errorf("the resume changed binding %s from %q to %q", name, value, after.Bindings[name])
				}
			}
			if len(after.Steps) < len(before.Steps) || !reflect.DeepEqual(after.Steps[:len(before.Steps)], before.Steps) {
				t.Errorf("the resume changed the step records of the exited process:\n got %+v\nwant prefix %+v", after.Steps, before.Steps)
			}
			if digest := convertedDigest(after); digest != "" && stepEvidence(result, stepConvert)[evidenceConvertedDigest] != digest {
				t.Errorf("the convert record holds digest %s, the journal binds %s", stepEvidence(result, stepConvert)[evidenceConvertedDigest], digest)
			}
		})
	}
}
