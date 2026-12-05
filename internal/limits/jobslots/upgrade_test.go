package jobslots_test

import (
	"bufio"
	"cmp"
	"encoding/json/v2"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/limits/jobslots"
	"github.com/agentstation/starport/internal/repotest"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

const (
	upgradeAccount = "acct-alpha"
	upgradeOther   = "acct-beta"
)

var upgradeCreatedAt = time.Date(2026, 12, 3, 3, 30, 0, 0, time.FixedZone("CST", -6*60*60))

// loadUpgradeCounters reads the v1.2.1 counter records of the SU1 fixture.
func loadUpgradeCounters(t *testing.T) []storage.TransferRecord {
	t.Helper()
	file, err := os.Open("testdata/upgrade-v121.jsonl")
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	var records []storage.TransferRecord
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		var line struct {
			Key   string `json:"key"`
			Value []byte `json:"value"`
		}
		require.NoError(t, json.Unmarshal(lines.Bytes(), &line, json.RejectUnknownMembers(true)))
		records = append(records, storage.TransferRecord{Key: line.Key, Value: line.Value})
	}
	require.NoError(t, lines.Err())
	require.Len(t, records, 1)
	return records
}

func upgradeCounter(account, value string) storage.TransferRecord {
	return storage.TransferRecord{Key: limits.OutstandingJobsPrefix + account, Value: []byte(value)}
}

func upgradeVideoClaim(account, id, jobID string) jobslots.UpgradeClaim {
	return jobslots.UpgradeClaim{Account: account, ID: id, JobID: jobID, Kind: "video", CreatedAt: upgradeCreatedAt}
}

// checkUpgradeOutput applies the recovery checks of the current owner to the
// converted records and returns the claims of each account.
func checkUpgradeOutput(t *testing.T, output []storage.TransferRecord) map[string][]*jobslots.Claim {
	t.Helper()
	require.True(t, slices.IsSortedFunc(output, func(a, b storage.TransferRecord) int { return cmp.Compare(a.Key, b.Key) }))
	totals := map[string]*int64{}
	history := map[string]bool{}
	claims := map[string][]*jobslots.Claim{}
	for _, record := range output {
		checked, err := jobslots.VerifyRecoveryRecord(record)
		require.NoError(t, err, record.Key)
		switch {
		case checked.Total != nil:
			require.Nil(t, totals[checked.Account], record.Key)
			totals[checked.Account] = checked.Total
		case checked.History:
			history[checked.Account] = true
		default:
			require.True(t, checked.Claim.Attached, record.Key)
			require.False(t, checked.Claim.Released, record.Key)
			require.Equal(t, time.UTC, checked.Claim.CreatedAt.Location(), record.Key)
			claims[checked.Account] = append(claims[checked.Account], checked.Claim)
		}
	}
	for account, total := range totals {
		require.NoError(t, jobslots.VerifyRecoveryTotal(total, history[account], int64(len(claims[account]))), account)
	}
	for account := range claims {
		require.NotNil(t, totals[account], account)
	}
	return claims
}

func writeUpgradeOutput(t *testing.T, backing storage.KVStore, output []storage.TransferRecord) *jobslots.Store {
	t.Helper()
	for _, record := range output {
		require.NoError(t, backing.Set(t.Context(), record.Key, record.Value))
	}
	slots, err := jobslots.Open(backing)
	require.NoError(t, err)
	return slots
}

func TestUpgradeSourceCounterIsRefusedByCurrentStore(t *testing.T) {
	repotest.Run(t, func(t *testing.T, backing storage.KVStore) {
		for _, record := range loadUpgradeCounters(t) {
			require.NoError(t, backing.Set(t.Context(), record.Key, record.Value))
		}
		slots, err := jobslots.Open(backing)
		require.NoError(t, err)
		_, err = slots.Total(t.Context(), upgradeAccount)
		require.ErrorIs(t, err, jobslots.ErrHistoryUnknown)
		err = slots.Reserve(t.Context(), upgradeAccount, "claim-new", "job-new", "video", 0)
		require.ErrorIs(t, err, jobslots.ErrHistoryUnknown)
	})
}

