package upgrade

import (
	"encoding/json/v2"
	"errors"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/storage"
)

// capturedKeys returns the (key, value SHA-256) list that capture-source
// recorded in the journal of an operation.
func (h *v12Harness) capturedKeys(t *testing.T, operationID string) []storage.UpgradeCapturedKey {
	t.Helper()
	operation := h.operation(t, operationID)
	source, ok, err := (&v12Path{stores: h.stores}).source(operation)
	if err != nil || !ok {
		t.Fatalf("the journal binds no source capture: %v", err)
	}
	encoded, err := readJournalFile(operation, capturedKeysFile, source.captured)
	if err != nil {
		t.Fatal(err)
	}
	var captured []storage.UpgradeCapturedKey
	if err := json.Unmarshal(encoded, &captured); err != nil {
		t.Fatal(err)
	}
	return captured
}

// expired reports if a keyspace value ("digest expiry") has an absolute
// expiry that has passed.
func expired(value string, now time.Time) bool {
	_, expiry, _ := strings.Cut(value, " ")
	millis, err := strconv.ParseInt(expiry, 10, 64)
	return err == nil && millis > 0 && millis <= now.UnixMilli()
}

// refusedUnchanged checks that a refused finish changed no key (a key whose
// absolute expiry passed may be absent), no SQL row count, no object, and not
// the witness record.
func (h *v12Harness) refusedUnchanged(t *testing.T, step string, before storeState, witness recovery.Record) {
	t.Helper()
	after := h.state(t)
	if lost := keptKeys(before.Keys, after.Keys, time.Now()); len(lost) > 0 {
		t.Errorf("the refused finish %s changed keys: %v", step, lost)
	}
	if !maps.Equal(before.SQL, after.SQL) || !maps.Equal(before.Objects, after.Objects) {
		t.Errorf("the refused finish %s changed SQL rows or objects", step)
	}
	if current, err := h.stores.Witness.Current(t.Context(), v12DeploymentID); err != nil || current != witness {
		t.Errorf("the witness after the refused finish %s = %+v, %v; want %+v", step, current, err, witness)
	}
}

