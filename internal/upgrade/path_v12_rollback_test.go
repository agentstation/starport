package upgrade

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/agentstation/starport/internal/identity"
)

// v12RollbackPoints are the stops of the rollback test. Each one is before
// the commit step, approve. A stop after an Apply comes before the step's
// journal record, so the rollback must follow the stores and the journal
// bindings, not the step records.
var v12RollbackPoints = []string{
	"recorded:" + stepFence,
	"applied:" + stepSQLSchema,
	"recorded:" + stepSQLSchema,
	"recorded:" + stepClosedBoundary,
	"recorded:" + stepCaptureSource,
	"applied:" + stepConvert,
	"recorded:" + stepConvert,
	"recorded:" + stepInstallKV,
	"applied:" + stepInstallFiles,
	"recorded:" + stepInstallFiles,
	"recorded:" + stepProof,
}

// v121Get reads an object as the v1.2.1 ObjectStore.Get reads it: one
// GetObject at the prefix and the flat name, with no layout check. The
// current Get refuses a prefix with no layout receipt, which is the state
// that a rollback restores.
func (f upgradeFixture) v121Get(t *testing.T, name string) ([]byte, error) {
	t.Helper()
	output, err := fixtureS3(f).GetObject(t.Context(), &s3.GetObjectInput{Bucket: aws.String(f.bucket), Key: aws.String(f.prefix + "/" + name)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = output.Body.Close() }()
	return io.ReadAll(output.Body)
}

// stepOutcomes returns the name and state of each step record.
func stepOutcomes(steps []StepResult) []string {
	outcomes := make([]string, len(steps))
	for i, step := range steps {
		outcomes[i] = step.Name + " " + string(step.State)
	}
	return outcomes
}

// keptKeys reports each key of before that after lacks or changed. A key
// whose absolute expiry has passed may be absent, because the fixture holds
// keys that live for less than a minute.
func keptKeys(before, after map[string]string, now time.Time) []string {
	var lost []string
	for key, value := range before {
		got, ok := after[key]
		if ok && got == value {
			continue
		}
		_, expiry, _ := strings.Cut(value, " ")
		if millis, err := strconv.ParseInt(expiry, 10, 64); !ok && err == nil && millis > 0 && millis <= now.UnixMilli() {
			continue
		}
		lost = append(lost, key)
	}
	for key := range after {
		if _, ok := before[key]; !ok {
			lost = append(lost, key)
		}
	}
	slices.Sort(lost)
	return lost
}

// TestRollbackV12BeforeApprove runs an operation to a stop before approve,
// rolls it back twice (the first rollback stops before the journal closes),
// and checks the stores: no namespaced key, the unprefixed keyspace and the
// raw object listing as loaded (so no retained-v1/ object and no layout
// receipt), each object readable with Get as its v1.2.1 bytes, the team
// budget rows as before convert, and a fingerprint that the v1.2 path
// accepts. A resume of the rolled-back operation refuses and names the
// command that starts a new operation, and finish refuses it. A new operation then reaches the same
// stop, from convert on it gives each team budget the history ID of the new
// operation, and it runs on to approve.
func TestRollbackV12BeforeApprove(t *testing.T) {
	const operationID, nextID = "su5-rollback", "su5-rollback-next"
	captured := slices.Index(v12RollbackPoints, "recorded:"+stepCaptureSource)
	for i, point := range v12RollbackPoints {
		t.Run(point, func(t *testing.T) {
			h := newV12Harness(t)
			loaded := h.state(t)
			// The team rows before convert. For a stop after convert, run to
			// the capture first and resume from there in this process.
			stop := point
			if i > captured {
				stop = v12RollbackPoints[captured]
			}
			runUntil(t, h.runner, func() (Result, error) { return h.run(t, operationID) }, stop)
			beforeConvert := h.f.teams(t)
			if stop != point {
				runUntil(t, h.runner, func() (Result, error) { return h.run(t, operationID) }, point)
			}
			first := stepOutcomes(h.progress(t, operationID).Steps)

			// The first rollback stops after the path rollback and before the
			// journal closes, so the second call runs the path rollback again.
			runUntil(t, h.runner, func() (Result, error) { return h.runner.Rollback(t.Context(), h.request(operationID)) }, "rolled-back")
			result, err := h.runner.Rollback(t.Context(), h.request(operationID))
			if err != nil || result.Status != StatusRolledBack {
				t.Fatalf("rollback at %s = %s, %v", point, result.Status, err)
			}
			after := h.state(t)
			for key := range after.Keys {
				if strings.HasPrefix(key, "{") {
					t.Errorf("a namespaced key remains after the rollback: %s", key)
				}
			}
			if lost := keptKeys(loaded.Keys, after.Keys, time.Now()); len(lost) > 0 {
				t.Errorf("the rollback changed unprefixed keys: %v", lost)
			}
			if !maps.Equal(loaded.Objects, after.Objects) {
				t.Errorf("the objects differ from the load:\n got %v\nwant %v", after.Objects, loaded.Objects)
			}
			for name := range after.Objects {
				// blob.blobLayoutKey and blob.retainedDir name these two.
				if name == ".starport/layout" || strings.HasPrefix(name, "retained-v1/") {
					t.Errorf("the rollback left %s", name)
				}
			}
			for name, want := range h.f.objects {
				if got, err := h.f.v121Get(t, name); err != nil || !bytes.Equal(got, want) {
					t.Errorf("the v1.2.1 Get of %s after the rollback = %d bytes, %v; want the %d loaded bytes", name, len(got), err, len(want))
				}
			}
			if teams := h.f.teams(t); !maps.Equal(teams.Origins, beforeConvert.Origins) || !maps.Equal(teams.Records, beforeConvert.Records) {
				t.Errorf("the team rows differ from the rows before convert:\n got %+v\nwant %+v", teams, beforeConvert)
			}
			fingerprint, err := h.stores.Observe(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if path, err := h.runner.registry.Select(fingerprint); err != nil || path.ID != V12PathID {
				t.Errorf("the rolled-back stores select path %q, %v; want %q", path.ID, err, V12PathID)
			}

			_, err = h.run(t, operationID)
			if !errors.Is(err, ErrRolledBack) || !strings.Contains(err.Error(), `"starport upgrade run" again with a new operation ID`) {
				t.Errorf("a resume of the rolled-back operation = %v; want %v that names the new-operation command", err, ErrRolledBack)
			}

			// Finish refuses a rolled-back operation and changes no key.
			if _, err := h.runner.Finish(t.Context(), h.request(operationID)); !errors.Is(err, ErrNotCompleted) || !strings.Contains(err.Error(), string(StatusRolledBack)) {
				t.Errorf("finish of the rolled-back operation = %v; want %v", err, ErrNotCompleted)
			}
			if lost := keptKeys(after.Keys, h.f.keyspace(t), time.Now()); len(lost) > 0 {
				t.Errorf("the refused finish changed keys: %v", lost)
			}

			runUntil(t, h.runner, func() (Result, error) { return h.run(t, nextID) }, point)
			if next := stepOutcomes(h.progress(t, nextID).Steps); !slices.Equal(next, first) {
				t.Errorf("the new operation reaches %v; the first reached %v", next, first)
			}
			// The new operation runs on to approve when the subtest returns.
			defer func() {
				result := h.mustRun(t, nextID)
				if result.Status != StatusCompleted {
					t.Errorf("the new operation after the rollback = %s, want completed", result.Status)
				}
				if record := h.opened(t); stepEvidence(result, stepApprove)["evidence"] != record.Evidence {
					t.Errorf("the new operation approved %q, the witness holds %q", stepEvidence(result, stepApprove)["evidence"], record.Evidence)
				}
			}()
			if i <= captured {
				return
			}
			var budgets []identity.UpgradeTeamBudget
			body, err := h.operation(t, nextID).Directory().ReadFile(teamRowsFile, maxJournalFileBytes)
			if err == nil {
				err = json.Unmarshal(body, &budgets)
			}
			if err != nil || len(budgets) == 0 {
				t.Fatalf("read the team budgets of the new operation: %d budgets, %v", len(budgets), err)
			}
			origins := h.f.teamOrigins(t)
			for _, budget := range budgets {
				want, err := teamHistoryIDs(nextID)(budget.TeamID, budget.Interval)
				if err != nil {
					t.Fatal(err)
				}
				if budget.HistoryID != want || origins[budget.TeamID] != want+"|0" {
					t.Errorf("team %s has history ID %s and origin %s; want %s of the new operation", budget.TeamID, budget.HistoryID, origins[budget.TeamID], want)
				}
			}
		})
	}
}

// TestRollbackV12AfterApproveRefuses stops an operation after approve's Apply,
// after approve's journal record, and after the completed status. At each
// stop the rollback refuses with ErrRollbackClosed and changes no store, and
// the operation then completes.
func TestRollbackV12AfterApproveRefuses(t *testing.T) {
	const operationID = "su5-rollback-closed"
	for _, point := range []string{"applied:" + stepApprove, "recorded:" + stepApprove, string(StatusCompleted)} {
		t.Run(point, func(t *testing.T) {
			h := newV12Harness(t)
			if point == string(StatusCompleted) {
				h.mustRun(t, operationID)
			} else {
				runUntil(t, h.runner, func() (Result, error) { return h.run(t, operationID) }, point)
			}
			before := h.state(t)
			result, err := h.runner.Rollback(t.Context(), h.request(operationID))
			if !errors.Is(err, ErrRollbackClosed) || result.Status == StatusRolledBack {
				t.Fatalf("rollback after %s = %s, %v; want %v", point, result.Status, err, ErrRollbackClosed)
			}
			after := h.state(t)
			if lost := keptKeys(before.Keys, after.Keys, time.Now()); len(lost) > 0 {
				t.Errorf("the refused rollback changed keys: %v", lost)
			}
			if !maps.Equal(before.SQL, after.SQL) || !maps.Equal(before.Objects, after.Objects) {
				t.Errorf("the refused rollback changed the SQL rows or the objects")
			}
			h.opened(t)
			if result := h.mustRun(t, operationID); result.Status != StatusCompleted {
				t.Errorf("the operation after the refused rollback = %s, want completed", result.Status)
			}
		})
	}
}
