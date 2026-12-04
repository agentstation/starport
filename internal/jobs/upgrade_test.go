package jobs_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/blob"
	"github.com/agentstation/starport/internal/files"
	"github.com/agentstation/starport/internal/jobs"
	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/limits/jobslots"
	"github.com/agentstation/starport/internal/repotest"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

// The v1.2.1 fixture records come from the SU1 fixture capture.
const (
	upgradeOperation    = "su4c-upgrade-test"
	upgradeAccount      = "acct-alpha"
	upgradeRunningJob   = "job-cf55b3119e56495fa8703304a2b34366"
	upgradeCompletedJob = "job-1984a04a70a548de888696550f39c75d"
	upgradeBatchID      = "batch-54b8bff1-8e2c-4359-8b04-60bfd8ef5dbe"
	upgradeAssetKey     = "b1383fc3faf44c86bbe012ebb06f2c79"
)

var (
	upgradeAt    = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	upgradeLater = time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	upgradeAsset = []byte("su1 fixture video bytes\n")
)

type upgradeSource struct {
	jobs, batches, counters []storage.TransferRecord
}

func loadUpgradeSource(t *testing.T) upgradeSource {
	t.Helper()
	file, err := os.Open("testdata/upgrade-v121.jsonl")
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	var source upgradeSource
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		var line struct {
			Key   string `json:"key"`
			Value []byte `json:"value"`
		}
		require.NoError(t, json.Unmarshal(lines.Bytes(), &line, json.RejectUnknownMembers(true)))
		record := storage.TransferRecord{Key: line.Key, Value: line.Value}
		switch {
		case strings.HasPrefix(record.Key, jobs.StoragePrefix):
			source.jobs = append(source.jobs, record)
		case strings.HasPrefix(record.Key, jobs.BatchStoragePrefix):
			source.batches = append(source.batches, record)
		case strings.HasPrefix(record.Key, limits.OutstandingJobsPrefix):
			source.counters = append(source.counters, record)
		default:
			t.Fatalf("unexpected fixture key %q", record.Key)
		}
	}
	require.NoError(t, lines.Err())
	require.Len(t, source.jobs, 2)
	require.Len(t, source.batches, 1)
	require.Len(t, source.counters, 1)
	return source
}

// upgradeClaims is the typed mapping that the upgrade composition owns.
func upgradeClaims(slots []jobs.UpgradeSlot) []jobslots.UpgradeClaim {
	claims := make([]jobslots.UpgradeClaim, 0, len(slots))
	for _, slot := range slots {
		claims = append(claims, jobslots.UpgradeClaim{Account: slot.Account, ID: slot.ClaimID, JobID: slot.JobID, Kind: slot.Kind, CreatedAt: slot.CreatedAt})
	}
	return claims
}

type upgradeOutput struct {
	jobs, batches, slots []storage.TransferRecord
	claims               []jobs.UpgradeSlot
}

func (o upgradeOutput) all() []storage.TransferRecord {
	return slices.Concat(o.jobs, o.batches, o.slots)
}

func convertUpgradeSource(t *testing.T, source upgradeSource) upgradeOutput {
	t.Helper()
	var out upgradeOutput
	var err error
	out.jobs, out.claims, err = jobs.UpgradeJobs(source.jobs, upgradeOperation)
	require.NoError(t, err)
	out.batches, err = jobs.UpgradeBatches(source.batches)
	require.NoError(t, err)
	out.slots, err = jobslots.UpgradeOutstandingJobs(source.counters, upgradeClaims(out.claims))
	require.NoError(t, err)
	return out
}

func writeUpgradeOutput(t *testing.T, store storage.KVStore, out upgradeOutput) {
	t.Helper()
	for _, record := range out.all() {
		require.NoError(t, store.Set(t.Context(), record.Key, record.Value))
	}
}

