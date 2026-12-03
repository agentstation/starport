package recovery

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

// upgradeApprovalImage is a namespaced image at the closed epoch-1 boundary
// that the upgrade path writes before approval.
type upgradeApprovalImage struct {
	witness  *Witness
	kv       storage.KVStore
	backend  storage.IncarnationProvider
	identity string
	closed   Record
	keys     []string
}

// newUpgradeApprovalImage builds the image with the current writers, as the
// census H6 image did: an isolated PostgreSQL schema at the current
// migrations, one namespaced account record from account.Repository.Create,
// and the closed epoch-1 record from Witness.Initialize. The KV store holds no
// authority record and no catalog generation.
func newUpgradeApprovalImage(t *testing.T) upgradeApprovalImage {
	t.Helper()
	sqlURL, kvURL := os.Getenv("TEST_POSTGRES_URL"), os.Getenv("TEST_VALKEY_URL")
	if sqlURL == "" || kvURL == "" {
		t.Skip("UNVERIFIED: real PostgreSQL and Valkey are required")
	}
	db, err := sqlstore.Open(isolatedWitnessPostgres(t, sqlstore.Config{Type: sqlstore.TypePostgres, Postgres: sqlstore.PostgresConfig{URL: sqlURL}}))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.Migrate(t.Context()))
	witness, err := New(db)
	require.NoError(t, err)
	deployment := "upgrade-approval-" + rand.Text()
	kv, err := storage.OpenValkey(storage.ValkeyConfig{URL: kvURL, DeploymentID: deployment, AllowInsecure: true})
	require.NoError(t, err)
	t.Cleanup(func() {
		keys, err := kv.ScanWithPrefix(context.Background(), "", 1000)
		require.NoError(t, err)
		if len(keys) > 0 {
			require.NoError(t, kv.BatchDelete(context.Background(), keys))
		}
		require.NoError(t, kv.Close())
	})
	accounts, err := account.Open(kv)
	require.NoError(t, err)
	_, err = accounts.Create(t.Context(), account.Account{ID: "acct-ns", Name: "Namespaced account", Active: true})
	require.NoError(t, err)
	closed, err := witness.Initialize(t.Context(), deployment)
	require.NoError(t, err)
	backend := kv.(storage.IncarnationProvider)
	identity, err := backend.ObserveIncarnation(t.Context())
	require.NoError(t, err)
	keys, err := kv.ScanWithPrefix(t.Context(), "", 1000)
	require.NoError(t, err)
	slices.Sort(keys)
	require.NotEmpty(t, keys)
	require.NotContains(t, keys, authorityKey)
	return upgradeApprovalImage{witness: witness, kv: kv, backend: backend, identity: identity, closed: closed, keys: keys}
}

// requireUnchanged proves that a refusal wrote neither store.
func (i upgradeApprovalImage) requireUnchanged(t *testing.T, record Record) {
	t.Helper()
	current, err := i.witness.Current(t.Context(), record.DeploymentID)
	require.NoError(t, err)
	require.Equal(t, record, current)
	keys, err := i.kv.ScanWithPrefix(t.Context(), "", 1000)
	require.NoError(t, err)
	slices.Sort(keys)
	require.Equal(t, i.keys, keys)
}

func testUpgradeApproval(converted, proof string) UpgradeApproval {
	return UpgradeApproval{PathID: "v1.2", ConvertedDigest: historySHA256([]byte(converted)), ProofDigest: historySHA256([]byte(proof))}
}

