package ratelimit

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/storage"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// fencedStore is one store that a fenced repository can open twice: as the
// authority it writes through and as the plain store a test inspects.
type fencedStore interface {
	storage.KVStore
	storage.TimeBoundStore
}

func openFencedBadger(t *testing.T) fencedStore {
	t.Helper()
	store, err := storage.OpenBadger(storage.BadgerConfig{
		Path:         t.TempDir(),
		SyncWrites:   true,
		Compression:  "snappy",
		NumVersions:  1,
		NumLevelZero: 5,
		MemTableSize: 64 << 20,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestFencedRateLimitRepositoryContract runs the repository contract through
// the authority seam. On Valkey the authority is the incarnation-bound store,
// so each counter write runs the same identity check as a budget write.
func TestFencedRateLimitRepositoryContract(t *testing.T) {
	t.Run("badger", func(t *testing.T) {
		store := openFencedBadger(t)
		clock := &fakeClock{now: time.Unix(100, 0).UTC()}
		repository, err := OpenFenced(store, clock)
		require.NoError(t, err)
		requireRateLimitContract(t, store, repository, clock)
	})
	t.Run("valkey-incarnation", func(t *testing.T) {
		url := os.Getenv("TEST_VALKEY_URL")
		if url == "" {
			t.Skip("UNVERIFIED: TEST_VALKEY_URL is not set")
		}
		kv, err := storage.OpenValkey(storage.ValkeyConfig{DeploymentID: "contract-tests", URL: url})
		require.NoError(t, err)
		t.Cleanup(func() { _ = kv.Close() })
		provider, ok := kv.(storage.IncarnationProvider)
		require.True(t, ok)
		identity, err := provider.ObserveIncarnation(t.Context())
		require.NoError(t, err)
		bound, err := provider.BindIncarnation(t.Context(), identity)
		require.NoError(t, err)
		authority, ok := bound.(storage.TimeBoundStore)
		require.True(t, ok)
		clock := &fakeClock{now: time.Unix(100, 0).UTC()}
		repository, err := OpenFenced(authority, clock)
		require.NoError(t, err)
		requireRateLimitContract(t, kv, repository, clock)

	})
}

// refusingAuthority stands for a recovery authority that refuses each write,
// as the budget authority does after a primary promotion.
type refusingAuthority struct {
	storage.TimeBoundStore
	refusal error
	reads   atomic.Int64
	writes  atomic.Int64
	windows []storage.TimeWindow
}

func (a *refusingAuthority) ReadWithLifetime(ctx context.Context, key string, maxBytes int) ([]byte, time.Duration, error) {
	a.reads.Add(1)
	return a.TimeBoundStore.ReadWithLifetime(ctx, key, maxBytes)
}

func (a *refusingAuthority) CompareAndSwapInWindow(ctx context.Context, mutations []storage.CompareAndSwapMutation, window storage.TimeWindow) error {
	a.writes.Add(1)
	a.windows = append(a.windows, window)
	if a.refusal != nil {
		return a.refusal
	}
	return a.TimeBoundStore.CompareAndSwapInWindow(ctx, mutations, window)
}

// TestFencedRateLimitRefusalWritesNothing proves the seam: a refused counter
// write is an error, it writes no record, and the repository does not retry
// it. A retry is only for a conflict between two gateways.
func TestFencedRateLimitRefusalWritesNothing(t *testing.T) {
	recoveryClosed := errors.New("recovery approval closed")
	for name, refusal := range map[string]error{
		"incarnation-changed": storage.ErrIncarnationChanged,
		"recovery-closed":     recoveryClosed,
	} {
		t.Run(name, func(t *testing.T) {
			store := openFencedBadger(t)
			authority := &refusingAuthority{TimeBoundStore: store}
			repository, err := OpenFenced(authority, nil)
			require.NoError(t, err)
			subject := "api_key:" + uuid.NewString()

			allowed, err := repository.Consume(t.Context(), subject, 2, time.Minute)
			require.NoError(t, err)
			require.True(t, allowed.Allowed)
			require.EqualValues(t, 1, authority.reads.Load(), "the repository reads through the authority")
			require.EqualValues(t, 1, authority.writes.Load(), "the repository writes through the authority")
			require.Equal(t, []storage.TimeWindow{{}}, authority.windows, "a counter write names no time window")
			ttl, err := store.GetTTL(t.Context(), storageKey(subject))
			require.NoError(t, err)
			require.Positive(t, ttl, "a fenced counter keeps its window lifetime")
			before, err := store.Get(t.Context(), storageKey(subject))
			require.NoError(t, err)

			authority.refusal = refusal
			_, err = repository.Consume(t.Context(), subject, 2, time.Minute)
			require.ErrorIs(t, err, refusal)
			require.EqualValues(t, 2, authority.writes.Load(), "a refusal is not retried")
			after, err := store.Get(t.Context(), storageKey(subject))
			require.NoError(t, err)
			require.Equal(t, before, after, "a refused write leaves the counter unchanged")

			fresh := "api_key:" + uuid.NewString()
			_, err = repository.Consume(t.Context(), fresh, 2, time.Minute)
			require.ErrorIs(t, err, refusal)
			_, err = store.Get(t.Context(), storageKey(fresh))
			require.ErrorIs(t, err, storage.ErrNotFound, "a refused first write creates no counter")
		})
	}
}

func TestFencedRateLimitRefusesOversizedRecord(t *testing.T) {
	store := openFencedBadger(t)
	repository, err := OpenFenced(store, nil)
	require.NoError(t, err)
	subject := "oversized:" + uuid.NewString()
	require.NoError(t, store.Set(t.Context(), storageKey(subject), make([]byte, maxRecordBytes+1)))
	_, err = repository.Consume(t.Context(), subject, 1, time.Minute)
	require.ErrorIs(t, err, ErrCorruptRecord)
	require.ErrorIs(t, err, storage.ErrValueTooLarge)
}

func TestOpenFencedRequiresAuthority(t *testing.T) {
	_, err := OpenFenced(nil, nil)
	require.ErrorIs(t, err, ErrRepositoryRequired)
}