func TestUpgradeSourceIsRefusedByCurrentReaders(t *testing.T) {
	source := loadUpgradeSource(t)
	store := storage.NewMockStore()
	t.Cleanup(func() { _ = store.Close() })
	for _, record := range slices.Concat(source.jobs, source.batches, source.counters) {
		require.NoError(t, store.Set(t.Context(), record.Key, record.Value))
	}
	records, err := jobs.OpenRepository(store)
	require.NoError(t, err)
	_, err = records.Get(t.Context(), upgradeAccount, upgradeRunningJob)
	require.ErrorIs(t, err, jobs.ErrCorruptRecord)
	require.ErrorContains(t, err, "unsupported schema 1")
	batches, err := jobs.OpenBatchRepository(store)
	require.NoError(t, err)
	_, err = batches.Get(t.Context(), upgradeAccount, upgradeBatchID)
	require.ErrorIs(t, err, jobs.ErrCorruptBatchRecord)
	meter, err := jobslots.Open(store)
	require.NoError(t, err)
	_, err = meter.Total(t.Context(), upgradeAccount)
	require.ErrorIs(t, err, jobslots.ErrHistoryUnknown)
}

func TestUpgradeJobsConvertsV121Fixture(t *testing.T) {
	source := loadUpgradeSource(t)
	original := slices.Clone(source.jobs)
	out := convertUpgradeSource(t, source)
	require.Equal(t, original, source.jobs, "the converter does not change its input")

	keys := func(records []storage.TransferRecord) []string {
		var names []string
		for _, record := range records {
			names = append(names, record.Key)
		}
		return names
	}
	require.Equal(t, keys(source.jobs), keys(out.jobs))
	require.Equal(t, keys(source.batches), keys(out.batches))
	require.True(t, slices.IsSortedFunc(out.jobs, func(a, b storage.TransferRecord) int { return strings.Compare(a.Key, b.Key) }))
	for _, record := range out.jobs {
		require.Contains(t, string(record.Value), `"schema_version":6`)
		require.Zero(t, record.ExpiresAtMillis)
	}
	require.Contains(t, string(out.batches[0].Value), `"schema_version":5`)

	require.Equal(t, []jobs.UpgradeSlot{{
		Account: upgradeAccount, ClaimID: out.claims[0].ClaimID, JobID: upgradeRunningJob, Kind: "video",
		CreatedAt: time.Date(2026, 12, 3, 3, 25, 7, 112279000, time.UTC),
	}}, out.claims)
	require.True(t, strings.HasPrefix(out.claims[0].ClaimID, "slot-"))

	again := convertUpgradeSource(t, source)
	require.Equal(t, out, again, "the same operation reproduces the same bytes")
	_, otherClaims, err := jobs.UpgradeJobs(source.jobs, "another-operation")
	require.NoError(t, err)
	require.NotEqual(t, out.claims[0].ClaimID, otherClaims[0].ClaimID)

	repotest.Run(t, func(t *testing.T, backing storage.KVStore) {
		ctx := t.Context()
		writeUpgradeOutput(t, backing, out)
		records, err := jobs.OpenRepository(backing)
		require.NoError(t, err)

		completed, err := records.Get(ctx, upgradeAccount, upgradeCompletedJob)
		require.NoError(t, err)
		require.Equal(t, jobs.JobStateCompleted, completed.State)
		require.True(t, completed.Accounted())
		require.False(t, completed.Outstanding())
		require.True(t, completed.NotificationAttemptedAt.Equal(completed.AccountedAt))
		require.Empty(t, completed.SlotID)
		require.Equal(t, upgradeAssetKey, completed.AssetKey)
		require.Equal(t, int64(len(upgradeAsset)), completed.AssetBytes)
		require.Equal(t, "video/mp4", completed.AssetContentType)
		require.True(t, completed.HasProviderJob())
		require.Nil(t, completed.Valuation)
		require.Empty(t, completed.ReservationID)

		running, err := records.Get(ctx, upgradeAccount, upgradeRunningJob)
		require.NoError(t, err)
		require.Equal(t, jobs.JobStateRunning, running.State)
		require.True(t, running.HasProviderJob())
		require.True(t, running.Outstanding())
		require.Equal(t, out.claims[0].ClaimID, running.SlotID)
		require.False(t, running.SlotReleased)
		require.False(t, running.SubmissionPending)
		require.True(t, running.NotificationAttemptedAt.IsZero())

		batches, err := jobs.OpenBatchRepository(backing)
		require.NoError(t, err)
		batch, err := batches.Get(ctx, upgradeAccount, upgradeBatchID)
		require.NoError(t, err)
		require.Equal(t, jobs.JobStateCompleted, batch.State)
		require.True(t, batch.RunFinished)
		require.True(t, batch.ResultsReleased)
		require.Zero(t, batch.ClaimedLines)
		require.Empty(t, batch.SlotID)
		require.Equal(t, 2, batch.TotalLines)
		require.Equal(t, 2, batch.CompletedLines)
		require.Equal(t, "file-cb14c35d5629458b8944c1ee5279f800", batch.OutputFileID)

		meter, err := jobslots.Open(backing)
		require.NoError(t, err)
		total, err := meter.Total(ctx, upgradeAccount)
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		claim, err := meter.Get(ctx, upgradeAccount, running.SlotID)
		require.NoError(t, err)
		require.True(t, claim.Attached)
		require.False(t, claim.Released)
		require.Equal(t, upgradeRunningJob, claim.JobID)
		require.Equal(t, "video", claim.Kind)
	})
}

