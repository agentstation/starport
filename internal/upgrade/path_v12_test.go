package upgrade

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/blob"
	"github.com/agentstation/starport/internal/credentials"
	"github.com/agentstation/starport/internal/deployment"
	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
)

const (
	v12DeploymentID = "su5-upgrade"
	v12Evidence     = "gateway replicas scaled to zero; store credentials rotated"
)

// v12Time is the fixed conversion time of the v1.2 path tests.
var v12Time = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

// v12Harness holds a loaded fixture, the stores of one upgrade tool, and a
// runner over the production registry.
type v12Harness struct {
	f      upgradeFixture
	stores Stores
	runner *Runner
	root   string
}

func newV12Harness(t *testing.T) *v12Harness {
	t.Helper()
	return newV12HarnessAt(t, time.Now())
}

// newV12HarnessAt loads the fixture with its expiries at base and opens the
// tool's stores.
func newV12HarnessAt(t *testing.T, base time.Time) *v12Harness {
	t.Helper()
	h := loadV12Harness(t, base)
	h.open(t)
	return h
}

// loadV12Harness loads the fixture and opens no store. A child process can
// then run the tool alone, because the fence refuses a second tool client.
func loadV12Harness(t *testing.T, base time.Time) *v12Harness {
	t.Helper()
	return &v12Harness{f: loadUpgradeFixtureAt(t, base), root: filepath.Join(t.TempDir(), "journal")}
}

// open opens the tool's stores and a runner over the production registry.
func (h *v12Harness) open(t *testing.T) {
	t.Helper()
	h.stores = openV12Stores(t, h.f)
	registry, err := Registered(h.stores)
	if err != nil {
		t.Fatal(err)
	}
	if h.runner, err = NewRunner(registry, h.stores.Observe); err != nil {
		t.Fatal(err)
	}
}

