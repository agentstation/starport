package catalog

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	starmaperrors "github.com/agentstation/starmap/pkg/errors"
	"github.com/agentstation/starmap/runtime"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/storage"
)

// commitFleet returns a memory fleet session with one committed publication.
func commitFleet(t *testing.T) (*memoryFleet, *FleetStore, runtime.Lease, runtime.FleetPublication, runtime.FleetHead) {
	t.Helper()
	ctx := t.Context()
	memory := newMemoryFleet()
	fleet := memory.session()
	grant, err := fleet.AcquireLease(ctx, "owner", time.Minute)
	require.NoError(t, err)
	first := fleetTestPublication(t, grant, runtime.FleetHead{}, "first")
	head, err := fleet.CommitPublication(ctx, first)
	require.NoError(t, err)
	return memory, fleet, grant, first, head
}

// expireHeldLock ends the maintenance lock, as a read that outlasts the lock
// lifetime does. It reports whether the lock existed during the read.
func expireHeldLock(t *testing.T, memory *memoryFleet, fleet *FleetStore, held *bool) func(context.Context) {
	t.Helper()
	lock := fleet.prefix + "maintenance"
	return func(ctx context.Context) {
		_, _, err := memory.store.ReadWithLifetime(ctx, lock, fleetDescriptorMaxBytes)
		*held = !errors.Is(err, storage.ErrNotFound)
		memory.store.expire(lock)
	}
}

func TestFleetCommitReadsTheRetainedGenerationOutsideTheMaintenanceLock(t *testing.T) {
	memory, fleet, _, first, head := commitFleet(t)
	ctx := t.Context()
	again := first
	again.Expected = head
	var held bool
	slow := &slowPublicationRead{memoryIncarnationStore: memory.store, chunks: fleet.prefix + "blob:", during: expireHeldLock(t, memory, fleet, &held)}
	fleet.store = slow
	next, err := fleet.CommitPublication(ctx, again)
	require.NoError(t, err)
	require.True(t, slow.read, "the commit must read the retained generation")
	require.False(t, held, "the commit reads the retained generation before it takes the maintenance lock")
	fleet.store = memory.store
	current, err := fleet.CurrentHead(ctx)
	require.NoError(t, err)
	require.Equal(t, next, current)
	require.Equal(t, head.Revision+1, current.Revision)
}

func TestFleetCommitReadsTheRetainedReceiptOutsideTheMaintenanceLock(t *testing.T) {
	memory, fleet, _, first, head := commitFleet(t)
	ctx := t.Context()
	var held bool
	slow := &slowPublicationRead{memoryIncarnationStore: memory.store, chunks: fleet.prefix + "blob:", during: expireHeldLock(t, memory, fleet, &held)}
	fleet.store = slow
	retried, err := fleet.CommitPublication(ctx, first)
	require.NoError(t, err)
	require.Equal(t, head, retried, "an identical retry returns the committed head")
	require.True(t, slow.read, "the retry must read the retained receipt")
	require.False(t, held, "the retry reads the retained receipt before it takes the maintenance lock")
}

func TestFleetCommitConfirmsItsPreconditionsUnderTheLock(t *testing.T) {
	memory, fleet, grant, first, head := commitFleet(t)
	ctx := t.Context()
	again := first
	again.Expected = head
	other := memory.session()
	var moved runtime.FleetHead
	slow := &slowPublicationRead{memoryIncarnationStore: memory.store, chunks: fleet.prefix + "blob:", during: func(ctx context.Context) {
		// Another commit selects the next revision while this one reads.
		var err error
		moved, err = other.CommitPublication(ctx, fleetTestPublication(t, grant, head, "other"))
		require.NoError(t, err)
	}}
	fleet.store = slow
	_, err := fleet.CommitPublication(ctx, again)
	require.ErrorIs(t, err, starmaperrors.ErrConflict)
	require.True(t, slow.read, "the commit must read the retained generation")
	fleet.store = memory.store
	current, err := fleet.CurrentHead(ctx)
	require.NoError(t, err)
	require.Equal(t, moved, current, "a refused commit writes nothing")
}

func TestFleetCommitAcceptsAConcurrentIdenticalCommit(t *testing.T) {
	memory, fleet, _, first, head := commitFleet(t)
	ctx := t.Context()
	again := first
	again.Expected = head
	other := memory.session()
	var concurrent runtime.FleetHead
	slow := &slowPublicationRead{memoryIncarnationStore: memory.store, chunks: fleet.prefix + "blob:", during: func(ctx context.Context) {
		// An identical commit selects the same head while this one reads.
		var err error
		concurrent, err = other.CommitPublication(ctx, again)
		require.NoError(t, err)
	}}
	fleet.store = slow
	next, err := fleet.CommitPublication(ctx, again)
	require.NoError(t, err, "an identical commit returns the head that the other commit selected")
	require.True(t, slow.read, "the commit must read the retained generation")
	require.Equal(t, concurrent, next)
	require.Equal(t, head.Revision+1, next.Revision)
}

// lockObservingRead runs during at the first chunk read. Then it counts each
// chunk read that occurs while a maintenance lock exists.
type lockObservingRead struct {
	*memoryIncarnationStore
	chunks, lock string
	during       func(context.Context)
	started      bool
	locked       int
}

func (s *lockObservingRead) ReadWithLifetime(ctx context.Context, key string, maxBytes int) ([]byte, time.Duration, error) {
	if strings.HasPrefix(key, s.chunks) {
		if !s.started {
			s.started = true
			s.during(ctx)
		} else if _, _, err := s.memoryIncarnationStore.ReadWithLifetime(ctx, s.lock, fleetDescriptorMaxBytes); err == nil {
			s.locked++
		}
	}
	return s.memoryIncarnationStore.ReadWithLifetime(ctx, key, maxBytes)
}

func TestFleetCommitComparesAConcurrentIdenticalCommitOutsideTheMaintenanceLock(t *testing.T) {
	memory, fleet, _, first, head := commitFleet(t)
	ctx := t.Context()
	again := first
	again.Expected = head
	other := memory.session()
	var concurrent runtime.FleetHead
	observed := &lockObservingRead{memoryIncarnationStore: memory.store, chunks: fleet.prefix + "blob:", lock: fleet.prefix + "maintenance", during: func(ctx context.Context) {
		// An identical commit selects the same head while this one reads.
		var err error
		concurrent, err = other.CommitPublication(ctx, again)
		require.NoError(t, err)
	}}
	fleet.store = observed
	next, err := fleet.CommitPublication(ctx, again)
	require.NoError(t, err)
	require.Equal(t, concurrent, next)
	require.Zero(t, observed.locked, "the commit reads the concurrent publication without the maintenance lock")
}