func TestUpgradeOutstandingJobsConvertsV121Fixture(t *testing.T) {
	source := loadUpgradeCounters(t)
	original := slices.Clone(source)
	claims := []jobslots.UpgradeClaim{upgradeVideoClaim(upgradeAccount, "slot-fixture", "job-fixture")}
	output, err := jobslots.UpgradeOutstandingJobs(source, claims)
	require.NoError(t, err)
	require.Equal(t, original, source)
	require.Len(t, output, 3)
	require.Equal(t, limits.OutstandingJobsPrefix+upgradeAccount, output[0].Key)
	require.JSONEq(t, `{"version":3,"total":1}`, string(output[0].Value))
	for _, record := range output[1:] {
		require.Contains(t, record.Key, jobslots.ClaimStoragePrefix)
	}
	again, err := jobslots.UpgradeOutstandingJobs(slices.Clone(source), claims)
	require.NoError(t, err)
	require.Equal(t, output, again)

	held := checkUpgradeOutput(t, output)
	require.Len(t, held[upgradeAccount], 1)
	require.Equal(t, upgradeCreatedAt.UTC(), held[upgradeAccount][0].CreatedAt)

	repotest.Run(t, func(t *testing.T, backing storage.KVStore) {
		slots := writeUpgradeOutput(t, backing, output)
		total, err := slots.Total(t.Context(), upgradeAccount)
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		claim, err := slots.Get(t.Context(), upgradeAccount, "slot-fixture")
		require.NoError(t, err)
		require.True(t, claim.Attached)
		require.Equal(t, "job-fixture", claim.JobID)
		require.Equal(t, "video", claim.Kind)
	})
}

// TestUpgradeSlotTotalsFollowTheWorkThatHoldsSlots proves the counter rule.
// The v1.2.1 value cannot set the total: v1.2.1 released a slot for a batch
// that reserved none, so the value can be below the work or negative, and a
// batch that a restart ended never released its slot, so the value can be
// above the work. The total is the number of claims that converted work holds.
func TestUpgradeSlotTotalsFollowTheWorkThatHoldsSlots(t *testing.T) {
	work := []jobslots.UpgradeClaim{
		upgradeVideoClaim(upgradeAccount, "slot-a", "job-a"),
		{Account: upgradeAccount, ID: "slot-b", JobID: "batch-b", Kind: "batch", CreatedAt: upgradeCreatedAt},
		upgradeVideoClaim(upgradeOther, "slot-c", "job-c"),
	}
	reference, err := jobslots.UpgradeOutstandingJobs(nil, work)
	require.NoError(t, err)
	cases := []struct {
		name    string
		counter string
	}{
		{"equal to the work", "2"},
		{"above the work", "5"},
		{"below the work", "1"},
		{"zero with work", "0"},
		{"negative", "-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			output, err := jobslots.UpgradeOutstandingJobs([]storage.TransferRecord{upgradeCounter(upgradeAccount, tc.counter)}, work)
			require.NoError(t, err)
			require.Equal(t, reference, output)
			held := checkUpgradeOutput(t, output)
			require.Len(t, held[upgradeAccount], 2)
			require.Len(t, held[upgradeOther], 1)
			repotest.Run(t, func(t *testing.T, backing storage.KVStore) {
				slots := writeUpgradeOutput(t, backing, output)
				total, err := slots.Total(t.Context(), upgradeAccount)
				require.NoError(t, err)
				require.Equal(t, int64(2), total)
				require.NoError(t, slots.Release(t.Context(), upgradeAccount, "slot-a"))
				require.NoError(t, slots.Release(t.Context(), upgradeAccount, "slot-a"))
				total, err = slots.Total(t.Context(), upgradeAccount)
				require.NoError(t, err)
				require.Equal(t, int64(1), total)
				total, err = slots.Total(t.Context(), upgradeOther)
				require.NoError(t, err)
				require.Equal(t, int64(1), total)
			})
		})
	}
}