// openV12Stores opens the tool's stores the way the command does: one SQL
// connection and one Valkey connection, both named ClientName.
func openV12Stores(t *testing.T, f upgradeFixture) Stores {
	t.Helper()
	address, err := url.Parse(f.postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	query := address.Query()
	query.Set("application_name", ClientName)
	address.RawQuery = query.Encode()
	db, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypePostgres, Postgres: sqlstore.PostgresConfig{URL: address.String()}})
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	kv := storage.ValkeyConfig{
		DeploymentID: v12DeploymentID, URL: f.valkeyURL, DB: fixtureDatabase, AllowInsecure: true,
		DialTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second,
	}
	valkeyConn, err := storage.OpenUpgradeValkey(t.Context(), kv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = valkeyConn.Close() })
	objects, err := blob.NewObjectStore(t.Context(), blob.ObjectStoreOptions{
		Bucket: f.bucket, Region: "us-east-1", Endpoint: f.endpoint, Prefix: f.prefix,
		AccessKeyID: f.accessKey, SecretAccessKey: f.secretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	witness, err := recovery.New(db)
	if err != nil {
		t.Fatal(err)
	}
	encryption, err := credentials.NewEncryptionService(f.masterKey)
	if err != nil {
		t.Fatal(err)
	}
	return Stores{
		SQL: db, Valkey: valkeyConn, KV: kv, Objects: objects, Witness: witness,
		DeploymentID: v12DeploymentID, Encryption: encryption,
		KeyReference: "env:STARPORT_MASTER_KEY", Build: "starport-su5-test",
		Now: func() time.Time { return v12Time },
	}
}

func (h *v12Harness) request(operationID string) Request {
	return Request{OperationID: operationID, JournalRoot: h.root, Flags: map[string]string{FlagFenceEvidence: v12Evidence}}
}

// waitFence polls until the fence passes. A client that a helper or an
// interrupted step closed can stay in the server's client list for a short
// time after the close returns.
func (h *v12Harness) waitFence(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	fence := Fence{OperatorEvidence: v12Evidence, Valkey: h.stores.Valkey, SQL: h.stores.SQL, Keyspace: enumerateFunc(h.stores.Valkey.EnumerateBesideNamespace)}
	for {
		_, err := CheckFence(ctx, fence)
		if err == nil {
			return
		}
		if !errors.Is(err, ErrFenceOpen) {
			t.Fatalf("fence check: %v", err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("fence did not close before the deadline: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// run waits for the fence and runs the operation.
func (h *v12Harness) run(t *testing.T, operationID string) (Result, error) {
	t.Helper()
	h.waitFence(t)
	return h.runner.Run(t.Context(), h.request(operationID))
}

func (h *v12Harness) mustRun(t *testing.T, operationID string) Result {
	t.Helper()
	result, err := h.run(t, operationID)
	if err != nil {
		t.Fatalf("run %s: %v", operationID, err)
	}
	if result.Status != StatusCompleted {
		t.Fatalf("run %s status = %s", operationID, result.Status)
	}
	return result
}

// opened returns the witness record and checks that it is open at epoch 1 and
// that the bootstrap check permits one publication.
func (h *v12Harness) opened(t *testing.T) recovery.Record {
	t.Helper()
	current, err := h.stores.Witness.Current(t.Context(), v12DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	if !current.Open || current.Epoch != 1 || !strings.HasPrefix(current.Evidence, "upgrade:"+V12PathID+":") {
		t.Fatalf("witness = %+v, want open epoch 1 with v1.2 approval evidence", current)
	}
	if err := h.stores.Witness.CheckBootstrap(t.Context(), current); err != nil {
		t.Fatalf("bootstrap check: %v", err)
	}
	return current
}

func stepEvidence(result Result, name string) map[string]string {
	for _, step := range result.Steps {
		if step.Name == name {
			return step.Evidence
		}
	}
	return nil
}

func TestRunV12ReachesApprove(t *testing.T) {
	h := newV12Harness(t)
	result := h.mustRun(t, "su5-run")
	if len(result.Steps) != 9 {
		t.Fatalf("steps = %d, want 9", len(result.Steps))
	}
	for _, step := range result.Steps {
		if step.State != StepDone {
			t.Fatalf("step %s = %s: %s", step.Name, step.State, step.Reason)
		}
	}
	record := h.opened(t)
	if got := stepEvidence(result, stepApprove)["evidence"]; got != record.Evidence {
		t.Fatalf("approve evidence = %q, witness %q", got, record.Evidence)
	}
	again, err := h.run(t, "su5-run")
	if err != nil || !maps.EqualFunc(stepEvidence(again, stepApprove), stepEvidence(result, stepApprove), func(a, b string) bool { return a == b }) {
		t.Fatalf("rerun of a completed operation = %v", err)
	}
}

// storeState is the observable state of the three source stores.
type storeState struct {
	Keys    map[string]string
	SQL     map[string]int64
	Objects map[string]string
}

func (h *v12Harness) state(t *testing.T) storeState {
	t.Helper()
	return storeState{Keys: h.f.keyspace(t), SQL: h.f.sqlCounts(t), Objects: h.f.objectListing(t)}
}

func (h *v12Harness) unchanged(t *testing.T, before storeState) {
	t.Helper()
	after := h.state(t)
	if !maps.Equal(before.Keys, after.Keys) {
		t.Errorf("keyspace changed: %d keys before, %d after", len(before.Keys), len(after.Keys))
	}
	if !maps.Equal(before.SQL, after.SQL) {
		t.Errorf("SQL row counts changed: %v before, %v after", before.SQL, after.SQL)
	}
	if !maps.Equal(before.Objects, after.Objects) {
		t.Errorf("objects changed: %v before, %v after", before.Objects, after.Objects)
	}
}

func namespacedKey(t *testing.T, suffix string) string {
	t.Helper()
	prefix, err := deployment.KeyPrefix(v12DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	return "{" + prefix + "}kv:" + suffix
}

// TestInspectV12WritesNothing seeds a response cache key and checks that the
// dry run drops it, refuses nothing, and changes no store.
func TestInspectV12WritesNothing(t *testing.T) {
	h := newV12Harness(t)
	prefix, err := deployment.KeyPrefix(v12DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	h.f.setKey(t, prefix+"cache:seeded", []byte("cached response"))
	before := h.state(t)
	plan, err := h.runner.Inspect(t.Context(), h.request("su5-inspect"))
	if err != nil {
		t.Fatal(err)
	}
	h.unchanged(t, before)
	if plan.PathID != V12PathID || len(plan.Steps) != 9 || len(plan.Refusals) != 0 || plan.JournalBytes <= 0 || len(plan.Writes) == 0 {
		t.Fatalf("plan = %+v", plan)
	}
	sources := 0
	for _, count := range plan.Sources {
		sources += count.Records
		if count.Prefix == responseCacheRule && (count.Action != KeyDrop || count.Records != 1) {
			t.Fatalf("cache row = %+v, want one dropped record", count)
		}
	}
	if sources != h.f.keys+1 {
		t.Fatalf("plan counts %d source records, want %d", sources, h.f.keys+1)
	}
	for _, count := range plan.Outputs {
		if strings.Contains(count.Prefix, "cache") || !allowedOutput(count.Prefix) {
			t.Fatalf("plan output %+v", count)
		}
	}
	entries, err := os.ReadDir(h.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("the journal root holds %d entries after Inspect", len(entries))
	}
}

// TestRunV12RefusesUnlistedPrefix checks that a key that no prefix table row
// names refuses at the fence with no store change, and that Inspect reports it.
func TestRunV12RefusesUnlistedPrefix(t *testing.T) {
	h := newV12Harness(t)
	h.f.setKey(t, "unlisted:v1:x", []byte("v"))
	before := h.state(t)
	plan, err := h.runner.Inspect(t.Context(), h.request("su5-unlisted"))
	if err != nil || len(plan.Refusals) != 1 || len(plan.Outputs) != 0 {
		t.Fatalf("Inspect = %+v, %v; want one refusal", plan.Refusals, err)
	}
	result, err := h.run(t, "su5-unlisted")
	if !errors.Is(err, ErrStepRefused) || !strings.Contains(err.Error(), plan.Refusals[0].KeySHA256) {
		t.Fatalf("run = %v, want a fence refusal that names the key digest", err)
	}
	if len(result.Steps) != 1 || result.Steps[0].Name != stepFence || result.Steps[0].State != StepRefused {
		t.Fatalf("steps = %+v", result.Steps)
	}
	h.unchanged(t, before)
}

// TestRunV12RefusesNamespacedKey checks a "{starport:" key before capture: on a
// new run the fingerprint is unknown, and on a resume after the fence the
// fence refuses. Neither changes a store.
func TestRunV12RefusesNamespacedKey(t *testing.T) {
	h := newV12Harness(t)
	h.waitFence(t)
	runUntil(t, h.runner, func() (Result, error) { return h.runner.Run(t.Context(), h.request("su5-namespaced")) }, "recorded:"+stepFence)
	h.f.setKey(t, namespacedKey(t, "presets:v1:early"), []byte("{}"))
	before := h.state(t)
	if _, err := h.run(t, "su5-namespaced"); !errors.Is(err, ErrJournalMismatch) && !errors.Is(err, ErrStepRefused) {
		t.Fatalf("resume with a namespaced key = %v, want a refusal", err)
	}
	if _, err := h.run(t, "su5-namespaced-new"); !errors.Is(err, ErrUnknownFingerprint) {
		t.Fatalf("new run with a namespaced key = %v, want %v", err, ErrUnknownFingerprint)
	}
	h.unchanged(t, before)
}

// TestCheckJournalFileSizeNamesSizeAndLimit covers finding 12. The convert
// step writes the team-row snapshot through writeJSON before the first
// conversion, so a snapshot over the read limit refuses before any team row
// changes. The limit is a constant, so the test calls the check directly.
func TestCheckJournalFileSizeNamesSizeAndLimit(t *testing.T) {
	if err := checkJournalFileSize(teamRowsBeforeFile, maxJournalFileBytes); err != nil {
		t.Fatalf("a file at the limit refuses: %v", err)
	}
	err := checkJournalFileSize(teamRowsBeforeFile, maxJournalFileBytes+1)
	if err == nil {
		t.Fatal("a file over the limit does not refuse")
	}
	for _, want := range []string{teamRowsBeforeFile, strconv.Itoa(maxJournalFileBytes + 1), strconv.Itoa(maxJournalFileBytes)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
}
