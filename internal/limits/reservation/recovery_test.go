package reservation

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

func TestReservationRestart(t *testing.T) {
	directory := t.TempDir()
	options := storage.BadgerConfig{Path: directory, SyncWrites: true, NumVersions: 1, MemTableSize: 64 << 20}
	store, err := storage.OpenBadger(options)
	require.NoError(t, err)
	repository, err := Open(store)
	require.NoError(t, err)
	now, err := store.AuthorityTime(t.Context())
	require.NoError(t, err)
	f := fixture{repository: repository, store: store, raw: store, now: now}
	attempt := attemptFixture()
	f.provision(t, &attempt)
	_, err = repository.Reserve(t.Context(), attempt)
	require.NoError(t, err)
	require.NoError(t, repository.Begin(t.Context(), attempt.ID))
	require.NoError(t, store.Close())
	store, err = storage.OpenBadger(options)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	repository, err = Open(store)
	require.NoError(t, err)
	record, err := repository.Inspect(t.Context(), attempt.ID)
	require.NoError(t, err)
	require.Equal(t, Dispatched, record.State)
	require.ErrorIs(t, repository.Begin(t.Context(), attempt.ID), ErrAlreadyDispatched)
	attempt.ID = rand.Text()
	_, err = repository.Reserve(t.Context(), attempt)
	require.ErrorIs(t, err, ErrExhausted, "restart cannot refund an unanswered provider attempt")
	require.NoError(t, repository.Reconcile(t.Context(), record.Attempt.ID, Evidence{ID: "provider-recovery", Quantities: Quantities{"output": 20}, Tokens: 25}))
	_, err = repository.Reserve(t.Context(), attempt)
	require.NoError(t, err)
}

func TestLateSettlementKeepsOriginalWindowAndValuation(t *testing.T) {
	f := openFixture(t, "badger")
	clock := &selectedAuthorityTime{TimeBoundStore: f.store, now: time.Date(2026, time.December, 31, 23, 59, 59, 0, time.UTC)}
	repository, err := Open(clock)
	require.NoError(t, err)
	f.repository, f.store, f.now = repository, clock, clock.now
	attempt := attemptFixture()
	f.provision(t, &attempt)
	record, err := repository.Reserve(t.Context(), attempt)
	require.NoError(t, err)
	require.NoError(t, repository.Begin(t.Context(), attempt.ID))
	clock.now = clock.now.Add(2 * time.Hour)
	// The caller changes its catalog facts after dispatch. Stored evidence owns its copy.
	attempt.Valuation.Components[0].Price.USD = "1"
	require.NoError(t, repository.Reconcile(t.Context(), attempt.ID, Evidence{ID: "late-provider-usage", Quantities: Quantities{"output": 40}, Tokens: 45}))
	state, err := repository.Window(t.Context(), attempt.Rules[0].Meter, record.AdmittedAt)
	require.NoError(t, err)
	require.EqualValues(t, 40, state.Consumed)
	require.Zero(t, state.Reserved)
	_, err = repository.Window(t.Context(), attempt.Rules[0].Meter, clock.now)
	require.ErrorIs(t, err, ErrHistoryUnknown)
}

func TestDelayedDispatchCannotUseAClosedWindow(t *testing.T) {
	f := openFixture(t, "badger")
	clock := &selectedAuthorityTime{TimeBoundStore: f.store, now: time.Date(2026, time.December, 31, 23, 59, 59, 0, time.UTC)}
	repository, err := Open(clock)
	require.NoError(t, err)
	f.repository, f.now = repository, clock.now
	attempt := attemptFixture()
	f.provision(t, &attempt)
	_, err = repository.Reserve(t.Context(), attempt)
	require.NoError(t, err)
	clock.now = clock.now.Add(time.Second)
	require.ErrorIs(t, repository.Begin(t.Context(), attempt.ID), storage.ErrTimeWindowChanged)
	require.NoError(t, repository.CancelBeforeDispatch(t.Context(), attempt.ID))
	state, err := repository.Window(t.Context(), attempt.Rules[0].Meter, f.now)
	require.NoError(t, err)
	require.Zero(t, state.Reserved)
}

// selectedAuthorityTime changes the authority clock while retaining real Badger
// transactions. Native time guards have separate storage contract tests.
type selectedAuthorityTime struct {
	storage.TimeBoundStore
	now time.Time
}

