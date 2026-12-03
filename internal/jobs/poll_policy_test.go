package jobs_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/jobs"
)

// TestPollingBudgetDoesNotChangeProviderState keeps polling policy separate from execution.
func TestPollingBudgetDoesNotChangeProviderState(t *testing.T) {
	t.Parallel()
	policy := jobs.DefaultPollPolicy()
	require.NoError(t, policy.Validate())
	job := newTestJob(t)
	require.NoError(t, job.Transition(jobs.JobStateRunning, submitted.Add(time.Minute)))
	before := job
	require.False(t, policy.Spent(job, submitted.Add(policy.Lifetime-time.Nanosecond)))
	require.True(t, policy.Spent(job, submitted.Add(policy.Lifetime)))
	require.True(t, policy.Spent(job, submitted.Add(10*policy.Lifetime)))
	require.Equal(t, before, job)
}

// TestATerminalJobIsNeverSpent keeps the lifetime from rewriting an answer the
// caller already has. A completed job that outlived the polling budget still
// produced its asset, and moving it to failed would discard work the account
// paid for.
func TestATerminalJobIsNeverSpent(t *testing.T) {
	t.Parallel()

	policy := jobs.DefaultPollPolicy()
	long := submitted.Add(policy.Lifetime * 10)

	for _, terminal := range []jobs.JobState{
		jobs.JobStateCompleted,
		jobs.JobStateFailed,
		jobs.JobStateCancelled,
	} {
		job := newTestJob(t)
		if terminal == jobs.JobStateFailed {
			require.NoError(t, job.Fail("the provider rejected the prompt", submitted.Add(time.Minute)))
		} else {
			require.NoError(t, job.Transition(terminal, submitted.Add(time.Minute)))
		}
		require.Falsef(t, policy.Spent(job, long), "%s was spent", terminal)
		require.Equalf(t, terminal, job.State, "%s changed", terminal)
	}
}

// TestEachReadPollsTheProviderOnce states who owns the polling cadence. The
// gateway runs no polling scheduler and stores no last-poll time, so it sets no
// wait between polls: each read of an unfinished job inside the lifetime asks
// the provider once, and the caller decides how often to read.
func TestEachReadPollsTheProviderOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	service, _ := newService(t)
	runner := acceptedRunner()
	runner.poll = jobs.Report{State: jobs.JobStateRunning}

	job, err := service.Submit(ctx, open(runner), submissionFor(accountA))
	require.NoError(t, err)
	for read := 1; read <= 3; read++ {
		_, err := service.Refresh(ctx, runner, accountA, job.ID)
		require.NoError(t, err)
		require.Equal(t, read, runner.polls)
	}
}

// TestAPolicyThatWouldNotTerminateIsRefused keeps an operator from configuring
// a bound that never stops a job.
func TestAPolicyThatWouldNotTerminateIsRefused(t *testing.T) {
	t.Parallel()

	require.NoError(t, jobs.DefaultPollPolicy().Validate())
	require.NoError(t, jobs.PollPolicy{Lifetime: time.Minute}.Validate())
	for _, broken := range []jobs.PollPolicy{
		{},
		{Lifetime: -time.Hour},
	} {
		require.Error(t, broken.Validate())
	}
}
