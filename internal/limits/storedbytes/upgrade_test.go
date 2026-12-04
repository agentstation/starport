package storedbytes

import (
	"bufio"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/repotest"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

// The fixture window holds the v1.2.1 capture. The later time is in the next
// budget window and past the fixture files' expiry.
var (
	upgradeFixtureTime = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	upgradeLaterTime   = time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
)

// loadUpgradeFixture reads the v1.2.1 counter and the three file facts that
// testdata copies from the SU1 fixture.
func loadUpgradeFixture(t *testing.T) ([]storage.TransferRecord, []UpgradeFile) {
	t.Helper()
	handle, err := os.Open("testdata/v121-stored-bytes.jsonl")
	require.NoError(t, err)
	t.Cleanup(func() { _ = handle.Close() })
	var source []storage.TransferRecord
	lines := bufio.NewScanner(handle)
	for lines.Scan() {
		var line struct {
			Key   string `json:"key"`
			Type  string `json:"type"`
			PTTL  int64  `json:"pttl_ms"`
			Value string `json:"value"`
		}
		require.NoError(t, json.Unmarshal(lines.Bytes(), &line))
		require.Equal(t, "string", line.Type)
		require.Equal(t, int64(-1), line.PTTL)
		value, err := base64.StdEncoding.DecodeString(line.Value)
		require.NoError(t, err)
		source = append(source, storage.TransferRecord{Key: line.Key, Value: value})
	}
	require.NoError(t, lines.Err())
	data, err := os.ReadFile("testdata/v121-files.json")
	require.NoError(t, err)
	var files []UpgradeFile
	require.NoError(t, json.Unmarshal(data, &files))
	require.Len(t, source, 1)
	require.Len(t, files, 3)
	return source, files
}

// upgradeAttachments projects each file as files.File.RecoveryByteAttachment
// does for a metered file: a measured file is ready, an unmeasured one pending.
func upgradeAttachments(files []UpgradeFile) []RecoveryAttachment {
	result := make([]RecoveryAttachment, 0, len(files))
	for _, file := range files {
		result = append(result, RecoveryAttachment{Holder: file.AccountID, FileID: file.FileID, Metered: true, Ready: file.Measured, Bytes: file.Size})
	}
	return result
}

// verifyUpgradeBackupIndex repeats the stored-byte part of the backup
// reference check (recovery.inspectCapturedReferences with
// newBackupStoredByteIndex). It composes the same owner functions: the record
// check, the total-equals-held check per account, and the claim and file
// pairing in both directions.
func verifyUpgradeBackupIndex(records []storage.TransferRecord, attachments []RecoveryAttachment) error {
	type pair struct{ holder, id string }
	totals := map[string]*int64{}
	held := map[string]int64{}
	claims := map[pair]*RecoveryClaim{}
	for _, record := range records {
		switch {
		case strings.HasPrefix(record.Key, ReplayStoragePrefix), strings.HasPrefix(record.Key, upgradeV1Prefix):
			return ErrStorageHistoryUnknown
		case !strings.HasPrefix(record.Key, StoredBytesPrefix):
			continue
		}
		item, err := VerifyRecoveryRecord(record)
		if err != nil {
			return err
		}
		if _, ok := held[item.Holder]; !ok {
			held[item.Holder] = 0
		}
		if item.Total != nil {
			totals[item.Holder] = item.Total
			continue
		}
		claims[pair{item.Holder, item.Claim.ID}] = item.Claim
		if !item.Claim.Released {
			if item.Claim.Bytes > math.MaxInt64-held[item.Holder] {
				return ErrStorageHistoryUnknown
			}
			held[item.Holder] += item.Claim.Bytes
		}
	}
	for holder, sum := range held {
		if err := VerifyRecoveryTotal(totals[holder], sum); err != nil {
			return err
		}
	}
	files := map[pair]*RecoveryAttachment{}
	for i := range attachments {
		file := &attachments[i]
		files[pair{file.Holder, file.FileID}] = file
		if err := VerifyRecoveryAttachment(claims[pair{file.Holder, file.FileID}], file); err != nil {
			return err
		}
	}
	for key, claim := range claims {
		if err := VerifyRecoveryAttachment(claim, files[key]); err != nil {
			return err
		}
	}
	return nil
}

func upgradeTotals(t *testing.T, records []storage.TransferRecord) map[string]int64 {
	t.Helper()
	result := map[string]int64{}
	for _, record := range records {
		item, err := VerifyRecoveryRecord(record)
		require.NoError(t, err)
		if item.Total != nil {
			result[item.Holder] = *item.Total
		}
	}
	return result
}

func TestUpgradeStoredBytesFixturePassesBackupVerification(t *testing.T) {
	source, files := loadUpgradeFixture(t)
	attachments := upgradeAttachments(files)
	// Fail-before: the v1.2.1 record fails the capture reference check.
	require.ErrorIs(t, verifyUpgradeBackupIndex(source, attachments), ErrStorageHistoryUnknown)
	_, err := VerifyRecoveryRecord(source[0])
	require.ErrorIs(t, err, ErrStorageHistoryUnknown)

	for _, at := range []time.Time{upgradeFixtureTime, upgradeLaterTime} {
		t.Run(at.Format(time.DateOnly), func(t *testing.T) {
			converted, err := UpgradeStoredBytes(source, files, at)
			require.NoError(t, err)
			require.Len(t, converted, 4)
			require.True(t, slices.IsSortedFunc(converted, func(a, b storage.TransferRecord) int { return strings.Compare(a.Key, b.Key) }))
			for _, record := range converted {
				require.True(t, strings.HasPrefix(record.Key, StoredBytesPrefix), record.Key)
				require.Zero(t, record.ExpiresAtMillis)
				item, err := VerifyRecoveryRecord(record)
				require.NoError(t, err)
				if item.Claim != nil {
					require.True(t, item.Claim.Attached)
					require.True(t, item.Claim.Measured)
					require.False(t, item.Claim.Released)
					require.True(t, item.Claim.CreatedAt.Equal(at))
				}
			}
			require.NoError(t, verifyUpgradeBackupIndex(converted, attachments))
			var sum int64
			for _, file := range files {
				sum += file.Size
			}
			require.Equal(t, int64(26+308+910), sum)
			require.Equal(t, map[string]int64{"acct-alpha": sum}, upgradeTotals(t, converted))
		})
	}
}

func TestUpgradeVerificationMirrorRejectsDamagedOutput(t *testing.T) {
	source, files := loadUpgradeFixture(t)
	converted, err := UpgradeStoredBytes(source, files, upgradeFixtureTime)
	require.NoError(t, err)
	attachments := upgradeAttachments(files)
	totalKey := byteTotalKey("acct-alpha")

	withoutClaim := slices.DeleteFunc(slices.Clone(converted), func(r storage.TransferRecord) bool {
		return r.Key == byteClaimKey("acct-alpha", files[0].FileID)
	})
	require.ErrorIs(t, verifyUpgradeBackupIndex(withoutClaim, attachments), ErrStorageHistoryUnknown)

	extraFile := append(slices.Clone(attachments), RecoveryAttachment{Holder: "acct-alpha", FileID: "file-extra", Metered: true, Ready: true, Bytes: 1})
	require.ErrorIs(t, verifyUpgradeBackupIndex(converted, extraFile), ErrStorageHistoryUnknown)

	changedTotal := slices.Clone(converted)
	for i := range changedTotal {
		if changedTotal[i].Key == totalKey {
			changedTotal[i].Value = []byte(`{"version":2,"bytes":1243}`)
		}
	}
	require.ErrorIs(t, verifyUpgradeBackupIndex(changedTotal, attachments), ErrStorageHistoryUnknown)

	changedSize := slices.Clone(attachments)
	changedSize[0].Bytes++
	require.ErrorIs(t, verifyUpgradeBackupIndex(converted, changedSize), ErrStorageHistoryUnknown)

	withoutTotal := slices.DeleteFunc(slices.Clone(converted), func(r storage.TransferRecord) bool { return r.Key == totalKey })
	require.ErrorIs(t, verifyUpgradeBackupIndex(withoutTotal, attachments), ErrStorageHistoryUnknown)
}

func TestUpgradeStoredBytesMatchesLiveWriter(t *testing.T) {
	source, files := loadUpgradeFixture(t)
	converted, err := UpgradeStoredBytes(source, files, upgradeFixtureTime)
	require.NoError(t, err)
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := t.Context()
		meter, err := NewStorageMeter(store)
		require.NoError(t, err)
		require.NoError(t, meter.InitializeEmpty(ctx, "acct-alpha"))
		for _, file := range files {
			require.NoError(t, meter.Reserve(ctx, file.AccountID, file.FileID, file.Size, file.Bound))
			attach, err := meter.Attachment(ctx, file.AccountID, file.FileID)
			require.NoError(t, err)
			require.NoError(t, store.CompareAndSwap(ctx, attach.Key, attach.ExpectedValue, attach.NewValue))
			require.NoError(t, meter.Resize(ctx, file.AccountID, file.FileID, file.Size))
		}
		keys, err := store.ScanWithPrefix(ctx, StoredBytesPrefix, 100)
		require.NoError(t, err)
		slices.Sort(keys)
		require.Len(t, keys, len(converted))
		for i, key := range keys {
			require.Equal(t, converted[i].Key, key)
			live, err := store.Get(ctx, key)
			require.NoError(t, err)
			want, err := VerifyRecoveryRecord(converted[i])
			require.NoError(t, err)
			got, err := VerifyRecoveryRecord(storage.TransferRecord{Key: key, Value: live})
			require.NoError(t, err)
			if want.Claim != nil {
				require.NotNil(t, got.Claim)
				got.Claim.CreatedAt = want.Claim.CreatedAt
			}
			require.Equal(t, want, got)
		}
	})
}