func (s *selectedAuthorityTime) AuthorityTime(context.Context) (time.Time, error) { return s.now, nil }

func (s *selectedAuthorityTime) CompareAndSwapInWindow(ctx context.Context, mutations []storage.CompareAndSwapMutation, window storage.TimeWindow) error {
	if window != (storage.TimeWindow{}) && (s.now.Before(window.Start) || !s.now.Before(window.End)) {
		return storage.ErrTimeWindowChanged
	}
	return s.TimeBoundStore.CompareAndSwapInWindow(ctx, mutations, storage.TimeWindow{})
}

func TestAggregateOverflowPreservesDebtAndBlocksAdmission(t *testing.T) {
	state := &WindowState{Consumed: math.MaxInt64 - 1}
	consume(state, 2)
	require.True(t, state.Overflow)
	require.EqualValues(t, math.MaxInt64, state.Consumed)
	consume(state, 0)
	require.True(t, state.Overflow)
}

func TestValkeyReservationAcrossProcesses(t *testing.T) {
	if input := os.Getenv("STARPORT_RESERVATION_CHILD"); input != "" {
		runReservationChild(t, input)
		return
	}
	f := openFixture(t, "valkey")
	attempt := attemptFixture()
	f.provision(t, &attempt)
	// Each process opens a distinct connection to the same deployment and binds
	// the same test-approved native identity. No process shares a Go mutex.
	input := processInput{Attempt: attempt, URL: os.Getenv("TEST_VALKEY_URL")}
	keys, err := f.raw.ScanWithPrefix(t.Context(), "budget:v1:", 100)
	require.NoError(t, err)
	input.Deployment = f.deployment
	provider, err := storage.OpenValkey(storage.ValkeyConfig{URL: input.URL, DeploymentID: input.Deployment, AllowInsecure: true})
	require.NoError(t, err)
	defer func() { require.NoError(t, provider.Close()) }()
	// Verify that the process fixture opens the exact namespace provisioned above.
	otherKeys, err := provider.ScanWithPrefix(t.Context(), "budget:v1:", 100)
	require.NoError(t, err)
	require.ElementsMatch(t, keys, otherKeys)
	input.Identity, err = provider.(storage.IncarnationProvider).ObserveIncarnation(t.Context())
	require.NoError(t, err)
	directory := t.TempDir()
	var workers sync.WaitGroup
	outputs := make(chan struct {
		log []byte
		err error
	}, 4)
	for i := range 4 {
		copy := input
		copy.Attempt.ID = rand.Text()
		copy.Result = filepath.Join(directory, string(rune('a'+i)))
		encoded, err := json.Marshal(copy)
		require.NoError(t, err)
		command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestValkeyReservationAcrossProcesses$", "-test.timeout=30s")
		command.Env = append(os.Environ(), "STARPORT_RESERVATION_CHILD="+string(encoded))
		workers.Go(func() {
			log, err := command.CombinedOutput()
			outputs <- struct {
				log []byte
				err error
			}{log, err}
		})
	}
	workers.Wait()
	close(outputs)
	for output := range outputs {
		require.NoError(t, output.err, "%s", output.log)
	}
	accepted := 0
	for i := range 4 {
		data, err := os.ReadFile(filepath.Join(directory, string(rune('a'+i))))
		require.NoError(t, err)
		if string(data) == "accepted" {
			accepted++
		} else {
			require.Equal(t, "exhausted", string(data))
		}
	}
	require.Equal(t, 1, accepted)
	state, err := f.repository.Window(t.Context(), attempt.Rules[0].Meter, f.now)
	require.NoError(t, err)
	require.EqualValues(t, 600, state.Reserved)
}

type processInput struct {
	Attempt                           Attempt
	URL, Deployment, Identity, Result string
}

