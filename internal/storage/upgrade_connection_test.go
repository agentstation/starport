package storage

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/valkey-io/valkey-go"
)

// upgradeValkeyDatabase is a logical database that no other test selects.
// The connection count and the keyspace comparison need a database that only
// this test uses.
const upgradeValkeyDatabase = "/11"

// upgradeValkeyRecords is more than one SCAN page (COUNT 256).
const upgradeValkeyRecords = 300

type upgradeValkeyFixture struct {
	raw     *ValkeyStore
	config  ValkeyConfig
	records []TransferRecord
}

func newUpgradeValkeyFixture(t *testing.T, timeout time.Duration) *upgradeValkeyFixture {
	t.Helper()
	endpoint := os.Getenv("TEST_VALKEY_URL")
	if endpoint == "" {
		t.Skip("UNVERIFIED: TEST_VALKEY_URL is required")
	}
	u, err := url.Parse(endpoint)
	require.NoError(t, err)
	u.Path = upgradeValkeyDatabase
	config := ValkeyConfig{URL: u.String(), DeploymentID: "upgrade-connection-" + rand.Text(), AllowInsecure: true,
		DialTimeout: timeout, ReadTimeout: timeout, WriteTimeout: timeout}
	raw, err := openUnscopedValkeyForTest(config)
	require.NoError(t, err)
	f := &upgradeValkeyFixture{raw: raw.(*ValkeyStore), config: config}
	t.Cleanup(func() { require.NoError(t, f.raw.Close()) })
	size, err := f.raw.client.Do(t.Context(), f.raw.client.B().Dbsize().Build()).AsInt64()
	require.NoError(t, err)
	// Check emptiness before the flush cleanup exists, so a failure never flushes keys this test does not own.
	require.Zero(t, size, "database %s must be empty and used only by this test", upgradeValkeyDatabase)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, f.raw.client.Do(ctx, f.raw.client.B().Flushdb().Build()).Error())
	})

	// A v1.2.1 source writes unprefixed keys: plain, binary, and expiring values.
	ctx := t.Context()
	for i := range upgradeValkeyRecords {
		key := fmt.Sprintf("account:v1:%03d", i)
		require.NoError(t, f.raw.Set(ctx, key, []byte(`{"id":"`+key+`"}`)))
	}
	require.NoError(t, f.raw.Set(ctx, "apikey:v1:binary", []byte{0, 1, 255, 42}))
	require.NoError(t, f.raw.SetWithTTL(ctx, "usage:v1:window", []byte("7"), time.Hour))
	keys, err := f.raw.client.Do(ctx, f.raw.client.B().Keys().Pattern("*").Build()).AsStrSlice()
	require.NoError(t, err)
	for _, key := range keys {
		value, err := f.raw.Get(ctx, key)
		require.NoError(t, err)
		f.records = append(f.records, TransferRecord{Key: key, Value: value, ExpiresAtMillis: transferTestExpiry(t, f.raw, key)})
	}
	slices.SortFunc(f.records, compareTransferRecordKeys)
	require.Len(t, f.records, upgradeValkeyRecords+2)
	return f
}

func compareTransferRecordKeys(a, b TransferRecord) int { return cmp.Compare(a.Key, b.Key) }

// sortedRecordSet sorts records by key and removes repeated identical records.
// SCAN can return a key twice. A repeated key with a different value stays and
// fails the comparison.
func sortedRecordSet(records []TransferRecord) []TransferRecord {
	slices.SortFunc(records, compareTransferRecordKeys)
	return slices.CompactFunc(records, func(a, b TransferRecord) bool {
		return a.Key == b.Key && bytes.Equal(a.Value, b.Value) && a.ExpiresAtMillis == b.ExpiresAtMillis
	})
}

// upgradeClientIDs reads CLIENT LIST on the observer connection, which is not
// the upgrade connection, and returns the IDs of the upgrade-named clients.
func (f *upgradeValkeyFixture) upgradeClientIDs(t *testing.T) []string {
	t.Helper()
	list, err := f.raw.client.Do(context.Background(), f.raw.client.B().ClientList().Build()).ToString()
	require.NoError(t, err)
	list, _ = strings.CutPrefix(list, "txt:")
	var ids []string
	for line := range strings.Lines(list) {
		client := valkeyClientFields(line)
		if client["name"] == upgradeValkeyClientName {
			ids = append(ids, client["id"])
		}
	}
	return ids
}