// The fixture job is older than the automatic poll lifetime at the upgrade
// time. The current gateway therefore polls it through explicit reconciliation.
func TestUpgradedRunningJobKeepsItsProviderReference(t *testing.T) {
	out := convertUpgradeSource(t, loadUpgradeSource(t))
	repotest.Run(t, func(t *testing.T, backing storage.KVStore) {
		ctx := t.Context()
		writeUpgradeOutput(t, backing, out)
		records, err := jobs.OpenRepository(backing)
		require.NoError(t, err)
		meter, err := jobslots.Open(backing)
		require.NoError(t, err)
		accountant := &recordingAccountant{}
		notifier := &recordingNotifier{}
		service, err := jobs.NewService(records, jobs.WithJobMeter(meter), jobs.WithAccountant(accountant), jobs.WithNotifier(notifier), jobs.WithClock(func() time.Time { return upgradeAt }))
		require.NoError(t, err)
		runner := &recordingRunner{poll: jobs.Report{State: jobs.JobStateFailed, Reason: "provider confirmed failure"}}

		completed, err := service.Refresh(ctx, runner, upgradeAccount, upgradeCompletedJob)
		require.NoError(t, err)
		require.Equal(t, jobs.JobStateCompleted, completed.State)
		require.Empty(t, accountant.all(), "v1.2.1 already accounted the completed job")
		require.Empty(t, notifier.all(), "v1.2.1 already notified the completed job")

		held, err := service.Refresh(ctx, runner, upgradeAccount, upgradeRunningJob)
		require.NoError(t, err)
		require.True(t, service.NeedsReconciliation(held))
		require.Zero(t, runner.polls)

		resolved, err := service.Reconcile(ctx, runner, upgradeAccount, upgradeRunningJob)
		require.NoError(t, err)
		require.Equal(t, []jobs.Handle{{Provider: "deepinfra", Model: "alibaba/wan2.2-t2v-a14b", ProviderJobID: "vid_su1_1"}}, runner.handles)
		require.Equal(t, jobs.JobStateFailed, resolved.State)
		require.True(t, resolved.Accounted())
		require.True(t, resolved.SlotReleased)
		total, err := meter.Total(ctx, upgradeAccount)
		require.NoError(t, err)
		require.Zero(t, total)
		entries := accountant.all()
		require.Len(t, entries, 1)
		require.Equal(t, upgradeRunningJob, entries[0].JobID)
		require.Nil(t, entries[0].Valuation, "v1.2.1 recorded no valuation for the job")
		require.Len(t, notifier.all(), 1)
	})
}

