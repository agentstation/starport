package router

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentstation/starmap/pkg/catalogs"
	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/execution"
	"github.com/agentstation/starport/internal/failure"
	"github.com/agentstation/starport/internal/inference"
	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/limits/admission"
	"github.com/agentstation/starport/internal/limits/reservation"
	"github.com/agentstation/starport/internal/providers/connectors"
	"github.com/agentstation/starport/internal/routing"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

var errPermissionWithdrawn = errors.New("permission withdrawn")

// withdrawablePermission grants dispatch until the test withdraws it.
type withdrawablePermission struct {
	policy    *limits.BudgetPolicy
	withdrawn *atomic.Bool
}

func (p withdrawablePermission) Check() error {
	if p.withdrawn.Load() {
		return errPermissionWithdrawn
	}
	return nil
}

func (p withdrawablePermission) BudgetPolicy() (*limits.BudgetPolicy, error) {
	return p.policy, nil
}

// A failure before the provider call releases the hold. Only a job that owns
// the attempt keeps it, because the job owns that settlement.
func TestPreDispatchFailureReleasesSpendHold(t *testing.T) {
	cases := []struct {
		name string
		// before runs as the dispatch hook with the admitted ticket.
		before   func(context.Context, *reservation.Repository, *atomic.Bool, admission.Ticket) error
		cause    error
		released bool
	}{
		{
			name: "hook_fails",
			before: func(context.Context, *reservation.Repository, *atomic.Bool, admission.Ticket) error {
				return jobsRecorderMissing
			},
			cause:    jobsRecorderMissing,
			released: true,
		},
		{
			name: "permission_withdrawn_after_hook",
			before: func(_ context.Context, _ *reservation.Repository, withdrawn *atomic.Bool, _ admission.Ticket) error {
				withdrawn.Store(true)
				return nil
			},
			cause:    errPermissionWithdrawn,
			released: true,
		},
		{
			name: "job_owns_attempt",
			before: func(ctx context.Context, ledger *reservation.Repository, _ *atomic.Bool, ticket admission.Ticket) error {
				if err := ledger.BindJob(ctx, ticket.ID(), "job"); err != nil {
					return err
				}
				return jobsRecorderMissing
			},
			cause:    jobsRecorderMissing,
			released: false,
		},
		{
			name: "permission_withdrawn_after_job_binds",
			before: func(ctx context.Context, ledger *reservation.Repository, withdrawn *atomic.Bool, ticket admission.Ticket) error {
				if err := ledger.BindJob(ctx, ticket.ID(), "job"); err != nil {
					return err
				}
				withdrawn.Store(true)
				return nil
			},
			cause:    errPermissionWithdrawn,
			released: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, err := storage.OpenBadger(storage.BadgerConfig{Path: t.TempDir(), SyncWrites: true, NumVersions: 1, MemTableSize: 64 << 20})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			ledger, err := reservation.Open(store)
			require.NoError(t, err)
			owner, err := admission.New(ledger, time.Second)
			require.NoError(t, err)
			policy, err := limits.NewBudgetPolicy(limits.BudgetHolder{ID: "account", Revision: 1, Spend: &limits.Budget{Limit: 1000, Interval: limits.IntervalDay, HistoryID: "history"}}, limits.BudgetHolder{ID: "key", Revision: 1}, nil)
			require.NoError(t, err)
			withdrawn := &atomic.Bool{}
			ctx := inference.WithPermission(t.Context(), withdrawablePermission{policy: policy, withdrawn: withdrawn})
			meter := reservation.Meter{Scope: limits.ScopeAccount, Holder: "account", Dimension: limits.DimensionSpend, Interval: limits.IntervalDay}
			require.NoError(t, ledger.EstablishWindow(ctx, meter, time.Now(), 0, reservation.History{ID: "history", Proof: "fixture"}))
			calls := 0
			var admitted admission.Ticket
			operation := providerCall[*connectors.NativeVideoRequest, *connectors.NativeVideoResponse, connectors.NativeVideoResponse]{
				transport: func(connectors.Connector, catalogs.EndpointType) (providerInvoke[*connectors.NativeVideoRequest, *connectors.NativeVideoResponse], bool) {
					return func(context.Context, *connectors.NativeVideoRequest) (*connectors.NativeVideoResponse, error) {
						calls++
						return nil, errors.New("provider must not receive the request")
					}, true
				},
				build: func() *connectors.NativeVideoRequest { return &connectors.NativeVideoRequest{} },
				convert: func(r *connectors.NativeVideoResponse) (connectors.NativeVideoResponse, error) {
					t.Fatal("a failure before dispatch reached conversion")
					return *r, nil
				},
				beforeDispatch: func(ctx context.Context, _ routing.Route, ticket admission.Ticket) error {
					admitted = ticket
					return tc.before(ctx, ledger, withdrawn, ticket)
				},
				charge: func(*runtimecatalog.RoutableSnapshot, routing.Route, *connectors.NativeVideoRequest) operationCharge[*connectors.NativeVideoResponse] {
					return operationCharge[*connectors.NativeVideoResponse]{
						quote: func(admission.Requirements) (admission.Quote, error) {
							return admission.Quote{Valuation: reservation.Valuation{Version: reservation.ArithmeticVersion, Components: []reservation.Component{{Unit: "seconds", Price: reservation.Price{USD: "0.000000001", PerUnits: 1}}}}, Units: reservation.Quantities{"seconds": 10}}, nil
						},
						evidence: func(*connectors.NativeVideoResponse, error) *reservation.Evidence { return nil },
					}
				},
			}
			budget := operationBudget{start: func(quote admission.QuoteFunc) (admission.Ticket, *failure.Failure) {
				ticket, err := owner.Start(ctx, admission.Target{AccountID: "account", RequestID: "request", OfferingID: "provider/model", CatalogGeneration: "generation", Operation: "videos-generations"}, quote)
				require.NoError(t, err)
				return ticket, nil
			}}

			_, refusal, action := operation.attempt(routing.OperationVideosGenerations)(ctx, nil, routing.Route{}, credentialSelection{}, budget)

			require.NotNil(t, refusal)
			require.ErrorIs(t, refusal, tc.cause)
			require.Equal(t, execution.AttemptActionStop, action)
			require.Zero(t, calls, "the provider call must not start")
			require.NotEmpty(t, admitted.ID())
			window, err := ledger.Window(t.Context(), meter, time.Now())
			require.NoError(t, err)
			require.Zero(t, window.Consumed, "no provider call means no charge")
			if tc.released {
				require.Zero(t, window.Reserved, "a request that never reached the provider must release its hold")
				return
			}
			require.EqualValues(t, 10, window.Reserved, "the job that owns the attempt owns its settlement")
			// An unconfirmed hold that a job owns waits for job reconciliation.
			record, err := ledger.Inspect(t.Context(), admitted.ID())
			require.NoError(t, err)
			require.Equal(t, reservation.Uncertain, record.State)
			require.Equal(t, reservation.UsageUnconfirmed, record.Reason)
			require.Equal(t, "job", record.JobID)
		})
	}
}

var jobsRecorderMissing = errors.New("durable job record write failed")
