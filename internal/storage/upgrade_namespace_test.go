package storage

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/valkey-io/valkey-go"
)

// upgradeNamespaceDatabase is a logical database that no other test selects.
// DBSIZE assertions need a keyspace that only this test writes.
const upgradeNamespaceDatabase = "/12"

type upgradeNamespaceFixture struct {
	raw        *ValkeyStore
	namespaced *ValkeyStore
	config     ValkeyConfig
	source     []TransferRecord
}

func newUpgradeNamespaceFixture(t *testing.T) *upgradeNamespaceFixture {
	t.Helper()
	endpoint := os.Getenv("TEST_VALKEY_URL")
	if endpoint == "" {
		t.Skip("UNVERIFIED: TEST_VALKEY_URL is required")
	}
	u, err := url.Parse(endpoint)
	require.NoError(t, err)
	u.Path = upgradeNamespaceDatabase
	config := ValkeyConfig{URL: u.String(), DeploymentID: "upgrade-" + rand.Text()}
	raw, err := openUnscopedValkeyForTest(config)
	require.NoError(t, err)
	f := &upgradeNamespaceFixture{raw: raw.(*ValkeyStore), config: config}
	t.Cleanup(func() { require.NoError(t, f.raw.Close()) })
	// Check emptiness before the flush cleanup exists, so a failure never flushes keys this test does not own.
	require.Zero(t, f.dbsize(t), "database %s must be empty and used only by this test", upgradeNamespaceDatabase)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, f.raw.client.Do(ctx, f.raw.client.B().Flushdb().Build()).Error())
	})
	namespaced, err := OpenValkey(config)
	require.NoError(t, err)
	f.namespaced = namespaced.(*ValkeyStore)
	t.Cleanup(func() { require.NoError(t, f.namespaced.Close()) })

	// A v1.2.1 source writes unprefixed keys, one of them with an expiry.
	ctx := t.Context()
	require.NoError(t, f.raw.Set(ctx, "account:v1:alpha", []byte(`{"id":"alpha"}`)))
	require.NoError(t, f.raw.Set(ctx, "apikey:v1:beta", []byte{0, 1, 255}))
	require.NoError(t, f.raw.SetWithTTL(ctx, "usage:v1:gamma", []byte("7"), time.Hour))
	for _, key := range []string{"account:v1:alpha", "apikey:v1:beta", "usage:v1:gamma"} {
		value, err := f.raw.Get(ctx, key)
		require.NoError(t, err)
		f.source = append(f.source, TransferRecord{Key: key, Value: value, ExpiresAtMillis: transferTestExpiry(t, f.raw, key)})
	}
	return f
}

func (f *upgradeNamespaceFixture) dbsize(t *testing.T) int64 {
	t.Helper()
	size, err := f.raw.client.Do(t.Context(), f.raw.client.B().Dbsize().Build()).AsInt64()
	require.NoError(t, err)
	return size
}

func (f *upgradeNamespaceFixture) records() []TransferRecord {
	return []TransferRecord{
		{Key: "account:v1:alpha", Value: []byte(`{"id":"alpha","version":2}`)},
		{Key: "apikey:v1:beta", Value: []byte{0, 1, 255}},
		{Key: "usage:v1:gamma", Value: []byte("7"), ExpiresAtMillis: time.Now().Add(time.Hour).UnixMilli()},
		{Key: "usage:v1:expired", Value: []byte("1"), ExpiresAtMillis: time.Now().Add(-time.Hour).UnixMilli()},
	}
}

func (f *upgradeNamespaceFixture) captured() []UpgradeCapturedKey {
	captured := make([]UpgradeCapturedKey, 0, len(f.source))
	for _, record := range f.source {
		captured = append(captured, UpgradeCapturedKey{Key: record.Key, ValueSHA256: UpgradeValueSHA256(record.Value)})
	}
	return captured
}