func TestUpgradeStoredBytesOutputServesLiveMeter(t *testing.T) {
	source, files := loadUpgradeFixture(t)
	pending := UpgradeFile{AccountID: "acct-beta", FileID: "file-pending", Size: 40, Bound: 100}
	converted, err := UpgradeStoredBytes(source, append(slices.Clone(files), pending), upgradeFixtureTime)
	require.NoError(t, err)
	require.NoError(t, verifyUpgradeBackupIndex(converted, upgradeAttachments(append(slices.Clone(files), pending))))
	repotest.Run(t, func(t *testing.T, store storage.KVStore) {
		ctx := t.Context()
		for _, record := range converted {
			require.NoError(t, store.CompareAndSwap(ctx, record.Key, nil, record.Value))
		}
		meter, err := NewStorageMeter(store)
		require.NoError(t, err)
		total, err := meter.Total(ctx, "acct-alpha")
		require.NoError(t, err)
		require.Equal(t, int64(1244), total)
		require.NoError(t, meter.InitializeEmpty(ctx, "acct-alpha"))

		// A measured claim accepts only its own size again.
		require.NoError(t, meter.Resize(ctx, "acct-alpha", files[2].FileID, files[2].Size))
		require.ErrorIs(t, meter.Resize(ctx, "acct-alpha", files[2].FileID, files[2].Size+1), ErrStorageClaimConflict)
		require.ErrorIs(t, meter.Reserve(ctx, "acct-alpha", "file-new", 10485760-1243, 10485760), ErrStorageFull)
		require.NoError(t, meter.Reserve(ctx, "acct-alpha", "file-new", 100, 10485760))
		require.NoError(t, meter.Release(ctx, "acct-alpha", files[0].FileID))
		require.NoError(t, meter.Release(ctx, "acct-alpha", files[0].FileID))
		total, err = meter.Total(ctx, "acct-alpha")
		require.NoError(t, err)
		require.Equal(t, int64(1244+100-26), total)

		// A pending claim keeps its bound for the later measurement.
		require.ErrorIs(t, meter.Resize(ctx, "acct-beta", pending.FileID, 101), ErrStorageFull)
		require.NoError(t, meter.Resize(ctx, "acct-beta", pending.FileID, 60))
		total, err = meter.Total(ctx, "acct-beta")
		require.NoError(t, err)
		require.Equal(t, int64(60), total)
	})
}

