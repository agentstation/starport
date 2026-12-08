package reservation

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// An undispatched release returns capacity only from a dispatched attempt that
// no job owns. Every other state keeps its hold.
func TestReleaseUndispatched(t *testing.T) {
	for _, backend := range []string{"badger", "valkey"} {
		t.Run(backend, func(t *testing.T) {
			f := openFixture(t, backend)
			admit := func(t *testing.T, begin bool) Attempt {
				t.Helper()
				attempt := attemptFixture()
				f.provision(t, &attempt)
				_, err := f.repository.Reserve(t.Context(), attempt)
				require.NoError(t, err)
				if begin {
					require.NoError(t, f.repository.Begin(t.Context(), attempt.ID))
				}
				return attempt
			}
			held := func(t *testing.T, attempt Attempt, reserved int64) {
				t.Helper()
				for _, rule := range attempt.Rules {
					state, err := f.repository.Window(t.Context(), rule.Meter, f.now)
					require.NoError(t, err)
					require.Equal(t, reserved, state.Reserved)
					require.Zero(t, state.Consumed)
				}
			}
			t.Run("dispatched attempt settles at zero once", func(t *testing.T) {
				attempt := admit(t, true)
				require.NoError(t, f.repository.ReleaseUndispatched(t.Context(), attempt.ID))
				require.NoError(t, f.repository.ReleaseUndispatched(t.Context(), attempt.ID), "an exact retry completes")
				held(t, attempt, 0)
				record, err := f.repository.Inspect(t.Context(), attempt.ID)
				require.NoError(t, err)
				require.Equal(t, Settled, record.State)
				require.NotNil(t, record.Evidence)
				require.True(t, record.Evidence.NoCharge)
				require.NotNil(t, record.NanoUSD)
				require.Zero(t, *record.NanoUSD)
				require.ErrorIs(t, f.repository.MarkUncertain(t.Context(), attempt.ID, UsageUnconfirmed), ErrTransition)
			})
			t.Run("reserved attempt uses cancel before dispatch", func(t *testing.T) {
				attempt := admit(t, false)
				require.ErrorIs(t, f.repository.ReleaseUndispatched(t.Context(), attempt.ID), ErrTransition)
				held(t, attempt, 600)
			})
			t.Run("uncertain attempt keeps its hold", func(t *testing.T) {
				attempt := admit(t, true)
				require.NoError(t, f.repository.MarkUncertain(t.Context(), attempt.ID, UsageUnconfirmed))
				require.ErrorIs(t, f.repository.ReleaseUndispatched(t.Context(), attempt.ID), ErrTransition)
				held(t, attempt, 600)
			})
			t.Run("job owned attempt keeps its hold", func(t *testing.T) {
				attempt := admit(t, true)
				require.NoError(t, f.repository.BindJob(t.Context(), attempt.ID, "job"))
				require.ErrorIs(t, f.repository.ReleaseUndispatched(t.Context(), attempt.ID), ErrJobOwned)
				held(t, attempt, 600)
				record, err := f.repository.Inspect(t.Context(), attempt.ID)
				require.NoError(t, err)
				require.Equal(t, Dispatched, record.State)
			})
		})
	}
}