func TestApproveUpgradeOpensClosedEpochOneWithCatalogGrant(t *testing.T) {
	image := newUpgradeApprovalImage(t)
	w := image.witness
	approval := testUpgradeApproval("converted", "proof")
	approved, err := w.ApproveUpgrade(t.Context(), image.backend, image.closed, image.identity, approval, "upgrade-operation")
	require.NoError(t, err)
	require.Equal(t, Record{DeploymentID: image.closed.DeploymentID, Epoch: 1, Open: true, BackendID: image.identity,
		Evidence: "upgrade:v1.2:" + approval.ConvertedDigest + ":" + approval.ProofDigest}, approved)
	current, err := w.Current(t.Context(), image.closed.DeploymentID)
	require.NoError(t, err)
	require.Equal(t, approved, current)
	guard, err := image.kv.Get(t.Context(), authorityKey)
	require.NoError(t, err)
	var stored authorityRecord
	require.NoError(t, json.Unmarshal(guard, &stored))
	require.Equal(t, authorityRecord{Version: 1, Approval: approved, OperationID: "upgrade-operation"}, stored)
	authority, err := w.OpenAuthority(t.Context(), image.backend, image.closed.DeploymentID)
	require.NoError(t, err)
	require.NoError(t, authority.Check(t.Context()))

	// The grant permits exactly one first publication.
	require.NoError(t, w.CheckBootstrap(t.Context(), approved))
	require.NoError(t, w.ConsumeBootstrap(t.Context(), approved))
	require.ErrorIs(t, w.CheckBootstrap(t.Context(), approved), ErrBootstrapConsumed)
	require.ErrorIs(t, w.ConsumeBootstrap(t.Context(), approved), ErrConflict)

	// An exact retry after success returns the record and grants nothing more.
	again, err := w.ApproveUpgrade(t.Context(), image.backend, image.closed, image.identity, approval, "upgrade-operation")
	require.NoError(t, err)
	require.Equal(t, approved, again)
	require.ErrorIs(t, w.CheckBootstrap(t.Context(), approved), ErrBootstrapConsumed)

	// A retry with other arguments refuses and changes nothing.
	for name, retry := range map[string]struct {
		approval  UpgradeApproval
		operation string
	}{
		"converted digest": {testUpgradeApproval("other", "proof"), "upgrade-operation"},
		"proof digest":     {testUpgradeApproval("converted", "other"), "upgrade-operation"},
		"operation":        {approval, "other-operation"},
	} {
		_, err := w.ApproveUpgrade(t.Context(), image.backend, image.closed, image.identity, retry.approval, retry.operation)
		require.ErrorIs(t, err, ErrConflict, name)
	}
	after, err := image.kv.Get(t.Context(), authorityKey)
	require.NoError(t, err)
	require.Equal(t, guard, after)
	current, err = w.Current(t.Context(), image.closed.DeploymentID)
	require.NoError(t, err)
	require.Equal(t, approved, current)
}

func TestApproveUpgradeRefusesLaterEpoch(t *testing.T) {
	image := newUpgradeApprovalImage(t)
	w := image.witness
	opened, err := w.Approve(t.Context(), image.closed, image.identity, "prior-recovery")
	require.NoError(t, err)
	epochTwo, err := w.Close(t.Context(), opened)
	require.NoError(t, err)
	require.Equal(t, int64(2), epochTwo.Epoch)
	require.False(t, epochTwo.Open)
	_, err = w.ApproveUpgrade(t.Context(), image.backend, epochTwo, image.identity, testUpgradeApproval("converted", "proof"), "upgrade-operation")
	require.ErrorIs(t, err, ErrConflict)
	// The stale epoch-1 record also refuses against the epoch-2 row.
	_, err = w.ApproveUpgrade(t.Context(), image.backend, image.closed, image.identity, testUpgradeApproval("converted", "proof"), "upgrade-operation")
	require.ErrorIs(t, err, ErrConflict)
	image.requireUnchanged(t, epochTwo)
}

func TestApproveUpgradeRefusesOpenRecord(t *testing.T) {
	image := newUpgradeApprovalImage(t)
	w := image.witness
	opened, err := w.Approve(t.Context(), image.closed, image.identity, "prior-recovery")
	require.NoError(t, err)
	_, err = w.ApproveUpgrade(t.Context(), image.backend, opened, image.identity, testUpgradeApproval("converted", "proof"), "upgrade-operation")
	require.ErrorIs(t, err, ErrConflict)
	// The stale closed record also refuses against the open row.
	_, err = w.ApproveUpgrade(t.Context(), image.backend, image.closed, image.identity, testUpgradeApproval("converted", "proof"), "upgrade-operation")
	require.ErrorIs(t, err, ErrConflict)
	image.requireUnchanged(t, opened)
}

func TestApproveUpgradeRefusesInvalidApproval(t *testing.T) {
	image := newUpgradeApprovalImage(t)
	valid := testUpgradeApproval("converted", "proof")
	for name, approval := range map[string]UpgradeApproval{
		"empty path":       {PathID: "", ConvertedDigest: valid.ConvertedDigest, ProofDigest: valid.ProofDigest},
		"colon path":       {PathID: "v1:2", ConvertedDigest: valid.ConvertedDigest, ProofDigest: valid.ProofDigest},
		"space path":       {PathID: "v1 2", ConvertedDigest: valid.ConvertedDigest, ProofDigest: valid.ProofDigest},
		"long path":        {PathID: strings.Repeat("p", 65), ConvertedDigest: valid.ConvertedDigest, ProofDigest: valid.ProofDigest},
		"no proof digest":  {PathID: "v1.2", ConvertedDigest: valid.ConvertedDigest},
		"no converted":     {PathID: "v1.2", ProofDigest: valid.ProofDigest},
		"uppercase digest": {PathID: "v1.2", ConvertedDigest: strings.ToUpper(valid.ConvertedDigest), ProofDigest: valid.ProofDigest},
		"prefixed digest":  {PathID: "v1.2", ConvertedDigest: valid.ConvertedDigest, ProofDigest: "sha256:" + valid.ProofDigest},
		"short proof":      {PathID: "v1.2", ConvertedDigest: valid.ConvertedDigest, ProofDigest: valid.ProofDigest[:62]},
	} {
		_, err := image.witness.ApproveUpgrade(t.Context(), image.backend, image.closed, image.identity, approval, "upgrade-operation")
		require.Error(t, err, name)
	}
	_, err := image.witness.ApproveUpgrade(t.Context(), image.backend, image.closed, image.identity, valid, "")
	require.ErrorIs(t, err, ErrConflict, "an operation ID is required")
	_, err = image.witness.ApproveUpgrade(t.Context(), nil, image.closed, image.identity, valid, "upgrade-operation")
	require.ErrorIs(t, err, ErrConflict, "a backend is required")
	image.requireUnchanged(t, image.closed)
}