func (f *upgradeNamespaceFixture) requireSourceUnchanged(t *testing.T) {
	t.Helper()
	for _, record := range f.source {
		value, err := f.raw.Get(t.Context(), record.Key)
		require.NoError(t, err)
		require.Equal(t, record.Value, value, record.Key)
		require.Equal(t, record.ExpiresAtMillis, transferTestExpiry(t, f.raw, record.Key), record.Key)
	}
}

func (f *upgradeNamespaceFixture) requireInstalled(t *testing.T, records []TransferRecord) {
	t.Helper()
	for _, record := range records {
		value, err := f.namespaced.Get(t.Context(), record.Key)
		if record.ExpiresAtMillis != 0 && record.ExpiresAtMillis <= time.Now().UnixMilli() {
			require.ErrorIs(t, err, ErrNotFound, record.Key)
			continue
		}
		require.NoError(t, err, record.Key)
		require.Equal(t, record.Value, value, record.Key)
		require.Equal(t, record.ExpiresAtMillis, transferTestExpiry(t, f.namespaced, record.Key), record.Key)
	}
}

// partialInstall leaves the state that a process exit after one write produces.
func (f *upgradeNamespaceFixture) partialInstall(t *testing.T, claim []byte, record TransferRecord) {
	t.Helper()
	target, transfer, err := OpenImportTarget(t.Context(), Config{Type: StorageTypeValkey, Valkey: f.config})
	require.NoError(t, err)
	defer func() { require.NoError(t, target.Close()) }()
	require.NoError(t, transfer.Claim(t.Context(), claim))
	require.NoError(t, transfer.Import(t.Context(), claim, record))
}

func TestUpgradeNamespaceInstallBesideUnprefixedSource(t *testing.T) {
	f := newUpgradeNamespaceFixture(t)
	records := f.records()
	claim := []byte("upgrade:install:" + rand.Text())

	result, err := UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
	require.NoError(t, err)
	require.Equal(t, UpgradeNamespaceInstallResult{Written: 3, Expired: 1}, result)
	require.EqualValues(t, len(f.source)+3, f.dbsize(t))
	f.requireInstalled(t, records)
	f.requireSourceUnchanged(t)
	barrier, err := f.namespaced.Exists(t.Context(), TransferBarrierKey)
	require.NoError(t, err)
	require.False(t, barrier)
	state, err := InspectRecoveryStartup(t.Context(), f.namespaced)
	require.NoError(t, err)
	require.False(t, state.Activated)
}

