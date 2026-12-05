package jobs_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentstation/starport/internal/jobs"
	"github.com/stretchr/testify/require"
)

type waitingNativeRunner struct {
	*nativeRunner
	dispatched chan struct{}
	release    chan struct{}
	completed  chan error
}

func waitingNativeFixture() *waitingNativeRunner {
	return &waitingNativeRunner{nativeRunner: nativeFixture(), dispatched: make(chan struct{}), release: make(chan struct{}), completed: make(chan error, 1)}
}
func (r *waitingNativeRunner) Submit(ctx context.Context, recorder jobs.SubmissionRecorder) (jobs.Acceptance, error) {
	if err := recorder.BeforeDispatch(ctx, jobs.Dispatch{Native: true, Provider: r.acceptance.Provider, Model: r.acceptance.Model, CatalogGeneration: "generation", Valuation: r.valuation}); err != nil {
		return jobs.Acceptance{}, err
	}
	r.submits++
	close(r.dispatched)
	select {
	case <-r.release:
		answer := r.acceptance
		answer.NativeResult = &jobs.NativeResult{State: jobs.JobStateCompleted, RequestID: "private-native-request", Measurement: r.measurement, Asset: r.asset}
		err := recorder.Accepted(ctx, answer)
		r.completed <- err
		return answer, err
	case <-ctx.Done():
		r.completed <- ctx.Err()
		return jobs.Acceptance{}, ctx.Err()
	}
}

func TestNativeBackgroundSurvivesCallerDisconnect(t *testing.T) {
	service, records, _, _ := newAssetService(t)
	runner := waitingNativeFixture()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	job, err := service.SubmitBackground(ctx, open(runner), submissionFor(accountA))
	require.NoError(t, err)
	require.True(t, job.SubmissionPending)
	job.Valuation.Components[0].Price.USD = "99"
	stored, err := records.Get(t.Context(), accountA, job.ID)
	require.NoError(t, err)
	require.True(t, stored.Native)
	require.Equal(t, "0.075", stored.Valuation.Components[0].Price.USD)
	<-runner.dispatched
	cancel()
	close(runner.release)
	require.NoError(t, <-runner.completed, "disconnect after durable dispatch must not cancel generation")
	require.NoError(t, service.Close(t.Context()))
	stored, err = records.Get(t.Context(), accountA, job.ID)
	require.NoError(t, err)
	require.Equal(t, jobs.JobStateCompleted, stored.State)
	require.NotNil(t, stored.Measurement)
	require.True(t, stored.HasAsset())
	require.Equal(t, 1, runner.submits)
}

func TestNativeWorkersBoundAndShutdownRetainUncertainty(t *testing.T) {
	service, records, assets, _ := newAssetService(t)
	service, err := jobs.NewService(records, jobs.WithAssetStore(assets), jobs.WithWorkers(1, time.Minute))
	require.NoError(t, err)
	runner := waitingNativeFixture()
	job, err := service.SubmitBackground(t.Context(), open(runner), submissionFor(accountA))
	require.NoError(t, err)
	opened := false
	_, err = service.SubmitBackground(t.Context(), func(context.Context) (jobs.Runner, error) { opened = true; return runner, nil }, submissionFor(accountB))
	require.ErrorIs(t, err, jobs.ErrWorkersBusy)
	require.False(t, opened)
	require.NoError(t, service.Close(t.Context()))
	require.ErrorIs(t, <-runner.completed, context.Canceled)
	stored, err := records.Get(t.Context(), accountA, job.ID)
	require.NoError(t, err)
	require.True(t, stored.SubmissionPending)
	require.Nil(t, stored.Measurement)
	require.False(t, stored.Accounted())
	_, err = service.SubmitBackground(t.Context(), open(runner), submissionFor(accountA))
	require.ErrorIs(t, err, jobs.ErrServiceClosed)
	require.Equal(t, 1, runner.submits)
}

func TestBackgroundOpenFailureReleasesWorker(t *testing.T) {
	service, _, _, _ := newAssetService(t)
	broken := errors.New("cannot acquire gateway")
	_, err := service.SubmitBackground(t.Context(), func(context.Context) (jobs.Runner, error) { return nil, broken }, submissionFor(accountA))
	require.ErrorIs(t, err, broken)
	job, err := service.SubmitBackground(t.Context(), open(nativeFixture()), submissionFor(accountA))
	require.NoError(t, err)
	require.NotEmpty(t, job.ID)
	require.NoError(t, service.Close(t.Context()))
}

