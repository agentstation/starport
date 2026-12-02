package jobs

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/repotest"
	"github.com/agentstation/starport/internal/routing"
	"github.com/agentstation/starport/internal/storage"
)

// newestJobLastScan answers a prefix scan with one chosen key last. A real
// backend scans in key or hash order, and a job key encodes the identifier and
// not the creation time, so any job can fall last. The test chooses the newest
// one.
type newestJobLastScan struct {
	storage.KVStore
	last string
}

func (s newestJobLastScan) ScanWithPrefix(ctx context.Context, prefix string, limit int) ([]string, error) {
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

// TestJobListReturnsTheNewestJobsWhateverTheScanOrder holds the listing to the
// newest jobs. A listing that took the first scanned keys and then sorted them
// could omit the job a caller just submitted.
func TestJobListReturnsTheNewestJobsWhateverTheScanOrder(t *testing.T) {
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		const account, limit = "account", 100
		start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		create := func(id string, created time.Time) {
			job, err := New(id, account, "deepinfra", "black-forest-labs/FLUX-1-dev", routing.OperationImagesGenerations, created)
			require.NoError(t, err)
			writer, err := OpenRepository(store)
			require.NoError(t, err)
			require.NoError(t, writer.Create(t.Context(), job))
		}
		var newest string
		for i := range limit + 1 {
			newest = fmt.Sprintf("job_%03d", i)
			create(newest, start.Add(time.Duration(i)*time.Minute))
		}
		// Two jobs with one creation time keep one order between reads.
		for _, id := range []string{"job_tie_b", "job_tie_a"} {
			create(id, start.Add(-time.Hour))
		}

		records, err := OpenRepository(newestJobLastScan{KVStore: store, last: storageKey(account, newest)})
		require.NoError(t, err)
		listed, err := records.List(t.Context(), account, limit)
		require.NoError(t, err)
		require.Len(t, listed, limit)
		require.Equal(t, newest, listed[0].ID)
		require.Equal(t, "job_001", listed[limit-1].ID)
		require.True(t, slices.IsSortedFunc(listed, func(a, b Job) int { return b.CreatedAt.Compare(a.CreatedAt) }))

		all, err := records.List(t.Context(), account, 1000)
		require.NoError(t, err)
		require.Len(t, all, limit+3)
		require.Equal(t, []string{"job_000", "job_tie_a", "job_tie_b"}, []string{all[limit].ID, all[limit+1].ID, all[limit+2].ID})
	})
}
