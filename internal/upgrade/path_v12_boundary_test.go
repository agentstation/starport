package upgrade

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/recovery"
	"github.com/agentstation/starport/internal/sqlstore"
)

// applyMigrations applies the named PostgreSQL migrations as the sqlstore
// migrator applies each one: the body, then its schema_migrations row. It
// makes the partial history that an interrupted migration run leaves, which
// no exported path can stop at.
func (f upgradeFixture) applyMigrations(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		body, err := os.ReadFile(filepath.Join("..", "sqlstore", "migrations", "postgres", name))
		if err != nil {
			t.Fatal(err)
		}
		f.sqlExec(t, string(body))
		f.sqlExec(t, "INSERT INTO schema_migrations (name) VALUES ($1)", name)
	}
}

// TestRollbackV12CompletesPartialSchema stops after the fence and applies two
// of the new migrations, as a sql-schema step that stopped in the middle of
// its migrations would. The rollback must apply the rest of the migrations and
// write the closed epoch-1 witness, because no path accepts a partial schema
// or a full schema without the witness. The keys and the objects stay as
// loaded, the stores select the v1.2 path, and a new operation completes.
func TestRollbackV12CompletesPartialSchema(t *testing.T) {
	const operationID, nextID = "su5-partial-schema", "su5-partial-schema-next"
	h := newV12Harness(t)
	loaded := h.state(t)
	runUntil(t, h.runner, func() (Result, error) { return h.run(t, operationID) }, "recorded:"+stepFence)
	v12, full := sqlstore.UpgradeV12Migrations(), sqlstore.UpgradeRolledBackMigrations()
	partial := full[len(v12) : len(v12)+2]
	h.f.applyMigrations(t, partial...)
	source, err := h.stores.SQL.ReadUpgradeSource(t.Context())
	if err != nil || !slices.Equal(source.Migrations, full[:len(v12)+2]) {
		t.Fatalf("the partial schema history = %v, %v; want %v", source.Migrations, err, full[:len(v12)+2])
	}

	result, err := h.runner.Rollback(t.Context(), h.request(operationID))
	if err != nil || result.Status != StatusRolledBack {
		t.Fatalf("rollback of a partial schema = %s, %v", result.Status, err)
	}
	source, err = h.stores.SQL.ReadUpgradeSource(t.Context())
	if err != nil || !slices.Equal(source.Migrations, full) {
		t.Errorf("the schema history after the rollback = %v, %v; want the %d migrations of this release", source.Migrations, err, len(full))
	}
	h.closedWitness(t)
	after := h.state(t)
	if lost := keptKeys(loaded.Keys, after.Keys, time.Now()); len(lost) > 0 {
		t.Errorf("the rollback changed keys: %v", lost)
	}
	if !maps.Equal(loaded.Objects, after.Objects) {
		t.Errorf("the objects differ from the load:\n got %v\nwant %v", after.Objects, loaded.Objects)
	}
	fingerprint, err := h.stores.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if path, err := h.runner.registry.Select(fingerprint); err != nil || path.ID != V12PathID {
		t.Errorf("the rolled-back stores select path %q, %v; want %q", path.ID, err, V12PathID)
	}
	if result := h.mustRun(t, nextID); result.Status != StatusCompleted {
		t.Errorf("the new operation after the rollback = %s, want completed", result.Status)
	}
}

// TestRollbackV12RefusesForeignWitness stops at a point before approve and
// closes epoch 1, as a recovery that another operator started would. The
// rollback must refuse with the closed-boundary reason, because the witness no
// longer holds the epoch that the upgrade wrote. The points after install-kv
// and install-files prove that the refusal comes before the rollback deletes a
// converted record or restores an object. The refusal changes no store and the
// operation is not rolled back.
func TestRollbackV12RefusesForeignWitness(t *testing.T) {
	for _, point := range []string{
		"recorded:" + stepClosedBoundary,
		"recorded:" + stepInstallKV,
		"recorded:" + stepInstallFiles,
		"recorded:" + stepProof,
	} {
		t.Run(point, func(t *testing.T) {
			const operationID = "su5-foreign-witness"
			h := newV12Harness(t)
			runUntil(t, h.runner, func() (Result, error) { return h.run(t, operationID) }, point)
			foreign, err := h.stores.Witness.Close(t.Context(), recovery.Record{DeploymentID: v12DeploymentID, Epoch: 1})
			if err != nil {
				t.Fatal(err)
			}
			before := h.state(t)

			result, err := h.runner.Rollback(t.Context(), h.request(operationID))
			if err == nil || !strings.Contains(err.Error(), "rollback: "+stepClosedBoundary) || result.Status == StatusRolledBack {
				t.Fatalf("rollback over a foreign witness record = %s, %v; want the closed-boundary refusal", result.Status, err)
			}
			h.refusedUnchanged(t, "rollback over a foreign witness record", before, foreign)
			if status := h.progress(t, operationID).Status; status == StatusRolledBack {
				t.Errorf("the journal status after the refused rollback = %s", status)
			}
		})
	}
}