type upgradeSnapshot map[string]storage.TransferRecord

func newUpgradeSnapshot(records []storage.TransferRecord) upgradeSnapshot {
	snapshot := upgradeSnapshot{}
	for _, record := range records {
		snapshot[record.Key] = record
	}
	return snapshot
}

func (s upgradeSnapshot) ReadCaptured(ctx context.Context, key string, bound int) (storage.TransferRecord, error) {
	if err := ctx.Err(); err != nil {
		return storage.TransferRecord{}, err
	}
	record, ok := s[key]
	if !ok {
		return record, storage.ErrNotFound
	}
	if len(record.Value) > bound {
		return storage.TransferRecord{}, storage.ErrValueTooLarge
	}
	return record, nil
}

func (s upgradeSnapshot) GetBounded(ctx context.Context, key string, bound int) ([]byte, error) {
	record, err := s.ReadCaptured(ctx, key, bound)
	return record.Value, err
}

type upgradeReferenceReport struct {
	jobs, batches, missingBatchFiles, claims, held, attachments int64
}

// checkUpgradeReferences runs the owner checks in the order and the joins of
// the backup reference index (internal/recovery/jobslot_index.go).
func checkUpgradeReferences(t *testing.T, out upgradeOutput, blobs blob.PublicationReader, capturedAt time.Time) (upgradeReferenceReport, error) {
	t.Helper()
	ctx := t.Context()
	snapshot := newUpgradeSnapshot(out.all())
	var report upgradeReferenceReport
	var work []jobslots.RecoveryAttachment
	for _, record := range out.jobs {
		job, err := jobs.VerifyRecoveryRecord(ctx, record.Key, record.Value, blobs, capturedAt)
		if err != nil {
			return report, err
		}
		work = append(work, jobslots.RecoveryAttachment{Account: job.Account, ClaimID: job.SlotID, JobID: job.ID, Kind: "video", Released: job.SlotReleased, Finished: job.State.Terminal()})
		if _, err := jobs.VerifyRecoveryExecution(ctx, snapshot, job); err != nil {
			return report, err
		}
		if _, err := jobs.VerifyRecoveryCorrections(ctx, snapshot, job); err != nil {
			return report, err
		}
		report.jobs++
	}
	for _, record := range out.batches {
		batch, missing, err := jobs.VerifyRecoveryBatch(ctx, record.Key, record.Value, snapshot)
		if err != nil {
			return report, err
		}
		work = append(work, jobslots.RecoveryAttachment{Account: batch.Account, ClaimID: batch.SlotID, JobID: batch.ID, Kind: "batch", Released: batch.SlotReleased, Finished: batch.RunFinished})
		report.batches++
		report.missingBatchFiles += missing
	}
	type account struct {
		total   *int64
		history bool
		held    int64
	}
	accounts := map[string]*account{}
	claims := map[[2]string]*jobslots.Claim{}
	for _, record := range out.slots {
		item, err := jobslots.VerifyRecoveryRecord(record)
		if err != nil {
			return report, err
		}
		state := accounts[item.Account]
		if state == nil {
			state = &account{}
			accounts[item.Account] = state
		}
		switch {
		case item.Total != nil:
			state.total = item.Total
		case item.History:
			state.history = true
		case item.Claim != nil:
			claims[[2]string{item.Account, item.Claim.ID}] = item.Claim
			report.claims++
			if !item.Claim.Released {
				state.held++
				report.held++
			}
		}
	}
	for _, state := range accounts {
		if err := jobslots.VerifyRecoveryTotal(state.total, state.history, state.held); err != nil {
			return report, err
		}
	}
	for _, claim := range claims {
		var attached *jobslots.RecoveryAttachment
		for index := range work {
			if work[index].Account == claim.Account && work[index].Kind == claim.Kind && work[index].JobID == claim.JobID {
				attached = &work[index]
			}
		}
		if err := jobslots.VerifyRecoveryAttachment(claim, attached); err != nil {
			return report, err
		}
	}
	for index := range work {
		if work[index].ClaimID == "" {
			if work[index].Released {
				return report, jobslots.ErrHistoryUnknown
			}
			continue
		}
		if err := jobslots.VerifyRecoveryAttachment(claims[[2]string{work[index].Account, work[index].ClaimID}], &work[index]); err != nil {
			return report, err
		}
		report.attachments++
	}
	return report, nil
}