func TestUpgradeNamespaceRerunWritesNothing(t *testing.T) {
	f := newUpgradeNamespaceFixture(t)
	records := f.records()
	claim := []byte("upgrade:rerun:" + rand.Text())
	_, err := UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
	require.NoError(t, err)
	size := f.dbsize(t)

	// WATCH flags any write to a watched key, including a barrier set and then deleted.
	watched := []string{f.namespaced.prefix + TransferBarrierKey, f.namespaced.prefix + transferActivationCurrent, f.namespaced.prefix + transferReconciliationCurrent}
	for _, record := range records {
		watched = append(watched, f.namespaced.prefix+record.Key)
	}
	for _, record := range f.source {
		watched = append(watched, record.Key)
	}
	err = f.raw.client.Dedicated(func(client valkey.DedicatedClient) error {
		require.NoError(t, client.Do(t.Context(), client.B().Watch().Key(watched...).Build()).Error())
		for range 2 {
			result, err := UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
			require.NoError(t, err)
			require.Equal(t, UpgradeNamespaceInstallResult{Present: 3, Expired: 1}, result)
		}
		results := client.DoMulti(t.Context(), client.B().Multi().Build(), client.B().Exec().Build())
		exec, err := results[1].ToArray()
		require.NoError(t, err, "a rerun wrote a watched key")
		require.Empty(t, exec)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, size, f.dbsize(t))
	f.requireInstalled(t, records)
	f.requireSourceUnchanged(t)
}

func TestUpgradeNamespaceBarrierRefusesStartupUntilInstallCompletes(t *testing.T) {
	f := newUpgradeNamespaceFixture(t)
	records := f.records()
	claim := []byte("upgrade:partial:" + rand.Text())
	f.partialInstall(t, claim, records[1])

	_, err := InspectRecoveryStartup(t.Context(), f.namespaced)
	require.ErrorIs(t, err, ErrImportRestricted)
	_, err = Open(Config{Type: StorageTypeValkey, Valkey: f.config})
	require.ErrorIs(t, err, ErrImportRestricted)

	// Another operation cannot take over the barrier.
	_, err = UpgradeNamespaceInstall(t.Context(), f.config, []byte("upgrade:other"), records)
	require.ErrorIs(t, err, ErrConflict)
	_, err = InspectRecoveryStartup(t.Context(), f.namespaced)
	require.ErrorIs(t, err, ErrImportRestricted)

	result, err := UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
	require.NoError(t, err)
	require.Equal(t, UpgradeNamespaceInstallResult{Written: 2, Present: 1, Expired: 1}, result)
	f.requireInstalled(t, records)
	_, err = InspectRecoveryStartup(t.Context(), f.namespaced)
	require.NoError(t, err)
}

func TestUpgradeNamespaceInstallRefusesDifferentValue(t *testing.T) {
	t.Run("under the barrier", func(t *testing.T) {
		f := newUpgradeNamespaceFixture(t)
		records := f.records()
		claim := []byte("upgrade:differs:" + rand.Text())
		f.partialInstall(t, claim, TransferRecord{Key: records[1].Key, Value: []byte("other")})
		size := f.dbsize(t)

		_, err := UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
		require.ErrorIs(t, err, ErrUpgradeRecordChanged)
		require.ErrorContains(t, err, records[1].Key)
		require.Equal(t, size, f.dbsize(t))
		_, err = f.namespaced.Get(t.Context(), records[0].Key)
		require.ErrorIs(t, err, ErrNotFound)
		_, err = InspectRecoveryStartup(t.Context(), f.namespaced)
		require.ErrorIs(t, err, ErrImportRestricted)
	})
	t.Run("after a complete install", func(t *testing.T) {
		f := newUpgradeNamespaceFixture(t)
		records := f.records()
		claim := []byte("upgrade:changed:" + rand.Text())
		_, err := UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
		require.NoError(t, err)
		require.NoError(t, f.namespaced.Set(t.Context(), records[0].Key, []byte("changed")))

		_, err = UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
		require.ErrorIs(t, err, ErrUpgradeRecordChanged)
		require.ErrorContains(t, err, records[0].Key)
		barrier, err := f.namespaced.Exists(t.Context(), TransferBarrierKey)
		require.NoError(t, err)
		require.False(t, barrier)
	})
	t.Run("an expiry change", func(t *testing.T) {
		f := newUpgradeNamespaceFixture(t)
		records := f.records()
		claim := []byte("upgrade:expiry:" + rand.Text())
		_, err := UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
		require.NoError(t, err)
		records[2].ExpiresAtMillis += 60_000
		_, err = UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
		require.ErrorIs(t, err, ErrUpgradeRecordChanged)
		require.ErrorContains(t, err, records[2].Key)
	})
	t.Run("an unrelated namespaced key without the barrier", func(t *testing.T) {
		f := newUpgradeNamespaceFixture(t)
		require.NoError(t, f.namespaced.Set(t.Context(), "foreign:v1:key", []byte("x")))
		_, err := UpgradeNamespaceInstall(t.Context(), f.config, []byte("upgrade:foreign"), f.records())
		require.ErrorIs(t, err, ErrDatabaseNotEmpty)
		barrier, err := f.namespaced.Exists(t.Context(), TransferBarrierKey)
		require.NoError(t, err)
		require.False(t, barrier)
	})
}

func TestUpgradeNamespaceInstallRefusesInvalidInput(t *testing.T) {
	config := ValkeyConfig{URL: "redis://127.0.0.1:1", DeploymentID: "upgrade"}
	record := TransferRecord{Key: "account:v1:alpha", Value: []byte("x")}
	for name, test := range map[string]struct {
		claim   []byte
		records []TransferRecord
	}{
		"empty claim":     {nil, []TransferRecord{record}},
		"duplicate key":   {[]byte("claim"), []TransferRecord{record, record}},
		"barrier key":     {[]byte("claim"), []TransferRecord{{Key: TransferBarrierKey, Value: []byte("x")}}},
		"activation root": {[]byte("claim"), []TransferRecord{{Key: transferActivationCurrent, Value: []byte("x")}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := UpgradeNamespaceInstall(t.Context(), config, test.claim, test.records)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "connection")
		})
	}
	_, err := UpgradeNamespaceInstall(t.Context(), ValkeyConfig{URL: "redis://127.0.0.1:1", DeploymentID: "upgrade", ClusterMode: true}, []byte("claim"), []TransferRecord{record})
	require.ErrorContains(t, err, "standalone")
}