func runReservationChild(t *testing.T, input string) {
	t.Helper()
	var config processInput
	require.NoError(t, json.Unmarshal([]byte(input), &config))
	store, err := storage.OpenValkey(storage.ValkeyConfig{URL: config.URL, DeploymentID: config.Deployment, AllowInsecure: true})
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	bound, err := store.(storage.IncarnationProvider).BindIncarnation(t.Context(), config.Identity)
	require.NoError(t, err)
	repository, err := Open(bound.(storage.TimeBoundStore))
	require.NoError(t, err)
	_, err = repository.Reserve(t.Context(), config.Attempt)
	result := "accepted"
	if errors.Is(err, ErrExhausted) {
		result = "exhausted"
	} else {
		require.NoError(t, err)
	}
	require.NoError(t, os.WriteFile(config.Result, []byte(result), 0o600))
}

func TestRecoverySettlesUnconfirmedHoldsAfterTheirWindowsEnd(t *testing.T) {
	for _, backend := range []string{"badger", "valkey"} {
		t.Run(backend, func(t *testing.T) {
			f := openFixture(t, backend)
			clock := &selectedAuthorityTime{TimeBoundStore: f.store, now: time.Date(2026, time.December, 7, 12, 0, 0, 0, time.UTC)}
			repository, err := Open(clock)
			require.NoError(t, err)
			f.repository, f.store, f.now = repository, clock, clock.now
			worker, err := NewRecovery(f.repository, f.raw)
			require.NoError(t, err)

			plain := uncertainFixture(t, f, "provider_usage_unconfirmed", "")
			jobBound := uncertainFixture(t, f, "provider_usage_unconfirmed", "job-1")
			otherReason := uncertainFixture(t, f, "operator_hold", "")
			disputed := uncertainFixture(t, f, "provider_usage_unconfirmed", "")
			require.NoError(t, f.repository.FlagDispute(t.Context(), disputed.ID, "dispute-1"))
			// A month rule keeps the hold open after its day window ends.
			dayAndMonth := attemptFixture()
			for _, interval := range []string{limits.IntervalDay, limits.IntervalMonth} {
				meter := Meter{Scope: limits.ScopeAccount, Holder: dayAndMonth.AccountID, Dimension: limits.DimensionSpend, Interval: interval}
				dayAndMonth.Rules = append(dayAndMonth.Rules, Rule{Meter: meter, Limit: 1000, PolicyRevision: "revision-1", HistoryID: "history-1"})
				require.NoError(t, f.repository.EstablishWindow(t.Context(), meter, f.now, 0, History{ID: "history-1", Proof: "empty-fixture-history"}))
			}
			markUncertain(t, f, dayAndMonth, "provider_usage_unconfirmed", "")

			t.Run("a hold in its current window stays uncertain and keeps admission closed", func(t *testing.T) {
				result := drainRecovery(t, worker)
				require.Equal(t, RecoveryResult{Scanned: 5, Held: 5, Complete: true}, result)
				record, err := f.repository.Inspect(t.Context(), plain.ID)
				require.NoError(t, err)
				require.Equal(t, Uncertain, record.State)
				requireWindows(t, f, plain, 0, 600)
				second := plain
				second.ID = rand.Text()
				_, err = f.repository.Reserve(t.Context(), second)
				require.ErrorIs(t, err, ErrExhausted)
			})

			retained := retainFixture(t, f)
			clock.now = time.Date(2026, time.December, 8, 0, 0, 0, 0, time.UTC)

			t.Run("a plain hold settles at its held amount after its window ends", func(t *testing.T) {
				result := drainRecovery(t, worker)
				require.Equal(t, RecoveryResult{Scanned: 6, Recovered: 2, Held: 4, Complete: true}, result)
				record, err := f.repository.Inspect(t.Context(), plain.ID)
				require.NoError(t, err)
				require.Equal(t, Settled, record.State)
				require.Equal(t, &Evidence{ID: "uncertain-hold-window-ended", Quantities: Quantities{"output": 600}, Tokens: 600}, record.Evidence)
				require.EqualValues(t, 600, *record.NanoUSD)
				require.Equal(t, clock.now, record.SettledAt)
				requireWindows(t, f, plain, 600, 0)
			})

			t.Run("excluded holds keep their state", func(t *testing.T) {
				for _, attempt := range []Attempt{jobBound, otherReason, disputed, dayAndMonth} {
					record, err := f.repository.Inspect(t.Context(), attempt.ID)
					require.NoError(t, err)
					require.Equal(t, Uncertain, record.State)
					require.Nil(t, record.Evidence)
				}
				requireWindows(t, f, jobBound, 0, 600)
				requireWindows(t, f, otherReason, 0, 600)
				requireWindows(t, f, disputed, 0, 600)
				// Retained evidence settles at its measured usage, not the held bound.
				checkRecovered(t, f, retained)
			})

			t.Run("a second pass changes nothing", func(t *testing.T) {
				before, err := f.repository.Inspect(t.Context(), plain.ID)
				require.NoError(t, err)
				clock.now = clock.now.Add(time.Hour)
				result := drainRecovery(t, worker)
				require.Equal(t, RecoveryResult{Scanned: 6, Held: 4, Complete: true}, result)
				after, err := f.repository.Inspect(t.Context(), plain.ID)
				require.NoError(t, err)
				require.Equal(t, before, after)
				requireWindows(t, f, plain, 600, 0)
			})

			t.Run("a hold settles only after its latest window ends", func(t *testing.T) {
				clock.now = time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
				result := drainRecovery(t, worker)
				require.Equal(t, RecoveryResult{Scanned: 6, Recovered: 1, Held: 3, Complete: true}, result)
				record, err := f.repository.Inspect(t.Context(), dayAndMonth.ID)
				require.NoError(t, err)
				require.Equal(t, Settled, record.State)
				requireWindows(t, f, dayAndMonth, 600, 0)
			})
		})
	}
}

