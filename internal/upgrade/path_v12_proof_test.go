package upgrade

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/agentstation/starport/internal/recovery"
)

// closedWitness checks that the witness still holds the closed epoch-1
// record, so no approval opened the deployment.
func (h *v12Harness) closedWitness(t *testing.T) {
	t.Helper()
	current, err := h.stores.Witness.Current(t.Context(), v12DeploymentID)
	if err != nil || current != (recovery.Record{DeploymentID: v12DeploymentID, Epoch: 1}) {
		t.Errorf("witness = %+v, %v; want the closed epoch 1", current, err)
	}
}

// putObject writes one raw object under the prefix, as a writer that the
// fence did not stop would.
func (f upgradeFixture) putObject(t *testing.T, name string, body string) {
	t.Helper()
	_, err := fixtureS3(f).PutObject(t.Context(), &s3.PutObjectInput{
		Bucket: aws.String(f.bucket), Key: aws.String(f.prefix + "/" + name), Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f upgradeFixture) deleteObject(t *testing.T, name string) {
	t.Helper()
	_, err := fixtureS3(f).DeleteObject(t.Context(), &s3.DeleteObjectInput{Bucket: aws.String(f.bucket), Key: aws.String(f.prefix + "/" + name)})
	if err != nil {
		t.Fatal(err)
	}
}

// TestRunV12ProofRefusesChangedStores changes one store after install-files
// is recorded and before proof runs in the same process. The proof step must
// refuse each change, record no proof, and leave the witness closed.
func TestRunV12ProofRefusesChangedStores(t *testing.T) {
	const operationID = "su5-proof"
	for _, row := range []struct {
		name   string
		change func(t *testing.T, h *v12Harness)
		want   string
	}{
		{
			name: "installed keyspace",
			change: func(t *testing.T, h *v12Harness) {
				// A usage record is a copied record that no reference
				// check reads, so only the keyspace compare sees it. The
				// write also removes its expiry.
				for _, key := range slices.Sorted(maps.Keys(h.f.keyspace(t))) {
					if strings.HasPrefix(key, "{") && strings.Contains(key, "}kv:usage:v1:") {
						h.f.setKey(t, key, []byte("changed after install-kv"))
						return
					}
				}
				t.Fatal("no namespaced usage key")
			},
			want: "the installed keyspace differs from the conversion",
		},
		{
			name: "source keyspace",
			change: func(t *testing.T, h *v12Harness) {
				h.f.setKey(t, "su5:after-fence", []byte("a write that the fence missed"))
			},
			want: "the source keyspace changed after the fence",
		},
		{
			name: "extra flat object",
			change: func(t *testing.T, h *v12Harness) {
				h.f.putObject(t, "su5-after-install", "an object that the fence missed")
			},
			want: "capture the proof: blob: backup found an unsupported object address",
		},
		{
			name: "extra publication",
			change: func(t *testing.T, h *v12Harness) {
				if _, err := h.stores.Objects.Publish(t.Context(), "su5-after-install", strings.NewReader("a publication that the fence missed")); err != nil {
					t.Fatal(err)
				}
			},
			want: "the installed objects differ from the captured source objects",
		},
		{
			name: "missing publication",
			change: func(t *testing.T, h *v12Harness) {
				for name := range h.f.objectListing(t) {
					if strings.HasPrefix(name, "retained-v1/") {
						h.f.deleteObject(t, name)
						return
					}
				}
				t.Fatal("no publication after install-files")
			},
			want: "proof bundle: recovery reference check failed",
		},
	} {
		t.Run(row.name, func(t *testing.T) {
			h := newV12Harness(t)
			h.runner.crash = func(point string) {
				if point == "recorded:"+stepInstallFiles {
					row.change(t, h)
				}
			}
			result, err := h.run(t, operationID)
			h.runner.crash = nil
			if err == nil || !strings.Contains(err.Error(), "apply upgrade step "+stepProof) || !strings.Contains(err.Error(), row.want) {
				t.Fatalf("run after a changed %s = %s, %v; want the proof refusal %q", row.name, result.Status, err, row.want)
			}
			if _, ok := h.progress(t, operationID).Bindings[bindProof]; ok {
				t.Error("the refused proof bound a proof digest")
			}
			h.closedWitness(t)
		})
	}
}

// TestRunV12ResumeRefusesDamagedProofBundle damages the journal's proof
// bundle after the proof step is recorded. The resume must refuse at the
// proof step with ErrJournalMismatch and must not approve.
func TestRunV12ResumeRefusesDamagedProofBundle(t *testing.T) {
	const operationID = "su5-proof-damaged"
	h := newV12Harness(t)
	runUntil(t, h.runner, func() (Result, error) { return h.run(t, operationID) }, "recorded:"+stepProof)
	bundle := filepath.Join(h.operation(t, operationID).DirectoryPath(), proofBundleDir)
	entries, err := os.ReadDir(bundle)
	if err != nil || len(entries) == 0 {
		t.Fatalf("read the proof bundle: %d entries, %v", len(entries), err)
	}
	damaged := ""
	for _, entry := range entries {
		if !entry.IsDir() {
			damaged = filepath.Join(bundle, entry.Name())
			break
		}
	}
	if damaged == "" {
		t.Fatal("the proof bundle holds no file")
	}
	if err := os.WriteFile(damaged, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = h.run(t, operationID)
	if !errors.Is(err, ErrJournalMismatch) || !strings.Contains(err.Error(), "step "+stepProof) {
		t.Fatalf("resume with a damaged proof bundle (%s) = %v; want %v at the proof step", filepath.Base(damaged), err, ErrJournalMismatch)
	}
	h.closedWitness(t)
}

// TestApproveV12Refusals covers the approve refusals that a run can reach and
// the error branches of the approve functions.
//
// Before proof, applyApprove refuses, because the journal has no proof to
// approve. After proof, applyApprove returns the error of a KV store that does
// not open and of an incarnation read that the context stops. Before approve,
// verifyApprove refuses, because the witness is not open with this approval.
// A witness with no record for the deployment makes inspectApprove and the
// finish gate return the read error. An authority record that another writer
// put in the namespace after proof makes ApproveUpgrade refuse. The witness
// stays closed after each refusal.
func TestApproveV12Refusals(t *testing.T) {
	const operationID = "su5-approve"
	h := newV12Harness(t)
	path := &v12Path{stores: h.stores}
	runUntil(t, h.runner, func() (Result, error) { return h.run(t, operationID) }, "recorded:"+stepInstallFiles)
	if _, err := path.applyApprove(t.Context(), h.operation(t, operationID)); err == nil || !strings.Contains(err.Error(), "no conversion and proof to approve") {
		t.Errorf("apply approve before proof = %v; want the refusal", err)
	}
	h.closedWitness(t)

	runUntil(t, h.runner, func() (Result, error) { return h.run(t, operationID) }, "recorded:"+stepProof)
	operation := h.operation(t, operationID)
	unopened := h.stores
	unopened.KV.DeploymentID = ""
	if _, err := (&v12Path{stores: unopened}).applyApprove(t.Context(), operation); err == nil || !strings.Contains(err.Error(), "durable KV deployment identity") {
		t.Errorf("apply approve with a KV store that does not open = %v; want the open error", err)
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := path.applyApprove(stopped, operation); !errors.Is(err, context.Canceled) {
		t.Errorf("apply approve with a stopped context = %v; want %v from the incarnation read", err, context.Canceled)
	}
	h.closedWitness(t)

	if err := path.verifyApprove(t.Context(), operation, nil); err == nil || !strings.Contains(err.Error(), "not open with this approval") {
		t.Errorf("verify approve before approve = %v; want the refusal", err)
	}
	other := h.stores
	other.DeploymentID = "su5-other-deployment"
	elsewhere := &v12Path{stores: other}
	if _, err := elsewhere.inspectApprove(t.Context(), operation); !errors.Is(err, recovery.ErrClosed) {
		t.Errorf("inspect approve with no witness record = %v; want %v", err, recovery.ErrClosed)
	}
	if err := elsewhere.gatewayStarted(t.Context(), operation); !errors.Is(err, recovery.ErrClosed) {
		t.Errorf("finish gate with no witness record = %v; want %v", err, recovery.ErrClosed)
	}

	h.f.setKey(t, namespacedKey(t, authorityKey), []byte("an authority record of another writer"))
	_, err := h.run(t, operationID)
	if err == nil || !strings.Contains(err.Error(), "apply upgrade step "+stepApprove) {
		t.Fatalf("approve over another authority record = %v; want the approve refusal", err)
	}
	h.closedWitness(t)
}