func TestUpgradeNamespaceRollbackRestoresSourceCount(t *testing.T) {
	t.Run("after a complete install", func(t *testing.T) {
		f := newUpgradeNamespaceFixture(t)
		records := f.records()
		claim := []byte("upgrade:rollback:" + rand.Text())
		_, err := UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
		require.NoError(t, err)

		keys := make([]string, 0, len(records))
		for _, record := range records {
			keys = append(keys, record.Key)
		}
		deleted, err := UpgradeNamespaceRollback(t.Context(), f.config, claim, keys)
		require.NoError(t, err)
		require.Equal(t, 3, deleted)
		require.EqualValues(t, len(f.source), f.dbsize(t))
		f.requireSourceUnchanged(t)

		// A repeated rollback finds nothing to delete.
		deleted, err = UpgradeNamespaceRollback(t.Context(), f.config, claim, keys)
		require.NoError(t, err)
		require.Zero(t, deleted)
		require.EqualValues(t, len(f.source), f.dbsize(t))
	})
	t.Run("after a partial install", func(t *testing.T) {
		f := newUpgradeNamespaceFixture(t)
		records := f.records()
		claim := []byte("upgrade:rollback-partial:" + rand.Text())
		f.partialInstall(t, claim, records[0])
		require.EqualValues(t, len(f.source)+2, f.dbsize(t))

		keys := make([]string, 0, len(records))
		for _, record := range records {
			keys = append(keys, record.Key)
		}
		deleted, err := UpgradeNamespaceRollback(t.Context(), f.config, claim, keys)
		require.NoError(t, err)
		require.Equal(t, 1, deleted)
		require.EqualValues(t, len(f.source), f.dbsize(t))
		f.requireSourceUnchanged(t)
		_, err = InspectRecoveryStartup(t.Context(), f.namespaced)
		require.NoError(t, err)
	})
	t.Run("refuses another operation's barrier", func(t *testing.T) {
		f := newUpgradeNamespaceFixture(t)
		records := f.records()
		f.partialInstall(t, []byte("upgrade:owner"), records[0])
		size := f.dbsize(t)

		_, err := UpgradeNamespaceRollback(t.Context(), f.config, []byte("upgrade:intruder"), []string{records[0].Key})
		require.ErrorIs(t, err, ErrConflict)
		require.Equal(t, size, f.dbsize(t))
		value, err := f.namespaced.Get(t.Context(), records[0].Key)
		require.NoError(t, err)
		require.Equal(t, records[0].Value, value)
	})
}

func TestUpgradeNamespaceFinishDeletesCapturedSource(t *testing.T) {
	f := newUpgradeNamespaceFixture(t)
	records := f.records()
	claim := []byte("upgrade:finish:" + rand.Text())
	_, err := UpgradeNamespaceInstall(t.Context(), f.config, claim, records)
	require.NoError(t, err)

	deleted, err := UpgradeNamespaceFinish(t.Context(), f.config, f.captured())
	require.NoError(t, err)
	require.Equal(t, len(f.source), deleted)
	require.EqualValues(t, 3, f.dbsize(t))
	for _, record := range f.source {
		_, err := f.raw.Get(t.Context(), record.Key)
		require.ErrorIs(t, err, ErrNotFound)
	}
	f.requireInstalled(t, records)
	_, err = InspectRecoveryStartup(t.Context(), f.namespaced)
	require.NoError(t, err)

	// A rerun after a complete or interrupted finish deletes nothing more.
	deleted, err = UpgradeNamespaceFinish(t.Context(), f.config, f.captured())
	require.NoError(t, err)
	require.Zero(t, deleted)
	require.EqualValues(t, 3, f.dbsize(t))
}