func valkeyClientFields(line string) map[string]string {
	fields := map[string]string{}
	for field := range strings.FieldsSeq(line) {
		if name, value, ok := strings.Cut(field, "="); ok {
			fields[name] = value
		}
	}
	return fields
}

// checkUpgradeClientView proves that the tool sees exactly its own entry, that
// the observer sees exactly one upgrade connection, and that both are the same.
func checkUpgradeClientView(t *testing.T, f *upgradeValkeyFixture, conn *UpgradeValkey) string {
	t.Helper()
	self, clients, err := conn.ClientView(t.Context())
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(self, "id="), "CLIENT INFO keeps a verbatim prefix: %q", self)
	require.True(t, strings.HasPrefix(clients, "id="), "CLIENT LIST keeps a verbatim prefix: %q", clients)
	selfFields := valkeyClientFields(self)
	require.Equal(t, upgradeValkeyClientName, selfFields["name"])
	require.Equal(t, strings.TrimPrefix(upgradeValkeyDatabase, "/"), selfFields["db"])
	var named []string
	for line := range strings.Lines(clients) {
		if client := valkeyClientFields(line); client["name"] == upgradeValkeyClientName {
			named = append(named, client["id"])
		}
	}
	require.Equal(t, []string{selfFields["id"]}, named, "the tool's CLIENT LIST must hold exactly its own connection")
	require.Equal(t, []string{selfFields["id"]}, f.upgradeClientIDs(t), "the observer must see exactly the tool's connection")
	return selfFields["id"]
}

func TestUpgradeValkeyReadsTheKeyspaceOnOneNamedConnection(t *testing.T) {
	f := newUpgradeValkeyFixture(t, 0)
	conn, err := OpenUpgradeValkey(t.Context(), f.config)
	require.NoError(t, err)
	closed := false
	t.Cleanup(func() {
		if !closed {
			require.NoError(t, conn.Close())
		}
	})
	_, writes := any(conn).(KVStore)
	require.False(t, writes)
	_, imports := any(conn).(RecordTransfer)
	require.False(t, imports)

	id := checkUpgradeClientView(t, f, conn)
	var records []TransferRecord
	require.NoError(t, conn.Enumerate(t.Context(), func(record TransferRecord) error {
		// Check at the start, the middle, and the end of the full read, after
		// the scan has crossed a page boundary.
		if n := len(records); n == 0 || n == upgradeValkeyRecords/2 || n == upgradeValkeyRecords+1 {
			require.Equal(t, id, checkUpgradeClientView(t, f, conn))
		}
		records = append(records, record)
		return nil
	}))
	require.Equal(t, id, checkUpgradeClientView(t, f, conn))
	records = sortedRecordSet(records)
	require.Equal(t, f.records, records)

	// The upgrade source returns the same records as the backup capture source.
	source, err := OpenUnprefixedValkeySnapshotSource(t.Context(), f.config)
	require.NoError(t, err)
	var captured []TransferRecord
	require.NoError(t, source.Enumerate(t.Context(), func(record TransferRecord) error {
		captured = append(captured, record)
		return nil
	}))
	require.NoError(t, source.Close())
	require.Equal(t, sortedRecordSet(captured), records)

	require.NoError(t, conn.Close())
	closed = true
	require.Eventually(t, func() bool { return len(f.upgradeClientIDs(t)) == 0 }, 5*time.Second, 20*time.Millisecond,
		"closing must release the upgrade connection")
	_, _, err = conn.ClientView(t.Context())
	require.Error(t, err)
}