func TestUpgradedRecordsPassRecoveryReferenceChecks(t *testing.T) {
	out := convertUpgradeSource(t, loadUpgradeSource(t))
	for _, capturedAt := range []time.Time{upgradeAt, upgradeLater} {
		t.Run(capturedAt.Format(time.DateOnly), func(t *testing.T) {
			blobs, err := blob.NewFilesystem(t.TempDir())
			require.NoError(t, err)
			_, err = blobs.Publish(t.Context(), upgradeAssetKey, bytes.NewReader(upgradeAsset))
			require.NoError(t, err)
			report, err := checkUpgradeReferences(t, out, blobs, capturedAt)
			require.NoError(t, err)
			// The batch files are records of the files owner. Missing files are
			// counted for reconciliation and are not refusals.
			require.Equal(t, upgradeReferenceReport{jobs: 2, batches: 1, missingBatchFiles: 2, claims: 1, held: 1, attachments: 1}, report)
		})
	}
}

// The completed asset expires at 2026-12-04T03:25:08Z. Before that time its
// bytes must exist. After it, the record is valid without them.
func TestUpgradedAssetReferenceFollowsItsRetentionWindow(t *testing.T) {
	out := convertUpgradeSource(t, loadUpgradeSource(t))
	blobs, err := blob.NewFilesystem(t.TempDir())
	require.NoError(t, err)
	_, err = checkUpgradeReferences(t, out, blobs, upgradeAt)
	require.ErrorIs(t, err, jobs.ErrCorruptRecord)
	require.ErrorIs(t, err, blob.ErrNotFound)
	_, err = checkUpgradeReferences(t, out, blobs, upgradeLater)
	require.NoError(t, err)
	wrong, err := blob.NewFilesystem(t.TempDir())
	require.NoError(t, err)
	_, err = wrong.Publish(t.Context(), upgradeAssetKey, strings.NewReader("short"))
	require.NoError(t, err)
	_, err = checkUpgradeReferences(t, out, wrong, upgradeLater)
	require.ErrorIs(t, err, jobs.ErrCorruptRecord, "bytes of the wrong size are refused in each window")
}

func TestUpgradeSlotTotalsFollowTheWorkThatHoldsSlots(t *testing.T) {
	source := loadUpgradeSource(t)
	out := convertUpgradeSource(t, source)
	stale := slices.Clone(source.counters)
	stale[0].Value = []byte("4")
	staleSlots, err := jobslots.UpgradeOutstandingJobs(stale, upgradeClaims(out.claims))
	require.NoError(t, err)
	require.Equal(t, out.slots, staleSlots, "a v1.2.1 count that differs from the work does not set the total")
}