var errUpgradeProcessExit = errors.New("simulated process exit after the KV authority write")

// exitAfterAuthorityWrite commits the real KV authority write and then fails,
// as a process exit between the KV write and the SQL update does.
type exitAfterAuthorityWrite struct{ storage.IncarnationProvider }

func (b exitAfterAuthorityWrite) BindIncarnation(ctx context.Context, identity string) (storage.IncarnationStore, error) {
	bound, err := b.IncarnationProvider.BindIncarnation(ctx, identity)
	if err != nil {
		return nil, err
	}
	return exitAfterWriteStore{bound}, nil
}

type exitAfterWriteStore struct{ storage.IncarnationStore }

func (s exitAfterWriteStore) CompareAndSwap(ctx context.Context, mutations []storage.CompareAndSwapMutation, keys ...string) error {
	if err := s.IncarnationStore.CompareAndSwap(ctx, mutations, keys...); err != nil {
		return err
	}
	return errUpgradeProcessExit
}

func TestApproveUpgradeInterruptedAfterAuthorityWrite(t *testing.T) {
	image := newUpgradeApprovalImage(t)
	w := image.witness
	approval := testUpgradeApproval("converted", "proof")
	_, err := w.ApproveUpgrade(t.Context(), exitAfterAuthorityWrite{image.backend}, image.closed, image.identity, approval, "upgrade-operation")
	require.ErrorIs(t, err, errUpgradeProcessExit)

	// The KV record exists, but the SQL record stays closed and grants nothing.
	guard, err := image.kv.Get(t.Context(), authorityKey)
	require.NoError(t, err)
	current, err := w.Current(t.Context(), image.closed.DeploymentID)
	require.NoError(t, err)
	require.Equal(t, image.closed, current)
	_, err = w.OpenAuthority(t.Context(), image.backend, image.closed.DeploymentID)
	require.ErrorIs(t, err, ErrClosed)

	// A different retry refuses and keeps the interrupted state.
	for name, retry := range map[string]struct {
		approval  UpgradeApproval
		operation string
	}{
		"converted digest": {testUpgradeApproval("other", "proof"), "upgrade-operation"},
		"proof digest":     {testUpgradeApproval("converted", "other"), "upgrade-operation"},
		"operation":        {approval, "other-operation"},
	} {
		_, err := w.ApproveUpgrade(t.Context(), image.backend, image.closed, image.identity, retry.approval, retry.operation)
		require.ErrorIs(t, err, ErrConflict, name)
	}
	after, err := image.kv.Get(t.Context(), authorityKey)
	require.NoError(t, err)
	require.Equal(t, guard, after)
	current, err = w.Current(t.Context(), image.closed.DeploymentID)
	require.NoError(t, err)
	require.Equal(t, image.closed, current)

	// The exact retry finishes the same record with the grant.
	approved, err := w.ApproveUpgrade(t.Context(), image.backend, image.closed, image.identity, approval, "upgrade-operation")
	require.NoError(t, err)
	require.True(t, approved.Open)
	require.Equal(t, "upgrade:v1.2:"+approval.ConvertedDigest+":"+approval.ProofDigest, approved.Evidence)
	after, err = image.kv.Get(t.Context(), authorityKey)
	require.NoError(t, err)
	require.Equal(t, guard, after, "the retry reuses the interrupted KV record")
	current, err = w.Current(t.Context(), image.closed.DeploymentID)
	require.NoError(t, err)
	require.Equal(t, approved, current)
	require.NoError(t, w.CheckBootstrap(t.Context(), approved))
	_, err = w.OpenAuthority(t.Context(), image.backend, image.closed.DeploymentID)
	require.NoError(t, err)
}

// TestApproveUpgradeContrastApproveAuthority keeps the SU8 fail-before fact:
// the existing ApproveAuthority opens the same image but grants no catalog.
func TestApproveUpgradeContrastApproveAuthority(t *testing.T) {
	image := newUpgradeApprovalImage(t)
	evidence, err := testUpgradeApproval("converted", "proof").Evidence()
	require.NoError(t, err)
	approved, err := image.witness.ApproveAuthority(t.Context(), image.backend, image.closed, image.identity, evidence, "upgrade-operation")
	require.NoError(t, err)
	require.ErrorIs(t, image.witness.CheckBootstrap(t.Context(), approved), ErrBootstrapConsumed)
}
