package catalog

import (
	"context"
	"strings"
	"testing"
	"time"

	starmaperrors "github.com/agentstation/starmap/pkg/errors"
	"github.com/agentstation/starmap/runtime"
	"github.com/stretchr/testify/require"
)

// slowPublicationRead runs one action at the first publication chunk read. It
// stands for a full catalog read that takes longer than the maintenance lock
// lifetime, as a read under the race detector and a loaded machine does.
type slowPublicationRead struct {
	*memoryIncarnationStore
	chunks string
	during func(context.Context)
	read   bool
}

func (s *slowPublicationRead) ReadWithLifetime(ctx context.Context, key string, maxBytes int) ([]byte, time.Duration, error) {
	if !s.read && strings.HasPrefix(key, s.chunks) {
		s.read = true
		s.during(ctx)
	}
	return s.memoryIncarnationStore.ReadWithLifetime(ctx, key, maxBytes)
}

// acceptanceFleet returns a memory fleet session with an accepted first head
// and a committed second head that waits for acceptance.
func acceptanceFleet(t *testing.T) (*memoryFleet, *FleetStore, runtime.Lease, runtime.FleetHead, runtime.FleetHead) {
	t.Helper()
	ctx := t.Context()
	memory := newMemoryFleet()
	fleet := memory.session()
	grant, err := fleet.AcquireLease(ctx, "owner", time.Minute)
	require.NoError(t, err)
	first, err := fleet.CommitPublication(ctx, fleetTestPublication(t, grant, runtime.FleetHead{}, "first"))
	require.NoError(t, err)
	require.NoError(t, fleet.AcceptPublication(ctx, first, runtime.FleetHead{}))
	next, err := fleet.CommitPublication(ctx, fleetTestPublication(t, grant, first, "next"))
	require.NoError(t, err)
	return memory, fleet, grant, first, next
}

func TestFleetAcceptanceReadsThePublicationOutsideTheMaintenanceLock(t *testing.T) {
	memory, fleet, _, first, next := acceptanceFleet(t)
	ctx := t.Context()
	lock := fleet.prefix + "maintenance"
	slow := &slowPublicationRead{memoryIncarnationStore: memory.store, chunks: fleet.prefix + "blob:", during: func(context.Context) {
		// A read that outlasts the lock lifetime ends a lock held during the read.
		memory.store.expire(lock)
	}}
	fleet.store = slow
	require.NoError(t, fleet.AcceptPublication(ctx, next, first))
	require.True(t, slow.read, "the acceptance must read the candidate publication")
	fleet.store = memory.store
	accepted, err := fleet.AcceptedPublication(ctx)
	require.NoError(t, err)
	require.Equal(t, next, accepted.Head)
	history, err := fleet.AcceptedHistory(ctx)
	require.NoError(t, err)
	require.Len(t, history, 2)
}

func TestFleetAcceptanceConfirmsItsPreconditionsUnderTheLock(t *testing.T) {
	memory, fleet, grant, first, next := acceptanceFleet(t)
	ctx := t.Context()
	third, err := fleet.CommitPublication(ctx, fleetTestPublication(t, grant, next, "third"))
	require.NoError(t, err)
	other := memory.session()
	slow := &slowPublicationRead{memoryIncarnationStore: memory.store, chunks: fleet.prefix + "blob:", during: func(ctx context.Context) {
		// Another acceptance completes while this one reads its candidate.
		require.NoError(t, other.AcceptPublication(ctx, third, first))
	}}
	fleet.store = slow
	err = fleet.AcceptPublication(ctx, next, first)
	require.ErrorIs(t, err, starmaperrors.ErrConflict)
	require.True(t, slow.read, "the acceptance must read the candidate publication")
	fleet.store = memory.store
	accepted, err := fleet.AcceptedPublication(ctx)
	require.NoError(t, err)
	require.Equal(t, third, accepted.Head, "a refused acceptance writes nothing")
}

func TestFleetAcceptanceRefusesARetainedPublicationThatDiffersFromTheRead(t *testing.T) {
	_, fleet, _, _, next := acceptanceFleet(t)
	ctx := t.Context()
	blob, _, err := fleet.readCandidate(ctx, next)
	require.NoError(t, err)
	m, err := fleet.maintain(ctx)
	require.NoError(t, err)
	defer m.finish()
	require.NoError(t, m.confirmRetained(ctx, blob))
	changed := blob
	changed.ID = "another-" + blob.ID
	require.ErrorIs(t, m.confirmRetained(ctx, changed), starmaperrors.ErrConflict, "a different blob is not the decoded publication")
	changed = blob
	changed.Record.Digest = strings.Repeat("0", len(blob.Record.Digest))
	require.ErrorIs(t, m.confirmRetained(ctx, changed), starmaperrors.ErrConflict, "different bytes are not the decoded publication")
}