func TestNativeWorkerDeadlineRetainsUncertainty(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, records, assets, _ := newAssetService(t)
		service, err := jobs.NewService(records, jobs.WithAssetStore(assets), jobs.WithWorkers(1, time.Minute))
		require.NoError(t, err)
		runner := waitingNativeFixture()
		job, err := service.SubmitBackground(t.Context(), open(runner), submissionFor(accountA))
		require.NoError(t, err)
		require.ErrorIs(t, <-runner.completed, context.DeadlineExceeded)
		require.NoError(t, service.Close(t.Context()))
		stored, err := records.Get(t.Context(), accountA, job.ID)
		require.NoError(t, err)
		require.True(t, stored.SubmissionPending)
		require.Nil(t, stored.Measurement)
		require.False(t, stored.Accounted())
	})
}

// TestNativeOwnerDeadlineSeparatesActiveFromLostDispatch reads one unconfirmed
// native job while its worker holds the provider call, and again from a second
// service after that worker ended with no answer. Both reads keep the
// evidence requirement. Only the stored owner deadline tells them apart.
func TestNativeOwnerDeadlineSeparatesActiveFromLostDispatch(t *testing.T) {
	_, records, assets, _ := newAssetService(t)
	start := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	at := func(now time.Time) jobs.ServiceOption { return jobs.WithClock(func() time.Time { return now }) }
	owner, err := jobs.NewService(records, jobs.WithAssetStore(assets), jobs.WithWorkers(1, time.Minute), at(start))
	require.NoError(t, err)
	runner := waitingNativeFixture()
	job, err := owner.SubmitBackground(t.Context(), open(runner), submissionFor(accountA))
	require.NoError(t, err)
	<-runner.dispatched

	active, err := owner.Get(t.Context(), accountA, job.ID)
	require.NoError(t, err)
	require.True(t, active.SubmissionPending)
	// The worker limit plus the 30-second bound on the detached answer write.
	require.Equal(t, start.Add(time.Minute+30*time.Second), active.OwnerDeadline)
	require.Equal(t, jobs.OwnerDeadlineNotReached, owner.OwnerDeadlineStatus(active))
	activeView, err := owner.InspectReconciliation(t.Context(), accountA, job.ID)
	require.NoError(t, err)
	require.Equal(t, "evidence_required", activeView.Status)
	require.Equal(t, jobs.OwnerDeadlineNotReached, activeView.OwnerDeadlineStatus)
	require.Equal(t, active.OwnerDeadline, activeView.OwnerDeadline)

	// The owner goes away without an answer, as a process or replica loss does.
	require.NoError(t, owner.Close(t.Context()))
	require.ErrorIs(t, <-runner.completed, context.Canceled)

	// Another replica shares only the stored record, and its clock reached the deadline.
	replica, err := jobs.NewService(records, jobs.WithAssetStore(assets), at(active.OwnerDeadline))
	require.NoError(t, err)
	lost, err := replica.Get(t.Context(), accountA, job.ID)
	require.NoError(t, err)
	require.True(t, lost.SubmissionPending, "a passed deadline does not close the job")
	require.Equal(t, active.OwnerDeadline, lost.OwnerDeadline)
	require.Equal(t, jobs.OwnerDeadlinePassed, replica.OwnerDeadlineStatus(lost))
	lostView, err := replica.InspectReconciliation(t.Context(), accountA, job.ID)
	require.NoError(t, err)
	require.Equal(t, "evidence_required", lostView.Status)
	require.Equal(t, jobs.OwnerDeadlinePassed, lostView.OwnerDeadlineStatus)
	encoded, err := json.Marshal(lostView)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"owner_deadline_status":"passed"`)
	require.Contains(t, string(encoded), `"owner_deadline_at":"2026-12-02T12:01:30Z"`)
	require.Equal(t, 1, runner.submits)
}

// TestUnboundedSubmitStoresNoOwnerDeadline keeps the deadline a fact that a
// worker time limit enforces. Submit runs under the caller's context alone.
func TestUnboundedSubmitStoresNoOwnerDeadline(t *testing.T) {
	service, records, _, _ := newAssetService(t)
	runner := nativeFixture()
	runner.submitErr = errors.New("response lost")
	job, err := service.Submit(t.Context(), open(runner), submissionFor(accountA))
	require.ErrorIs(t, err, jobs.ErrSubmissionUnconfirmed)
	stored, err := records.Get(t.Context(), accountA, job.ID)
	require.NoError(t, err)
	require.True(t, stored.SubmissionPending)
	require.True(t, stored.OwnerDeadline.IsZero())
	require.Empty(t, service.OwnerDeadlineStatus(stored))
}
