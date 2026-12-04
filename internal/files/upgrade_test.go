package files

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/blob"
	"github.com/agentstation/starport/internal/limits/storedbytes"
	"github.com/agentstation/starport/internal/storage"
)

// The fixture window holds the conversion time. The later window falls after
// the 30-day retention of each fixture file (2027-01-02).
var (
	upgradeConversionTime = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	upgradeLaterWindow    = time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
)

// upgradeFixture reads the v1.2.1 file records that the SU1 fixture captured.
func upgradeFixture(t *testing.T) []storage.TransferRecord {
	t.Helper()
	data, err := os.Open(filepath.Join("testdata", "upgrade", "kv.jsonl"))
	require.NoError(t, err)
	defer func() { _ = data.Close() }()
	var records []storage.TransferRecord
	scanner := bufio.NewScanner(data)
	for scanner.Scan() {
		var line struct {
			Key   string `json:"key"`
			PTTL  int64  `json:"pttl_ms"`
			Value string `json:"value"`
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &line))
		value, err := base64.StdEncoding.DecodeString(line.Value)
		require.NoError(t, err)
		require.Equal(t, int64(-1), line.PTTL, "the fixture file records are persistent")
		records = append(records, storage.TransferRecord{Key: line.Key, Value: value})
	}
	require.NoError(t, scanner.Err())
	require.Len(t, records, 3)
	return records
}

func upgradeSourceFields(t *testing.T, value []byte) upgradeSourceRecord {
	t.Helper()
	var stored upgradeSourceRecord
	require.NoError(t, json.Unmarshal(value, &stored))
	return stored
}

func strictlyDecoded(t *testing.T, value []byte) File {
	t.Helper()
	var retained RecoveryFile
	require.NoError(t, retained.UnmarshalJSON(value))
	return retained.state.file
}

// fixtureObjects publishes the fixture objects under their v1.2.1 flat names.
func fixtureObjects(t *testing.T, store blob.Store, records []storage.TransferRecord) {
	t.Helper()
	for _, record := range records {
		name := upgradeSourceFields(t, record.Value).BlobKey
		body, err := os.ReadFile(filepath.Join("testdata", "upgrade", "objects", name))
		require.NoError(t, err)
		_, err = store.Publish(t.Context(), name, bytes.NewReader(body))
		require.NoError(t, err)
	}
}

func TestUpgradeRecordsConvertTheFixture(t *testing.T) {
	source := upgradeFixture(t)
	for _, record := range source {
		var retained RecoveryFile
		require.ErrorIs(t, retained.UnmarshalJSON(record.Value), ErrCorruptRecord, "the v1.2.1 record must refuse before conversion")
	}

	converted, stored, err := UpgradeRecords(source)
	require.NoError(t, err)
	require.Len(t, converted, len(source))
	require.True(t, slices.IsSortedFunc(converted, func(a, b storage.TransferRecord) int { return strings.Compare(a.Key, b.Key) }))

	refusals := 0
	var total int64
	for index, record := range converted {
		var retained RecoveryFile
		if retained.UnmarshalJSON(record.Value) != nil {
			refusals++
			continue
		}
		file := retained.state.file
		original := upgradeSourceFields(t, source[index].Value)
		require.Equal(t, source[index].Key, record.Key)
		require.Equal(t, source[index].ExpiresAtMillis, record.ExpiresAtMillis)
		require.Equal(t, storageKey(file.Account, file.ID), record.Key)
		require.Equal(t, original.ID, file.ID)
		require.Equal(t, original.Account, file.Account)
		require.Equal(t, original.Filename, file.Filename)
		require.Equal(t, original.Purpose, file.Purpose, "purpose is kept")
		require.Equal(t, original.Bytes, file.Bytes)
		require.Equal(t, original.State, file.State)
		require.True(t, original.CreatedAt.Equal(file.CreatedAt))
		require.True(t, original.ExpiresAt.Equal(file.ExpiresAt), "retention is kept")
		require.Equal(t, original.BlobKey, file.blobKey, "the logical blob key is kept")
		require.True(t, file.metered)
		require.False(t, file.outputPublished)
		require.Empty(t, file.outputIdentity)
		require.Empty(t, file.outputDigest)
		require.Zero(t, file.outputBound)
		require.Equal(t, UpgradeStoredFile{Account: file.Account, ID: file.ID, Bytes: file.Bytes, State: file.State}, stored[index])
		total += stored[index].Bytes
	}
	require.Zero(t, refusals)

	purposes := map[Purpose]int64{}
	for index, record := range converted {
		file := strictlyDecoded(t, record.Value)
		purposes[file.Purpose] = stored[index].Bytes
		require.Equal(t, "acct-alpha", file.Account)
		require.Equal(t, FileStateReady, file.State)
	}
	require.Equal(t, map[Purpose]int64{PurposeUserData: 26, PurposeBatch: 308, PurposeBatchOutput: 910}, purposes)
	// The census records the v1.2.1 stored_bytes counter of acct-alpha as 1244.
	require.Equal(t, int64(1244), total)
}