// TestFinishV12AfterApprove follows the plan's order: the operator rotates the
// store credentials before run (decision Q6), run reaches approve, the first
// gateway start consumes the bootstrap, and then finish runs.
//
// No code records the credential rotation, so no code gates on it. Finish has
// two gates: the operation status is completed, and the first gateway start on
// the upgraded stores consumed the bootstrap permission of this operation's
// approval. The test refuses each gate with no store change.
//
// After the gates pass, finish deletes each unprefixed key whose value digest
// equals the capture, keeps a key that changed after the capture, and changes
// no namespaced key. A second call deletes nothing. When the witness no longer
// holds this operation's approval (a recovery closed the epoch), finish
// refuses.
func TestFinishV12AfterApprove(t *testing.T) {
	const operationID = "su5-finish"
	h := newV12Harness(t)
	for _, point := range []string{"recorded:" + stepProof, "applied:" + stepApprove} {
		runUntil(t, h.runner, func() (Result, error) { return h.run(t, operationID) }, point)
		before := h.state(t)
		_, err := h.runner.Finish(t.Context(), h.request(operationID))
		if !errors.Is(err, ErrNotCompleted) || !strings.Contains(err.Error(), string(StatusRunning)) {
			t.Fatalf("finish after %s = %v; want %v for a running operation", point, err, ErrNotCompleted)
		}
		if lost := keptKeys(before.Keys, h.state(t).Keys, time.Now()); len(lost) > 0 {
			t.Fatalf("the refused finish after %s changed keys: %v", point, lost)
		}
	}
	h.mustRun(t, operationID)

	// Gate 2: the operation is completed, but no gateway started on the
	// upgraded stores, so the bootstrap permission is unused.
	record := h.opened(t)
	before := h.state(t)
	if _, err := h.runner.Finish(t.Context(), h.request(operationID)); !errors.Is(err, ErrGatewayNotStarted) {
		t.Fatalf("finish before the first gateway start = %v; want %v", err, ErrGatewayNotStarted)
	}
	h.refusedUnchanged(t, "before the first gateway start", before, record)
	h.opened(t)

	// The first gateway start publishes the first catalog generation, which
	// consumes the bootstrap grant of the approved record (catalog
	// FleetStore.CommitPublication calls Witness.ConsumeBootstrap).
	if err := h.stores.Witness.ConsumeBootstrap(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	if err := h.stores.Witness.CheckBootstrap(t.Context(), record); !errors.Is(err, recovery.ErrBootstrapConsumed) {
		t.Fatalf("bootstrap check after the first publication = %v, want %v", err, recovery.ErrBootstrapConsumed)
	}

	captured := h.capturedKeys(t, operationID)
	if len(captured) == 0 {
		t.Fatal("the capture holds no key")
	}
	// Change one captured key that does not expire, as a writer that the
	// fence missed would.
	keys := h.f.keyspace(t)
	changed := ""
	for _, key := range captured {
		if value, ok := keys[key.Key]; ok && strings.HasSuffix(value, " 0") {
			changed = key.Key
			break
		}
	}
	if changed == "" {
		t.Fatal("no captured key without an expiry")
	}
	h.f.setKey(t, changed, []byte("changed after the capture"))
	keys = h.f.keyspace(t)

	first, err := h.runner.Finish(t.Context(), h.request(operationID))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// A captured key that expires between the finish read and its delete is
	// in no count.
	expiring := 0
	for _, key := range captured {
		if value, ok := keys[key.Key]; ok && expired(value, now) {
			expiring++
		}
	}
	if counted := first.Deleted + first.Kept + first.Absent; first.OperationID != operationID || first.PathID != V12PathID ||
		first.Kept != 1 || first.Deleted == 0 || counted > len(captured) || counted < len(captured)-expiring {
		t.Fatalf("finish = %+v for %d captured keys (%d expired); want 1 kept and the rest deleted or absent", first, len(captured), expiring)
	}
	after := h.f.keyspace(t)
	isCaptured := map[string]bool{}
	for _, key := range captured {
		isCaptured[key.Key] = true
	}
	for key, value := range keys {
		got, present := after[key]
		switch {
		case key == changed:
			if !present || got != value {
				t.Errorf("finish changed the key that changed after the capture: %s", key)
			}
		case isCaptured[key]:
			if present {
				t.Errorf("finish kept the captured key %s", key)
			}
		case !present && !expired(value, now):
			t.Errorf("finish deleted %s, which the capture does not hold", key)
		case present && got != value:
			t.Errorf("finish changed %s", key)
		}
	}
	for key := range after {
		if _, ok := keys[key]; !ok {
			t.Errorf("finish added %s", key)
		}
	}

	second, err := h.runner.Finish(t.Context(), h.request(operationID))
	if err != nil {
		t.Fatal(err)
	}
	if second.Deleted != 0 || second.Kept != 1 || second.Absent != len(captured)-1 {
		t.Fatalf("second finish = %+v after %+v; want nothing deleted", second, first)
	}
	if lost := keptKeys(after, h.f.keyspace(t), time.Now()); len(lost) > 0 {
		t.Errorf("the second finish changed keys: %v", lost)
	}
	// Finish does not change the approved record.
	if current, err := h.stores.Witness.Current(t.Context(), v12DeploymentID); err != nil || current != record {
		t.Errorf("the witness after finish = %+v, %v; want %+v", current, err, record)
	}

	// A recovery that closes the epoch replaces this operation's approval.
	// Finish then refuses, because the consumed permission is not this
	// operation's proof of a gateway start.
	closed, err := h.stores.Witness.Close(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}
	before = h.state(t)
	if _, err := h.runner.Finish(t.Context(), h.request(operationID)); err == nil || errors.Is(err, ErrGatewayNotStarted) ||
		!strings.Contains(err.Error(), "does not hold this operation's approval") {
		t.Fatalf("finish after the epoch closed = %v; want the approval refusal", err)
	}
	h.refusedUnchanged(t, "after the epoch closed", before, closed)
}
