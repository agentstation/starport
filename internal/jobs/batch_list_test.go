package jobs

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/repotest"
	"github.com/agentstation/starport/internal/storage"
)

// newestLastScan answers a prefix scan with one chosen key last. A real backend
// scans in key or hash order, and a batch key encodes a random identifier, so
// any batch can fall last. The test chooses the newest one.
type newestLastScan struct {
	storage.KVStore
	last string
}

func (s newestLastScan) ScanWithPrefix(ctx context.Context, prefix string, limit int) ([]string, error) {
	keys, err := s.KVStore.ScanWithPrefix(ctx, prefix, 0)
	if err != nil {
		return nil, err
	}
	slices.Sort(keys)
	if index := slices.Index(keys, s.last); index >= 0 {
		keys = append(slices.Delete(keys, index, index+1), s.last)
	}
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	return keys, nil
}

// TestBatchListReturnsTheNewestBatchesWhateverTheScanOrder holds the listing
// to the newest batches. A listing that took the first scanned keys and then
// sorted them could omit the batch a caller just submitted.
func TestBatchListReturnsTheNewestBatchesWhateverTheScanOrder(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		const account, limit = "account", 100
		start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		writer, err := OpenBatchRepository(store)
		require.NoError(t, err)
		var newest string
		for i := range limit + 1 {
			id := fmt.Sprintf("batch-%03d", i)
			batch, err := NewBatch(id, account, "/v1/chat/completions", "input", start.Add(time.Duration(i)*time.Minute))
			require.NoError(t, err)
			require.NoError(t, writer.Create(t.Context(), batch))
			newest = id
		}
		// Two batches with one creation time keep one order between reads.
		for _, id := range []string{"batch-tie-b", "batch-tie-a"} {
			batch, err := NewBatch(id, account, "/v1/chat/completions", "input", start.Add(-time.Hour))
			require.NoError(t, err)
			require.NoError(t, writer.Create(t.Context(), batch))
		}

		records, err := OpenBatchRepository(newestLastScan{KVStore: store, last: batchStorageKey(account, newest)})
		require.NoError(t, err)
		listed, err := records.List(t.Context(), account, limit)
		require.NoError(t, err)
		require.Len(t, listed, limit)
		require.Equal(t, newest, listed[0].ID)
		require.Equal(t, "batch-001", listed[limit-1].ID)
		require.True(t, slices.IsSortedFunc(listed, func(a, b Batch) int { return b.CreatedAt.Compare(a.CreatedAt) }))

		all, err := records.List(t.Context(), account, 1000)
		require.NoError(t, err)
		require.Len(t, all, limit+3)
		require.Equal(t, []string{"batch-000", "batch-tie-a", "batch-tie-b"}, []string{all[limit].ID, all[limit+1].ID, all[limit+2].ID})
	})
}