func TestUpgradeCounterWithoutWorkBecomesAnEmptyHistory(t *testing.T) {
	output, err := jobslots.UpgradeOutstandingJobs([]storage.TransferRecord{upgradeCounter(upgradeAccount, "3")}, nil)
	require.NoError(t, err)
	require.Len(t, output, 2)
	require.Equal(t, limits.OutstandingJobsPrefix+upgradeAccount, output[0].Key)
	require.JSONEq(t, `{"version":3,"total":0}`, string(output[0].Value))
	require.Equal(t, jobslots.ClaimStoragePrefix+"YWNjdC1hbHBoYQ:history", output[1].Key)
	require.Equal(t, []byte("3"), output[1].Value)
	require.Empty(t, checkUpgradeOutput(t, output))
	repotest.Run(t, func(t *testing.T, backing storage.KVStore) {
		slots := writeUpgradeOutput(t, backing, output)
		total, err := slots.Total(t.Context(), upgradeAccount)
		require.NoError(t, err)
		require.Zero(t, total)
		require.NoError(t, slots.Reserve(t.Context(), upgradeAccount, "slot-new", "job-new", "video", 1))
		total, err = slots.Total(t.Context(), upgradeAccount)
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
	})
}

func TestUpgradedClaimNeedsItsWork(t *testing.T) {
	output, err := jobslots.UpgradeOutstandingJobs(nil, []jobslots.UpgradeClaim{upgradeVideoClaim(upgradeAccount, "slot-a", "job-a")})
	require.NoError(t, err)
	claim := checkUpgradeOutput(t, output)[upgradeAccount][0]
	work := jobslots.RecoveryAttachment{Account: upgradeAccount, ClaimID: "slot-a", JobID: "job-a", Kind: "video"}
	require.NoError(t, jobslots.VerifyRecoveryAttachment(claim, &work))
	require.ErrorIs(t, jobslots.VerifyRecoveryAttachment(claim, nil), jobslots.ErrHistoryUnknown)
}

func TestUpgradeOutstandingJobsRefusesInputItCannotRead(t *testing.T) {
	valid := upgradeVideoClaim(upgradeAccount, "slot-a", "job-a")
	counterKey := limits.OutstandingJobsPrefix + upgradeAccount
	cases := []struct {
		name    string
		source  []storage.TransferRecord
		claims  []jobslots.UpgradeClaim
		mention string
	}{
		{"current counter", []storage.TransferRecord{upgradeCounter(upgradeAccount, `{"version":3,"total":1}`)}, nil, counterKey},
		{"leading zero", []storage.TransferRecord{upgradeCounter(upgradeAccount, "01")}, nil, counterKey},
		{"space", []storage.TransferRecord{upgradeCounter(upgradeAccount, " 1")}, nil, counterKey},
		{"plus sign", []storage.TransferRecord{upgradeCounter(upgradeAccount, "+1")}, nil, counterKey},
		{"empty", []storage.TransferRecord{upgradeCounter(upgradeAccount, "")}, nil, counterKey},
		{"overflow", []storage.TransferRecord{upgradeCounter(upgradeAccount, "9223372036854775808")}, nil, counterKey},
		{"expiry", []storage.TransferRecord{{Key: counterKey, Value: []byte("1"), ExpiresAtMillis: 1}}, nil, counterKey},
		{"duplicate key", []storage.TransferRecord{upgradeCounter(upgradeAccount, "1"), upgradeCounter(upgradeAccount, "1")}, nil, counterKey},
		{"blank account", []storage.TransferRecord{upgradeCounter(" ", "1")}, nil, limits.OutstandingJobsPrefix + " "},
		{"outside prefix", []storage.TransferRecord{{Key: "limits:v1:stored_bytes:" + upgradeAccount, Value: []byte("1")}}, nil, "limits:v1:stored_bytes:" + upgradeAccount},
		{"incomplete claim", nil, []jobslots.UpgradeClaim{{Account: upgradeAccount, ID: "slot-a", JobID: "job-a", Kind: "audio", CreatedAt: upgradeCreatedAt}}, `"slot-a"`},
		{"claim without time", nil, []jobslots.UpgradeClaim{{Account: upgradeAccount, ID: "slot-a", JobID: "job-a", Kind: "video"}}, `"slot-a"`},
		{"duplicate claim ID", nil, []jobslots.UpgradeClaim{valid, upgradeVideoClaim(upgradeAccount, "slot-a", "job-b")}, `"slot-a"`},
		{"work with two claims", nil, []jobslots.UpgradeClaim{valid, upgradeVideoClaim(upgradeAccount, "slot-b", "job-a")}, `"slot-b"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			output, err := jobslots.UpgradeOutstandingJobs(tc.source, tc.claims)
			require.ErrorIs(t, err, jobslots.ErrUpgradeRefused)
			require.ErrorContains(t, err, tc.mention)
			require.Nil(t, output)
		})
	}
}