func TestUpgradeStoredBytesUsesFileSumOverCounter(t *testing.T) {
	_, files := loadUpgradeFixture(t)
	// v1.2.1 DECRBY has no floor, so a negative counter is a v1.2.1 value too.
	for _, counter := range []string{"5000", "10", "0", "-26"} {
		t.Run(counter, func(t *testing.T) {
			source := []storage.TransferRecord{{Key: upgradeV1Prefix + "acct-alpha", Value: []byte(counter)}}
			converted, err := UpgradeStoredBytes(source, files, upgradeFixtureTime)
			require.NoError(t, err)
			require.Equal(t, map[string]int64{"acct-alpha": 1244}, upgradeTotals(t, converted))
			require.NoError(t, verifyUpgradeBackupIndex(converted, upgradeAttachments(files)))
		})
	}
	t.Run("counter without files", func(t *testing.T) {
		source := []storage.TransferRecord{{Key: upgradeV1Prefix + "acct-idle", Value: []byte("77")}}
		converted, err := UpgradeStoredBytes(source, nil, upgradeFixtureTime)
		require.NoError(t, err)
		require.Equal(t, []storage.TransferRecord{{Key: byteTotalKey("acct-idle"), Value: []byte(`{"version":2,"bytes":0}`)}}, converted)
		require.NoError(t, verifyUpgradeBackupIndex(converted, nil))
	})
	t.Run("files without counter and a zero-byte file", func(t *testing.T) {
		withEmpty := append(slices.Clone(files), UpgradeFile{AccountID: "acct-alpha", FileID: "file-empty", Measured: true})
		converted, err := UpgradeStoredBytes(nil, withEmpty, upgradeFixtureTime)
		require.NoError(t, err)
		require.Len(t, converted, 5)
		require.Equal(t, map[string]int64{"acct-alpha": 1244}, upgradeTotals(t, converted))
		require.NoError(t, verifyUpgradeBackupIndex(converted, upgradeAttachments(withEmpty)))
	})
	t.Run("deleting file keeps its claim until cleanup", func(t *testing.T) {
		converted, err := UpgradeStoredBytes(nil, files, upgradeFixtureTime)
		require.NoError(t, err)
		attachments := upgradeAttachments(files)
		attachments[0].Ready, attachments[0].Deleting = false, true
		require.NoError(t, verifyUpgradeBackupIndex(converted, attachments))
		require.Equal(t, map[string]int64{"acct-alpha": 1244}, upgradeTotals(t, converted))
	})
	t.Run("nothing", func(t *testing.T) {
		converted, err := UpgradeStoredBytes(nil, nil, upgradeFixtureTime)
		require.NoError(t, err)
		require.Empty(t, converted)
	})
}