func TestUpgradeRecordsAreDeterministic(t *testing.T) {
	source := upgradeFixture(t)
	first, firstStored, err := UpgradeRecords(source)
	require.NoError(t, err)
	reversed := slices.Clone(source)
	slices.Reverse(reversed)
	second, secondStored, err := UpgradeRecords(reversed)
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Equal(t, firstStored, secondStored)

	empty, emptyStored, err := UpgradeRecords(nil)
	require.NoError(t, err)
	require.Empty(t, empty)
	require.Empty(t, emptyStored)
}

func TestUpgradeRecordsKeepStateAndTTL(t *testing.T) {
	base := upgradeFixture(t)[0]
	for _, state := range []FileState{FileStatePending, FileStateReady, FileStateDeleting} {
		t.Run(string(state), func(t *testing.T) {
			var fields map[string]any
			require.NoError(t, json.Unmarshal(base.Value, &fields))
			fields["state"] = string(state)
			value, err := json.Marshal(fields)
			require.NoError(t, err)
			ttl := upgradeConversionTime.Add(time.Hour).UnixMilli()
			converted, stored, err := UpgradeRecords([]storage.TransferRecord{{Key: base.Key, Value: value, ExpiresAtMillis: ttl}})
			require.NoError(t, err)
			require.Len(t, converted, 1)
			require.Equal(t, ttl, converted[0].ExpiresAtMillis)
			file := strictlyDecoded(t, converted[0].Value)
			require.Equal(t, state, file.State)
			require.True(t, file.metered)
			require.Equal(t, []UpgradeStoredFile{{Account: file.Account, ID: file.ID, Bytes: 26, State: state}}, stored)
		})
	}
}

func TestUpgradeRecordsRefuseAnUnreadableRecord(t *testing.T) {
	fixture := upgradeFixture(t)
	base := fixture[0]
	edit := func(change func(map[string]any)) []byte {
		var fields map[string]any
		require.NoError(t, json.Unmarshal(base.Value, &fields))
		change(fields)
		value, err := json.Marshal(fields)
		require.NoError(t, err)
		return value
	}
	current := strictlyDecoded(t, func() []byte {
		converted, _, err := UpgradeRecords([]storage.TransferRecord{base})
		require.NoError(t, err)
		return converted[0].Value
	}())
	currentValue, err := encodeFile(current)
	require.NoError(t, err)

	otherAccountKey := storageKey("acct-beta", upgradeSourceFields(t, base.Value).ID)
	cases := map[string][]storage.TransferRecord{
		"other prefix":    {{Key: "jobs:v1:account:YWNjdC1hbHBoYQ:id:am9i", Value: base.Value}},
		"not JSON":        {{Key: base.Key, Value: []byte("{")}},
		"unknown field":   {{Key: base.Key, Value: edit(func(f map[string]any) { f["owner"] = "x" })}},
		"current schema":  {{Key: base.Key, Value: currentValue}},
		"future schema":   {{Key: base.Key, Value: edit(func(f map[string]any) { f["schema_version"] = 2 })}},
		"key mismatch":    {{Key: otherAccountKey, Value: base.Value}},
		"bad purpose":     {{Key: base.Key, Value: edit(func(f map[string]any) { f["purpose"] = "fine-tune" })}},
		"bad state":       {{Key: base.Key, Value: edit(func(f map[string]any) { f["state"] = "lost" })}},
		"bad blob key":    {{Key: base.Key, Value: edit(func(f map[string]any) { f["blob_key"] = "data/" + f["blob_key"].(string) })}},
		"no blob key":     {{Key: base.Key, Value: edit(func(f map[string]any) { f["blob_key"] = "" })}},
		"negative size":   {{Key: base.Key, Value: edit(func(f map[string]any) { f["bytes"] = -1 })}},
		"no created time": {{Key: base.Key, Value: edit(func(f map[string]any) { delete(f, "created_at") })}},
		"too large":       {{Key: base.Key, Value: edit(func(f map[string]any) { f["filename"] = strings.Repeat("a", 16384) })}},
		"duplicate key":   {base, base},
	}
	for name, records := range cases {
		t.Run(name, func(t *testing.T) {
			// A good record next to the bad one must not hide the refusal.
			input := append(slices.Clone(fixture[1:]), records...)
			converted, stored, err := UpgradeRecords(input)
			require.ErrorIs(t, err, ErrCorruptRecord)
			require.Contains(t, err.Error(), records[len(records)-1].Key)
			require.Nil(t, converted)
			require.Nil(t, stored)
		})
	}
}