func TestUpgradeJobsRefusesRecordsItCannotRead(t *testing.T) {
	source := loadUpgradeSource(t)
	running := source.jobs[1]
	require.Contains(t, string(running.Value), `"state":"running"`)
	edit := func(record storage.TransferRecord, old, next string) storage.TransferRecord {
		require.Contains(t, string(record.Value), old)
		record.Value = []byte(strings.Replace(string(record.Value), old, next, 1))
		return record
	}
	expiring := running
	expiring.ExpiresAtMillis = 1
	moved := running
	moved.Key += "x"
	cases := map[string]struct {
		records   []storage.TransferRecord
		operation string
		key       string
	}{
		"unknown field":         {[]storage.TransferRecord{edit(running, `"schema_version":1,`, `"schema_version":1,"slot_id":"x",`)}, upgradeOperation, running.Key},
		"current schema":        {[]storage.TransferRecord{edit(running, `"schema_version":1,`, `"schema_version":6,`)}, upgradeOperation, running.Key},
		"no provider reference": {[]storage.TransferRecord{edit(running, `"provider_job_id":"vid_su1_1",`, ``)}, upgradeOperation, running.Key},
		"invalid state":         {[]storage.TransferRecord{edit(running, `"state":"running"`, `"state":"paused"`)}, upgradeOperation, running.Key},
		"key mismatch":          {[]storage.TransferRecord{moved}, upgradeOperation, moved.Key},
		"expiry":                {[]storage.TransferRecord{expiring}, upgradeOperation, running.Key},
		"duplicate key":         {[]storage.TransferRecord{running, running}, upgradeOperation, running.Key},
		"outside prefix":        {[]storage.TransferRecord{source.batches[0]}, upgradeOperation, source.batches[0].Key},
		"no operation":          {source.jobs, " ", ""},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			records, slots, err := jobs.UpgradeJobs(test.records, test.operation)
			require.ErrorIs(t, err, jobs.ErrUpgradeRefused)
			require.ErrorContains(t, err, test.key)
			require.Nil(t, records)
			require.Nil(t, slots)
		})
	}
}

func TestUpgradeBatchesRefusesRecordsItCannotRead(t *testing.T) {
	source := loadUpgradeSource(t)
	batch := source.batches[0]
	edit := func(old, next string) storage.TransferRecord {
		require.Contains(t, string(batch.Value), old)
		record := batch
		record.Value = []byte(strings.Replace(string(batch.Value), old, next, 1))
		return record
	}
	unfinished := edit(`"state":"completed","total_lines":2,"completed_lines":2,`, `"state":"running","total_lines":2,"completed_lines":1,`)
	unfinished.Value = []byte(strings.Replace(string(unfinished.Value), `,"terminal_at":"2026-12-02T21:25:07.39767-06:00"`, ``, 1))
	cases := map[string][]storage.TransferRecord{
		"unfinished":     {unfinished},
		"unknown field":  {edit(`"schema_version":1,`, `"schema_version":1,"run_finished":true,`)},
		"current schema": {edit(`"schema_version":1,`, `"schema_version":5,`)},
		"duplicate key":  {batch, batch},
		"outside prefix": {source.jobs[0]},
	}
	for name, records := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := jobs.UpgradeBatches(records)
			require.ErrorIs(t, err, jobs.ErrUpgradeRefused)
			require.ErrorContains(t, err, records[0].Key)
			require.Nil(t, out)
		})
	}
}

// upgradeEdit changes one exact span of a v1.2.1 record value.
func upgradeEdit(t *testing.T, record storage.TransferRecord, old, next string) storage.TransferRecord {
	t.Helper()
	require.Contains(t, string(record.Value), old)
	record.Value = []byte(strings.Replace(string(record.Value), old, next, 1))
	return record
}