func TestRecoverySettlesCrashedDispatchedHoldsOneDayAfterTheirWindowsEnd(t *testing.T) {
	for _, backend := range []string{"badger", "valkey"} {
		t.Run(backend, func(t *testing.T) {
			f := openFixture(t, backend)
			clock := &selectedAuthorityTime{TimeBoundStore: f.store, now: time.Date(2026, time.December, 7, 12, 0, 0, 0, time.UTC)}
			repository, err := Open(clock)
			require.NoError(t, err)
			f.repository, f.store, f.now = repository, clock, clock.now
			worker, err := NewRecovery(f.repository, f.raw)
			require.NoError(t, err)

			// A gateway crash after Begin leaves each of these holds in the Dispatched state.
			crashed := dispatchedFixture(t, f, "")
			jobBound := dispatchedFixture(t, f, "job-1")
			unconfirmed := uncertainFixture(t, f, "provider_usage_unconfirmed", "")
			windowEnd := time.Date(2026, time.December, 8, 0, 0, 0, 0, time.UTC)

			t.Run("at window end only the unconfirmed hold settles", func(t *testing.T) {
				clock.now = windowEnd
				result := drainRecovery(t, worker)
				require.Equal(t, RecoveryResult{Scanned: 3, Recovered: 1, Held: 2, Complete: true}, result)
				record, err := f.repository.Inspect(t.Context(), unconfirmed.ID)
				require.NoError(t, err)
				require.Equal(t, Settled, record.State)
				requireWindows(t, f, unconfirmed, 600, 0)
				record, err = f.repository.Inspect(t.Context(), crashed.ID)
				require.NoError(t, err)
				require.Equal(t, Dispatched, record.State)
				requireWindows(t, f, crashed, 0, 600)
			})

			t.Run("a dispatched hold stays open 23 hours after its window ends", func(t *testing.T) {
				clock.now = windowEnd.Add(23 * time.Hour)
				result := drainRecovery(t, worker)
				require.Equal(t, RecoveryResult{Scanned: 3, Held: 2, Complete: true}, result)
				record, err := f.repository.Inspect(t.Context(), crashed.ID)
				require.NoError(t, err)
				require.Equal(t, Dispatched, record.State)
				require.Nil(t, record.Evidence)
				requireWindows(t, f, crashed, 0, 600)
			})

			t.Run("a dispatched hold settles at its held amount 24 hours after its window ends", func(t *testing.T) {
				clock.now = windowEnd.Add(24 * time.Hour)
				result := drainRecovery(t, worker)
				require.Equal(t, RecoveryResult{Scanned: 3, Recovered: 1, Held: 1, Complete: true}, result)
				record, err := f.repository.Inspect(t.Context(), crashed.ID)
				require.NoError(t, err)
				require.Equal(t, Settled, record.State)
				require.Equal(t, &Evidence{ID: "dispatched-hold-grace-ended", Quantities: Quantities{"output": 600}, Tokens: 600}, record.Evidence)
				require.EqualValues(t, 600, *record.NanoUSD)
				require.Equal(t, clock.now, record.SettledAt)
				requireWindows(t, f, crashed, 600, 0)
			})

			t.Run("a dispatched hold that a job owns stays open", func(t *testing.T) {
				record, err := f.repository.Inspect(t.Context(), jobBound.ID)
				require.NoError(t, err)
				require.Equal(t, Dispatched, record.State)
				require.Nil(t, record.Evidence)
				requireWindows(t, f, jobBound, 0, 600)
			})

			t.Run("a late finish changes no settled balance", func(t *testing.T) {
				before, err := f.repository.Inspect(t.Context(), crashed.ID)
				require.NoError(t, err)
				measured := Evidence{ID: crashed.ID + ":usage", Quantities: Quantities{"output": 40}, Tokens: 45}
				require.ErrorIs(t, f.repository.Reconcile(t.Context(), crashed.ID, measured), ErrIdentityConflict)
				require.ErrorIs(t, f.repository.RetainEvidence(t.Context(), crashed.ID, measured), ErrIdentityConflict)
				require.ErrorIs(t, f.repository.MarkUncertain(t.Context(), crashed.ID, UsageUnconfirmed), ErrTransition)
				after, err := f.repository.Inspect(t.Context(), crashed.ID)
				require.NoError(t, err)
				require.Equal(t, before, after)
				requireWindows(t, f, crashed, 600, 0)
			})

			t.Run("a second pass changes nothing", func(t *testing.T) {
				clock.now = clock.now.Add(time.Hour)
				result := drainRecovery(t, worker)
				require.Equal(t, RecoveryResult{Scanned: 3, Held: 1, Complete: true}, result)
				requireWindows(t, f, crashed, 600, 0)
				requireWindows(t, f, jobBound, 0, 600)
			})
		})
	}
}