func TestUpgradeValkeyNeverOpensASecondConnection(t *testing.T) {
	f := newUpgradeValkeyFixture(t, 300*time.Millisecond)
	conn, err := OpenUpgradeValkey(t.Context(), f.config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	id := checkUpgradeClientView(t, f, conn)

	// A blocking command needs a pooled connection. The dial bound refuses it
	// instead of opening a second client that the fence would count.
	err = conn.store.client.Do(t.Context(), conn.store.client.B().Blpop().Key("upgrade:absent").Timeout(0.05).Build()).Error()
	require.Error(t, err)
	require.False(t, valkey.IsValkeyNil(err), "a second connection served a blocking command")
	require.Equal(t, id, checkUpgradeClientView(t, f, conn))
}

func TestUpgradeValkeyRefusesUnsafeSettingsAsTheGateway(t *testing.T) {
	for _, c := range []ValkeyConfig{
		{URL: "valkey://operator:private-value@remote.example"},
		{URL: "valkeys://operator:private-value@remote.example?skip_verify=true"},
		{URL: "valkeys://operator:private-value@remote.example#fragment"},
		{URL: "valkeys://operator:private-value@remote.example/-1"},
		{URL: "valkey://localhost", CAFile: "private-value"},
		{URL: "valkey://localhost", ClusterMode: true},
		{URL: "valkey://localhost/1", DB: 2},
		{URL: "valkey://localhost", DialTimeout: -time.Second},
		{URL: "valkeys://uri-user:uri-private-value@remote.example/2", Password: "field-private-value"},
		{URL: "valkey://localhost", MaxConnections: 1},
	} {
		t.Run(c.URL, func(t *testing.T) {
			// A valid deployment ID proves that the connection check refuses.
			c.DeploymentID = "upgrade-connection"
			gateway, err := OpenValkey(c)
			require.Error(t, err)
			require.Nil(t, gateway)
			conn, err := OpenUpgradeValkey(t.Context(), c)
			require.Nil(t, conn)
			require.EqualError(t, err, c.ValidateConnection().Error())
			require.NotContains(t, err.Error(), "private-value")
			require.NotContains(t, err.Error(), "connection failed", "the refusal must come before a dial")
		})
	}
	conn, err := OpenUpgradeValkey(t.Context(), ValkeyConfig{URL: "redis://127.0.0.1:1", AllowInsecure: true})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "connection failed")
	require.Nil(t, conn)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	conn, err = OpenUpgradeValkey(ctx, ValkeyConfig{})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, conn)
}

func TestUpgradeValkeyOptionsHoldOneNamedConnection(t *testing.T) {
	c := ValkeyConfig{URL: "valkey://localhost", DeploymentID: "upgrade-connection", MaxConnections: 8, MinIdleConns: 4}
	gateway, err := valkeyConnectionOptions(c)
	require.NoError(t, err)
	options, err := upgradeValkeyOptions(c)
	require.NoError(t, err)
	require.Equal(t, "starport", gateway.ClientName)
	require.Equal(t, upgradeValkeyClientName, options.ClientName)
	require.Equal(t, -1, options.PipelineMultiplex)
	require.Equal(t, 1, options.BlockingPoolSize)
	require.Zero(t, options.BlockingPoolMinSize)
	require.False(t, options.DisableAutoPipelining, "pooled commands would need a second connection")
	// The settings that the gateway path derives stay the same.
	require.Equal(t, gateway.InitAddress, options.InitAddress)
	require.Equal(t, gateway.SelectDB, options.SelectDB)
	require.Equal(t, gateway.ConnWriteTimeout, options.ConnWriteTimeout)
	require.Equal(t, gateway.Dialer.Timeout, options.Dialer.Timeout)
	require.Equal(t, gateway.ForceSingleClient, options.ForceSingleClient)
	require.Equal(t, gateway.DisableCache, options.DisableCache)
	require.Equal(t, gateway.DisableRetry, options.DisableRetry)
}

// installUpgradeNamespace writes records into the configured deployment's
// namespace with the import target and leaves its import barrier set, as an
// install that has not yet released the barrier does.
func installUpgradeNamespace(t *testing.T, config ValkeyConfig, records []TransferRecord) {
	t.Helper()
	ctx := t.Context()
	target, transfer, err := OpenImportTarget(ctx, Config{Type: StorageTypeValkey, Valkey: config})
	require.NoError(t, err)
	defer func() { require.NoError(t, target.Close()) }()
	claim := []byte("upgrade-proof-" + config.DeploymentID)
	require.NoError(t, transfer.Claim(ctx, claim))
	for _, record := range records {
		require.NoError(t, transfer.Import(ctx, claim, record))
	}
	barrier, err := target.Exists(ctx, TransferBarrierKey)
	require.NoError(t, err)
	require.True(t, barrier, "the namespace import barrier must stay set")
}