// TestUpgradeRecordsVerifyTheirBytes checks the converted records with the
// capture verifier against the fixture objects under their v1.2.1 names.
func TestUpgradeRecordsVerifyTheirBytes(t *testing.T) {
	source := upgradeFixture(t)
	converted, _, err := UpgradeRecords(source)
	require.NoError(t, err)

	for name, at := range map[string]time.Time{"fixture window": upgradeConversionTime, "later window": upgradeLaterWindow} {
		t.Run(name, func(t *testing.T) {
			objects, err := blob.NewFilesystem(t.TempDir())
			require.NoError(t, err)
			fixtureObjects(t, objects, source)
			empty, err := blob.NewFilesystem(t.TempDir())
			require.NoError(t, err)
			for _, record := range converted {
				file, err := VerifyRecoveryRecord(t.Context(), record.Key, record.Value, objects, at)
				require.NoError(t, err)
				require.Equal(t, at == upgradeLaterWindow, file.Expired(at))

				// A ready file inside its retention needs its bytes. An expired
				// file does not, because the sweep removes it.
				_, err = VerifyRecoveryRecord(t.Context(), record.Key, record.Value, empty, at)
				if at == upgradeLaterWindow {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, ErrCorruptRecord)
				}
			}
		})
	}
}

// TestUpgradeRecordsServeThroughTheService installs the converted records next
// to byte claims that the current stored-byte meter writes, then reads, lists,
// and sweeps them through the current service.
func TestUpgradeRecordsServeThroughTheService(t *testing.T) {
	source := upgradeFixture(t)
	converted, stored, err := UpgradeRecords(source)
	require.NoError(t, err)

	store := storage.NewMockStore()
	meter, err := storedbytes.NewStorageMeter(store)
	require.NoError(t, err)
	ctx := t.Context()
	initialized := map[string]bool{}
	for _, file := range stored {
		if !initialized[file.Account] {
			require.NoError(t, meter.InitializeEmpty(ctx, file.Account))
			initialized[file.Account] = true
		}
		require.NoError(t, meter.Reserve(ctx, file.Account, file.ID, file.Bytes, 0))
		attach, err := meter.Attachment(ctx, file.Account, file.ID)
		require.NoError(t, err)
		require.NoError(t, store.CompareAndSwapBatch(ctx, []storage.CompareAndSwapMutation{attach}))
		require.NoError(t, meter.Resize(ctx, file.Account, file.ID, file.Bytes))
	}
	for _, record := range converted {
		require.NoError(t, store.Set(ctx, record.Key, record.Value))
	}
	total, err := meter.Total(ctx, "acct-alpha")
	require.NoError(t, err)
	require.Equal(t, int64(1244), total)

	// The capture checks each metered file against its claim in both
	// directions.
	claims := map[string]*storedbytes.RecoveryClaim{}
	claimKeys, err := store.ScanWithPrefix(ctx, storedbytes.StoredBytesPrefix, 100)
	require.NoError(t, err)
	for _, key := range claimKeys {
		value, err := store.Get(ctx, key)
		require.NoError(t, err)
		decoded, err := storedbytes.VerifyRecoveryRecord(storage.TransferRecord{Key: key, Value: value})
		require.NoError(t, err)
		if decoded.Claim != nil {
			claims[decoded.Claim.ID] = decoded.Claim
		}
	}
	require.Len(t, claims, len(converted))
	for _, record := range converted {
		file := strictlyDecoded(t, record.Value)
		attachment := file.RecoveryByteAttachment()
		require.NoError(t, storedbytes.VerifyRecoveryAttachment(claims[file.ID], &attachment))
	}

	objects, err := blob.NewFilesystem(t.TempDir())
	require.NoError(t, err)
	fixtureObjects(t, objects, source)
	records, err := OpenRepository(store)
	require.NoError(t, err)
	now := upgradeConversionTime
	service, err := NewService(records, objects, WithMeter(meter), WithClock(func() time.Time { return now }))
	require.NoError(t, err)

	listed, err := service.List(ctx, "acct-alpha", 0)
	require.NoError(t, err)
	require.Len(t, listed, 3, "each converted file lists, the v1.2.1 batch output too")
	for _, file := range listed {
		original := upgradeSourceFields(t, source[slices.IndexFunc(source, func(r storage.TransferRecord) bool {
			return r.Key == storageKey(file.Account, file.ID)
		})].Value)
		require.Equal(t, original.Purpose, file.Purpose)
		require.True(t, original.ExpiresAt.Equal(file.ExpiresAt))
		_, reader, err := service.Open(ctx, file.Account, file.ID)
		require.NoError(t, err)
		body, err := io.ReadAll(reader)
		require.NoError(t, reader.Close())
		require.NoError(t, err)
		want, err := os.ReadFile(filepath.Join("testdata", "upgrade", "objects", original.BlobKey))
		require.NoError(t, err)
		require.Equal(t, want, body)
	}

	// In the later window, the kept retention expires each file, and the sweep
	// releases each byte claim.
	now = upgradeLaterWindow
	listed, err = service.List(ctx, "acct-alpha", 0)
	require.NoError(t, err)
	require.Empty(t, listed)
	result, err := service.Sweep(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, result.Expired)
	total, err = meter.Total(ctx, "acct-alpha")
	require.NoError(t, err)
	require.Zero(t, total)
	keys, err := store.ScanWithPrefix(ctx, StoragePrefix, 10)
	require.NoError(t, err)
	require.Empty(t, keys)
}