// dispatchedFixture leaves a hold as a gateway crash after Begin leaves it.
func dispatchedFixture(t *testing.T, f fixture, jobID string) Attempt {
	t.Helper()
	attempt := attemptFixture()
	f.provision(t, &attempt)
	_, err := f.repository.Reserve(t.Context(), attempt)
	require.NoError(t, err)
	require.NoError(t, f.repository.Begin(t.Context(), attempt.ID))
	if jobID != "" {
		require.NoError(t, f.repository.BindJob(t.Context(), attempt.ID, jobID))
	}
	return attempt
}

func uncertainFixture(t *testing.T, f fixture, reason, jobID string) Attempt {
	t.Helper()
	attempt := attemptFixture()
	f.provision(t, &attempt)
	markUncertain(t, f, attempt, reason, jobID)
	return attempt
}

func markUncertain(t *testing.T, f fixture, attempt Attempt, reason, jobID string) {
	t.Helper()
	_, err := f.repository.Reserve(t.Context(), attempt)
	require.NoError(t, err)
	require.NoError(t, f.repository.Begin(t.Context(), attempt.ID))
	if jobID != "" {
		require.NoError(t, f.repository.BindJob(t.Context(), attempt.ID, jobID))
	}
	require.NoError(t, f.repository.MarkUncertain(t.Context(), attempt.ID, reason))
}

// requireWindows checks every admission-time window of the attempt.
func requireWindows(t *testing.T, f fixture, attempt Attempt, consumed, reserved int64) {
	t.Helper()
	for _, rule := range attempt.Rules {
		state, err := f.repository.Window(t.Context(), rule.Meter, f.now)
		require.NoError(t, err)
		require.Equal(t, consumed, state.Consumed, "%s %s consumed", rule.Meter.Interval, rule.Meter.Dimension)
		require.Equal(t, reserved, state.Reserved, "%s %s reserved", rule.Meter.Interval, rule.Meter.Dimension)
	}
}

func drainRecovery(t *testing.T, worker *Recovery) RecoveryResult {
	t.Helper()
	var total RecoveryResult
	for range 100 {
		result, err := worker.Pass(t.Context(), 16)
		require.NoError(t, err)
		total.Scanned += result.Scanned
		total.Recovered += result.Recovered
		total.Held += result.Held
		total.Failed += result.Failed
		if result.Complete {
			total.Complete = true
			return total
		}
	}
	require.FailNow(t, "recovery scan did not complete")
	return total
}