// A terminal v1.2.1 job without accounted_at still holds its slot, because
// v1.2.1 released the slot only after accounting. The converted job keeps a
// claim, and the current gateway settles it and releases the claim.
func TestUpgradedUnaccountedTerminalJobSettlesItsSlot(t *testing.T) {
	source := loadUpgradeSource(t)
	completed := source.jobs[0]
	require.Contains(t, string(completed.Value), upgradeCompletedJob)
	source.jobs[0] = upgradeEdit(t, completed, `"accounted_at":"2026-12-02T21:25:08.538882-06:00"`, `"accounted_at":"0001-01-01T00:00:00Z"`)
	out := convertUpgradeSource(t, source)
	require.Len(t, out.claims, 2)

	blobs, err := blob.NewFilesystem(t.TempDir())
	require.NoError(t, err)
	_, err = blobs.Publish(t.Context(), upgradeAssetKey, bytes.NewReader(upgradeAsset))
	require.NoError(t, err)
	report, err := checkUpgradeReferences(t, out, blobs, upgradeAt)
	require.NoError(t, err)
	require.Equal(t, upgradeReferenceReport{jobs: 2, batches: 1, missingBatchFiles: 2, claims: 2, held: 2, attachments: 2}, report)

	repotest.Run(t, func(t *testing.T, backing storage.KVStore) {
		ctx := t.Context()
		writeUpgradeOutput(t, backing, out)
		records, err := jobs.OpenRepository(backing)
		require.NoError(t, err)
		meter, err := jobslots.Open(backing)
		require.NoError(t, err)
		accountant := &recordingAccountant{}
		notifier := &recordingNotifier{}
		service, err := jobs.NewService(records, jobs.WithJobMeter(meter), jobs.WithAccountant(accountant), jobs.WithNotifier(notifier), jobs.WithClock(func() time.Time { return upgradeAt }))
		require.NoError(t, err)
		runner := &recordingRunner{}

		settled, err := service.Refresh(ctx, runner, upgradeAccount, upgradeCompletedJob)
		require.NoError(t, err)
		require.Zero(t, runner.polls, "a terminal job needs no provider poll")
		require.Equal(t, jobs.JobStateCompleted, settled.State)
		require.True(t, settled.Accounted())
		require.True(t, settled.SlotReleased)
		require.Len(t, accountant.all(), 1)
		require.Len(t, notifier.all(), 1)
		total, err := meter.Total(ctx, upgradeAccount)
		require.NoError(t, err)
		require.Equal(t, int64(1), total, "only the running job still holds a slot")
	})
}

// The fixture batch files belong to the files owner, and this lane cannot
// write file records with the fixture IDs. The current file writers create
// the files here, and a copy of the fixture batch names them.
func TestUpgradedBatchFindsItsFiles(t *testing.T) {
	ctx := t.Context()
	store := storage.NewMockStore()
	t.Cleanup(func() { _ = store.Close() })
	fileRecords, err := files.OpenRepository(store)
	require.NoError(t, err)
	blobs, err := blob.NewFilesystem(t.TempDir())
	require.NoError(t, err)
	fileService, err := files.NewService(fileRecords, blobs, files.WithClock(func() time.Time { return upgradeAt }))
	require.NoError(t, err)
	content := "{\"custom_id\":\"line-1\"}\n{\"custom_id\":\"line-2\"}\n"
	input, err := fileService.Upload(ctx, files.UploadRequest{Account: upgradeAccount, Filename: "input.jsonl", Purpose: files.PurposeBatch, Size: int64(len(content))}, strings.NewReader(content))
	require.NoError(t, err)
	output, err := fileService.PrepareOutput(ctx, upgradeAccount, upgradeBatchID+":output", "output.jsonl", 0)
	require.NoError(t, err)

	source := loadUpgradeSource(t)
	named := upgradeEdit(t, source.batches[0], `"input_file_id":"file-9be0191f21c740bc9d3e4d7c11af27f2"`, `"input_file_id":"`+input.ID+`"`)
	named = upgradeEdit(t, named, `"output_file_id":"file-cb14c35d5629458b8944c1ee5279f800"`, `"output_file_id":"`+output.ID+`"`)
	converted, err := jobs.UpgradeBatches([]storage.TransferRecord{named})
	require.NoError(t, err)
	batch, missing, err := jobs.VerifyRecoveryBatch(ctx, converted[0].Key, converted[0].Value, store)
	require.NoError(t, err)
	require.Zero(t, missing)
	require.Equal(t, input.ID, batch.InputFileID)
	require.Equal(t, output.ID, batch.OutputFileID)

	swapped := upgradeEdit(t, source.batches[0], `"input_file_id":"file-9be0191f21c740bc9d3e4d7c11af27f2"`, `"input_file_id":"`+output.ID+`"`)
	converted, err = jobs.UpgradeBatches([]storage.TransferRecord{swapped})
	require.NoError(t, err)
	_, _, err = jobs.VerifyRecoveryBatch(ctx, converted[0].Key, converted[0].Value, store)
	require.ErrorIs(t, err, jobs.ErrCorruptBatchRecord, "the check reads the file purpose")
}
