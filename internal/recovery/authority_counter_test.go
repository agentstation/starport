package recovery

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

type promotedStore struct{ storage.TimeBoundStore }

func (promotedStore) CompareAndSwapInWindow(context.Context, []storage.CompareAndSwapMutation, storage.TimeWindow) error {
	return storage.ErrIncarnationChanged
}

// TestRecoveryAuthorityCounterWriteUsesNativeGuard pins what a counter write
// checks. The native epoch record and the backend incarnation refuse it. A
// counter race stays a retryable conflict. A closed SQL approval on the same
// approved node does not refuse it until the authority reads that approval.
func TestRecoveryAuthorityCounterWriteUsesNativeGuard(t *testing.T) {
	url := os.Getenv("TEST_VALKEY_URL")
	if url == "" {
		t.Skip("UNVERIFIED: the native counter guard requires Valkey")
	}
	db, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypeSQLite, SQLite: sqlstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "witness.db")}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.Migrate(t.Context()))
	witness, err := New(db)
	require.NoError(t, err)
	deployment := "counter-recovery-" + rand.Text()
	store, err := storage.OpenValkey(storage.ValkeyConfig{DeploymentID: deployment, URL: url})
	require.NoError(t, err)
	keys := []string{authorityKey, "counter", "closed-counter", "stale-counter", "promoted-counter"}
	t.Cleanup(func() {
		require.NoError(t, store.BatchDelete(context.Background(), keys))
		require.NoError(t, store.Close())
	})
	backend := store.(storage.IncarnationProvider)
	identity, err := backend.ObserveIncarnation(t.Context())
	require.NoError(t, err)
	closed, err := witness.Initialize(t.Context(), deployment)
	require.NoError(t, err)
	approved, err := witness.ApproveAuthority(t.Context(), backend, closed, identity, "counter-fixture", "first")
	require.NoError(t, err)
	authority, err := witness.OpenAuthority(t.Context(), backend, deployment)
	require.NoError(t, err)
	retained, err := witness.OpenAuthority(t.Context(), backend, deployment)
	require.NoError(t, err)

	write := storage.CompareAndSwapMutation{Key: "counter", NewValue: []byte("1"), TTL: time.Minute}
	require.NoError(t, authority.CompareAndSwapCounter(t.Context(), write))
	value, lifetime, err := authority.ReadWithLifetime(t.Context(), "counter", 64)
	require.NoError(t, err)
	require.Equal(t, "1", string(value))
	require.Positive(t, lifetime, "a counter keeps its window lifetime")

	require.ErrorIs(t, authority.CompareAndSwapCounter(t.Context(), write), storage.ErrConflict, "a counter race stays retryable")
	require.NoError(t, authority.CheckAdmission(), "a counter race does not withdraw admission")
	require.ErrorIs(t, authority.CompareAndSwapCounter(t.Context(), storage.CompareAndSwapMutation{Key: authorityKey, NewValue: []byte("x")}), storage.ErrInvalidMutation)

	closed, err = witness.Close(t.Context(), approved)
	require.NoError(t, err)
	require.NoError(t, authority.CompareAndSwapCounter(t.Context(), storage.CompareAndSwapMutation{Key: "closed-counter", NewValue: []byte("1")}),
		"a closed approval on the same node does not refuse a counter write before the authority reads it")
	require.ErrorIs(t, authority.Check(t.Context()), ErrClosed)
	require.ErrorIs(t, authority.CompareAndSwapCounter(t.Context(), storage.CompareAndSwapMutation{Key: "counter", ExpectedValue: []byte("1"), NewValue: []byte("2")}), ErrClosed,
		"an observed withdrawal refuses each later counter write")

	_, err = witness.ApproveAuthority(t.Context(), backend, closed, identity, "counter-reconciled-fixture", "second")
	require.NoError(t, err)
	err = retained.CompareAndSwapCounter(t.Context(), storage.CompareAndSwapMutation{Key: "stale-counter", NewValue: []byte("1")})
	require.ErrorIs(t, err, ErrClosed, "a replaced epoch record refuses the write")
	require.NotErrorIs(t, err, storage.ErrConflict, "a replaced epoch record is not a retryable counter race")
	require.ErrorIs(t, retained.CheckAdmission(), ErrClosed, "a replaced epoch record withdraws admission")
	_, err = store.Get(t.Context(), "stale-counter")
	require.ErrorIs(t, err, storage.ErrNotFound)

	current, err := witness.OpenAuthority(t.Context(), backend, deployment)
	require.NoError(t, err)
	current.store = promotedStore{current.store}
	require.ErrorIs(t, current.CompareAndSwapCounter(t.Context(), storage.CompareAndSwapMutation{Key: "promoted-counter", NewValue: []byte("1")}), storage.ErrIncarnationChanged)
	require.ErrorIs(t, current.CheckAdmission(), ErrClosed, "a changed incarnation withdraws admission")
	_, err = store.Get(t.Context(), "promoted-counter")
	require.ErrorIs(t, err, storage.ErrNotFound)
}