func collectUpgradeRecords(t *testing.T, enumerate func(context.Context, func(TransferRecord) error) error) []TransferRecord {
	t.Helper()
	var records []TransferRecord
	require.NoError(t, enumerate(t.Context(), func(record TransferRecord) error {
		records = append(records, record)
		return nil
	}))
	return sortedRecordSet(records)
}

func TestUpgradeValkeyProofSkipsTheInstalledNamespace(t *testing.T) {
	f := newUpgradeValkeyFixture(t, 0)
	conn, err := OpenUpgradeValkey(t.Context(), f.config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	captured := collectUpgradeRecords(t, conn.Enumerate)
	require.Equal(t, f.records, captured)
	require.Equal(t, captured, collectUpgradeRecords(t, conn.EnumerateBesideNamespace),
		"with no namespaced key, the proof enumeration returns the capture records")

	installUpgradeNamespace(t, f.config, captured)
	size, err := f.raw.client.Do(t.Context(), f.raw.client.B().Dbsize().Build()).AsInt64()
	require.NoError(t, err)
	require.Equal(t, int64(2*len(captured)+1), size, "the database holds the source, its namespaced copy, and the barrier")
	require.Error(t, conn.Enumerate(t.Context(), func(TransferRecord) error { return nil }),
		"the capture enumeration refuses a namespaced key")

	id := checkUpgradeClientView(t, f, conn)
	var records []TransferRecord
	require.NoError(t, conn.EnumerateBesideNamespace(t.Context(), func(record TransferRecord) error {
		if n := len(records); n == 0 || n == upgradeValkeyRecords/2 || n == upgradeValkeyRecords+1 {
			require.Equal(t, id, checkUpgradeClientView(t, f, conn))
		}
		records = append(records, record)
		return nil
	}))
	require.Equal(t, id, checkUpgradeClientView(t, f, conn))
	require.Equal(t, captured, sortedRecordSet(records))
}

func TestUpgradeValkeyProofRefusesAnotherDeployment(t *testing.T) {
	f := newUpgradeValkeyFixture(t, 0)
	conn, err := OpenUpgradeValkey(t.Context(), f.config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	installUpgradeNamespace(t, f.config, f.records[:2])

	// The other deployment ID extends this one, so a prefix match on the
	// encoded identity alone would skip its keys.
	other := f.config
	other.DeploymentID += "x"
	store, err := OpenValkey(other)
	require.NoError(t, err)
	require.NoError(t, store.Set(t.Context(), "account:v1:other", []byte("{}")))
	physical := store.(*ValkeyStore).prefix + "account:v1:other"
	require.NoError(t, store.Close())

	err = conn.EnumerateBesideNamespace(t.Context(), func(TransferRecord) error { return nil })
	require.Error(t, err)
	require.Contains(t, err.Error(), fmt.Sprintf("%q", physical))
}

func TestUpgradeValkeyProofSeesAChangedSourceKey(t *testing.T) {
	f := newUpgradeValkeyFixture(t, 0)
	conn, err := OpenUpgradeValkey(t.Context(), f.config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	captured := collectUpgradeRecords(t, conn.Enumerate)
	installUpgradeNamespace(t, f.config, captured)

	const changed = "account:v1:150"
	require.NoError(t, f.raw.Set(t.Context(), changed, []byte(`{"id":"changed"}`)))
	records := collectUpgradeRecords(t, conn.EnumerateBesideNamespace)
	require.NotEqual(t, captured, records)
	require.Len(t, records, len(captured))
	for i := range records {
		if records[i].Key == changed {
			require.Equal(t, []byte(`{"id":"changed"}`), records[i].Value)
			continue
		}
		require.Equal(t, captured[i], records[i])
	}
}
