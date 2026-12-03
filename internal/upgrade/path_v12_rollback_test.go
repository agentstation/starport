package upgrade

import (
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/identity"
)

// v12RollbackPoints are the stops of the rollback test. Each one is before
// install-files. A stop after an Apply comes before the step's journal
// record, so the rollback must follow the stores and the journal bindings,
// not the step records. A rollback after install-files waits for the layout fix.
var v12RollbackPoints = []string{
	"recorded:" + stepFence,
	"applied:" + stepSQLSchema,
	"recorded:" + stepSQLSchema,
	"recorded:" + stepClosedBoundary,
	"recorded:" + stepCaptureSource,
	"applied:" + stepConvert,
	"recorded:" + stepConvert,
	"recorded:" + stepInstallKV,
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

// TestRollbackV12BeforeInstallFiles runs an operation to a stop before
// install-files, rolls it back twice (the first rollback stops before the
// journal closes), and checks the stores: no namespaced key, the
// unprefixed keyspace and the objects as loaded, the team budget rows as
// before convert, and a fingerprint that the v1.2 path accepts. A resume of
// the rolled-back operation refuses and names the command that starts a new
// operation. A new operation then reaches the same stop, and from convert on
// it gives each team budget the history ID of the new operation.
func TestRollbackV12BeforeInstallFiles(t *testing.T) {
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

			runUntil(t, h.runner, func() (Result, error) { return h.run(t, nextID) }, point)
			if next := stepOutcomes(h.progress(t, nextID).Steps); !slices.Equal(next, first) {
				t.Errorf("the new operation reaches %v; the first reached %v", next, first)
			}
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