func TestUpgradeStoredBytesIsDeterministic(t *testing.T) {
	source, files := loadUpgradeFixture(t)
	source = append(source, storage.TransferRecord{Key: upgradeV1Prefix + "acct-beta", Value: []byte("9")})
	files = append(files, UpgradeFile{AccountID: "acct-beta", FileID: "file-b", Size: 9, Measured: true})
	first, err := UpgradeStoredBytes(source, files, upgradeFixtureTime)
	require.NoError(t, err)
	second, err := UpgradeStoredBytes(slices.Clone(source), slices.Clone(files), upgradeFixtureTime)
	require.NoError(t, err)
	require.Equal(t, first, second)
	slices.Reverse(source)
	slices.Reverse(files)
	reversed, err := UpgradeStoredBytes(source, files, upgradeFixtureTime.In(time.FixedZone("east", 3600)))
	require.NoError(t, err)
	require.Equal(t, first, reversed)
	later, err := UpgradeStoredBytes(source, files, upgradeLaterTime)
	require.NoError(t, err)
	require.NotEqual(t, first, later)
	require.Equal(t, upgradeTotals(t, first), upgradeTotals(t, later))
}

func TestUpgradeStoredBytesRefusesUnreadableInput(t *testing.T) {
	valid := UpgradeFile{AccountID: "acct", FileID: "file", Size: 1, Measured: true}
	counter := func(key, value string) []storage.TransferRecord {
		return []storage.TransferRecord{{Key: key, Value: []byte(value)}}
	}
	long := strings.Repeat("x", 513)
	for _, tc := range []struct {
		name   string
		source []storage.TransferRecord
		files  []UpgradeFile
		at     time.Time
		names  string
	}{
		{"other prefix", counter("limits:v2:stored_bytes:acct", "1"), nil, upgradeFixtureTime, "limits:v2:stored_bytes:acct"},
		{"empty holder", counter(upgradeV1Prefix, "1"), nil, upgradeFixtureTime, upgradeV1Prefix},
		{"blank holder", counter(upgradeV1Prefix+" ", "1"), nil, upgradeFixtureTime, upgradeV1Prefix + " "},
		{"long holder", counter(upgradeV1Prefix+long, "1"), nil, upgradeFixtureTime, long},
		{"text counter", counter(upgradeV1Prefix+"acct", "abc"), nil, upgradeFixtureTime, upgradeV1Prefix + "acct"},
		{"overflowing counter", counter(upgradeV1Prefix+"acct", "9223372036854775808"), nil, upgradeFixtureTime, upgradeV1Prefix + "acct"},
		{"spaced counter", counter(upgradeV1Prefix+"acct", " 1"), nil, upgradeFixtureTime, upgradeV1Prefix + "acct"},
		{"empty counter", counter(upgradeV1Prefix+"acct", ""), nil, upgradeFixtureTime, upgradeV1Prefix + "acct"},
		{"counter expiry", []storage.TransferRecord{{Key: upgradeV1Prefix + "acct", Value: []byte("1"), ExpiresAtMillis: 1}}, nil, upgradeFixtureTime, upgradeV1Prefix + "acct"},
		{"duplicate counter", append(counter(upgradeV1Prefix+"acct", "1"), counter(upgradeV1Prefix+"acct", "2")...), nil, upgradeFixtureTime, upgradeV1Prefix + "acct"},
		{"duplicate file", nil, []UpgradeFile{valid, valid}, upgradeFixtureTime, `"file"`},
		{"empty file", nil, []UpgradeFile{{AccountID: "acct"}}, upgradeFixtureTime, `"acct"`},
		{"empty account", nil, []UpgradeFile{{FileID: "file"}}, upgradeFixtureTime, `"file"`},
		{"long file", nil, []UpgradeFile{{AccountID: "acct", FileID: long}}, upgradeFixtureTime, long},
		{"negative size", nil, []UpgradeFile{{AccountID: "acct", FileID: "file", Size: -1}}, upgradeFixtureTime, `"file"`},
		{"negative bound", nil, []UpgradeFile{{AccountID: "acct", FileID: "file", Bound: -1}}, upgradeFixtureTime, `"file"`},
		{"overflow", nil, []UpgradeFile{{AccountID: "acct", FileID: "a", Size: math.MaxInt64}, {AccountID: "acct", FileID: "b", Size: 1}}, upgradeFixtureTime, `"b"`},
		{"zero time", nil, []UpgradeFile{valid}, time.Time{}, "conversion time"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			converted, err := UpgradeStoredBytes(tc.source, tc.files, tc.at)
			require.ErrorIs(t, err, ErrUpgradeRecordInvalid)
			require.False(t, errors.Is(err, ErrStorageHistoryUnknown))
			require.Contains(t, err.Error(), tc.names)
			require.Nil(t, converted)
		})
	}
}