func TestUpgradeNamespaceFinishRefusesChangedKey(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, f *upgradeNamespaceFixture){
		"changed value": func(t *testing.T, f *upgradeNamespaceFixture) {
			require.NoError(t, f.raw.Set(t.Context(), f.source[1].Key, []byte("written after capture")))
		},
		"changed type": func(t *testing.T, f *upgradeNamespaceFixture) {
			require.NoError(t, f.raw.Delete(t.Context(), f.source[1].Key))
			require.NoError(t, f.raw.client.Do(t.Context(), f.raw.client.B().Rpush().Key(f.source[1].Key).Element("x").Build()).Error())
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUpgradeNamespaceFixture(t)
			change(t, f)
			size := f.dbsize(t)

			deleted, err := UpgradeNamespaceFinish(t.Context(), f.config, f.captured())
			require.ErrorIs(t, err, ErrUpgradeRecordChanged)
			require.ErrorContains(t, err, f.source[1].Key)
			require.Zero(t, deleted)
			require.Equal(t, size, f.dbsize(t))
			for _, record := range []TransferRecord{f.source[0], f.source[2]} {
				value, err := f.raw.Get(t.Context(), record.Key)
				require.NoError(t, err)
				require.Equal(t, record.Value, value)
			}
		})
	}
}

func TestUpgradeNamespaceFinishAbortsOnConcurrentChange(t *testing.T) {
	f := newUpgradeNamespaceFixture(t)
	size := f.dbsize(t)
	opened, err := openValkey(f.config, "")
	require.NoError(t, err)
	store := opened.(*ValkeyStore)
	defer func() { require.NoError(t, store.Close()) }()

	err = store.client.Dedicated(func(client valkey.DedicatedClient) error {
		present, err := upgradeFinishCheck(t.Context(), store, client, f.captured())
		require.NoError(t, err)
		require.Len(t, present, len(f.source))
		// An unfenced writer changes one key after the check and before the delete.
		require.NoError(t, f.raw.Set(t.Context(), f.source[2].Key, []byte("late write")))
		deleted, err := upgradeFinishDelete(t.Context(), store, client, present)
		require.ErrorIs(t, err, ErrUpgradeRecordChanged)
		require.Zero(t, deleted)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, size, f.dbsize(t))
	for _, record := range f.source[:2] {
		value, err := f.raw.Get(t.Context(), record.Key)
		require.NoError(t, err)
		require.Equal(t, record.Value, value)
	}
}

func TestUpgradeNamespaceFinishRefusesInvalidInput(t *testing.T) {
	config := ValkeyConfig{URL: "redis://127.0.0.1:1", DeploymentID: "upgrade"}
	digest := UpgradeValueSHA256([]byte("x"))
	for name, captured := range map[string][]UpgradeCapturedKey{
		"namespaced key": {{Key: "{starport:v1:upgrade:}kv:account", ValueSHA256: digest}},
		"empty key":      {{ValueSHA256: digest}},
		"bad digest":     {{Key: "account:v1:alpha", ValueSHA256: "abc"}},
		"duplicate key":  {{Key: "account:v1:alpha", ValueSHA256: digest}, {Key: "account:v1:alpha", ValueSHA256: digest}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := UpgradeNamespaceFinish(t.Context(), config, captured)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "connection")
		})
	}
	_, err := UpgradeNamespaceFinish(t.Context(), ValkeyConfig{URL: "redis://127.0.0.1:1"}, []UpgradeCapturedKey{{Key: "a", ValueSHA256: digest}})
	require.ErrorContains(t, err, "deployment")
}
