package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/agentstation/starport/internal/deployment"
	"github.com/valkey-io/valkey-go"
)

// The shared-deployment upgrade converts an unprefixed Valkey database in place.
// These three operations own its namespace writes and deletes. The caller owns the
// fence, the journal, and the order of steps. Only standalone Valkey is supported.

// ErrUpgradeRecordChanged refuses an upgrade write or delete over a different value.
// The wrapping error names the key.
var ErrUpgradeRecordChanged = errors.New("upgrade record differs from the expected value")

// UpgradeNamespaceInstallResult counts what one install call did.
// A rerun after a complete install reports Written 0.
type UpgradeNamespaceInstallResult struct {
	// Written counts records that this call created.
	Written int
	// Present counts records that already had the equal value and expiry.
	Present int
	// Expired counts records that expired before they were written.
	Expired int
}

// UpgradeCapturedKey names one unprefixed source key and the digest of its captured value.
// ValueSHA256 is the lowercase hex SHA-256 of the value bytes alone.
type UpgradeCapturedKey struct {
	Key         string
	ValueSHA256 string
}

// UpgradeValueSHA256 returns the value digest that UpgradeNamespaceFinish compares.
func UpgradeValueSHA256(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

const (
	upgradeNamespaceAbsent  = 0
	upgradeNamespaceEqual   = 1
	upgradeNamespaceDiffers = 2
	upgradeNamespaceExpired = 3
	upgradeDeleteBatch      = 256
)

// UpgradeNamespaceInstall writes records into the deployment namespace of the database
// that holds the unprefixed source. It sets the namespace import barrier, writes each
// record that is absent or equal, verifies all records, then removes the barrier.
// A record with a different value refuses with the key named and writes nothing more.
// A rerun with the same claim and records resumes a partial install, and after a
// complete install it writes nothing. The caller must fence every other writer.
func UpgradeNamespaceInstall(ctx context.Context, config ValkeyConfig, claim []byte, records []TransferRecord) (_ UpgradeNamespaceInstallResult, resultErr error) {
	if ctx == nil {
		return UpgradeNamespaceInstallResult{}, ErrStorageClosed
	}
	if err := validateTransferClaim(claim); err != nil {
		return UpgradeNamespaceInstallResult{}, err
	}
	seen := make(map[string]struct{}, len(records))
	for _, record := range records {
		if err := record.Validate(); err != nil {
			return UpgradeNamespaceInstallResult{}, fmt.Errorf("upgrade record %q: %w", record.Key, err)
		}
		if _, ok := seen[record.Key]; ok {
			return UpgradeNamespaceInstallResult{}, fmt.Errorf("upgrade record %q: %w: duplicate key", record.Key, ErrInvalidMutation)
		}
		seen[record.Key] = struct{}{}
	}
	target, transfer, err := openUpgradeNamespace(ctx, config)
	if err != nil {
		return UpgradeNamespaceInstallResult{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, target.Close()) }()

	states, err := transfer.upgradeRecordStates(ctx, records)
	if err != nil {
		return UpgradeNamespaceInstallResult{}, err
	}
	barrier, err := target.Exists(ctx, TransferBarrierKey)
	if err != nil {
		return UpgradeNamespaceInstallResult{}, err
	}
	var result UpgradeNamespaceInstallResult
	for _, state := range states {
		switch state {
		case upgradeNamespaceEqual:
			result.Present++
		case upgradeNamespaceExpired:
			result.Expired++
		}
	}
	if !barrier && result.Present+result.Expired == len(records) {
		// A complete install leaves no barrier and every record in place.
		return result, nil
	}
	if err := transfer.Claim(ctx, claim); err != nil {
		return UpgradeNamespaceInstallResult{}, fmt.Errorf("upgrade namespace barrier: %w", err)
	}
	for i, record := range records {
		if states[i] != upgradeNamespaceAbsent {
			continue
		}
		if err := transfer.Import(ctx, claim, record); err != nil {
			if errors.Is(err, ErrConflict) {
				if state, stateErr := transfer.upgradeRecordState(ctx, record); stateErr == nil && state == upgradeNamespaceDiffers {
					err = ErrUpgradeRecordChanged
				}
			}
			return UpgradeNamespaceInstallResult{}, fmt.Errorf("upgrade record %q: %w", record.Key, err)
		}
		result.Written++
	}
	verified, err := transfer.upgradeRecordStates(ctx, records)
	if err != nil {
		return UpgradeNamespaceInstallResult{}, err
	}
	for i, state := range verified {
		if state == upgradeNamespaceAbsent {
			return UpgradeNamespaceInstallResult{}, fmt.Errorf("upgrade record %q: %w: absent after install", records[i].Key, ErrUpgradeRecordChanged)
		}
	}
	if err := transfer.releaseUpgradeBarrier(ctx, claim); err != nil {
		return UpgradeNamespaceInstallResult{}, fmt.Errorf("upgrade namespace barrier: %w", err)
	}
	return result, nil
}

// UpgradeNamespaceRollback deletes exactly the listed namespaced keys, then the import
// barrier when it holds this claim. A barrier with another claim refuses before any delete.
// It works after a partial or a complete install and returns how many listed keys existed.
func UpgradeNamespaceRollback(ctx context.Context, config ValkeyConfig, claim []byte, keys []string) (_ int, resultErr error) {
	if ctx == nil {
		return 0, ErrStorageClosed
	}
	if err := validateTransferClaim(claim); err != nil {
		return 0, err
	}
	for _, key := range keys {
		if err := (TransferRecord{Key: key}).Validate(); err != nil {
			return 0, fmt.Errorf("upgrade record %q: %w", key, err)
		}
	}
	target, transfer, err := openUpgradeNamespace(ctx, config)
	if err != nil {
		return 0, err
	}
	defer func() { resultErr = errors.Join(resultErr, target.Close()) }()
	barrier, ttl, err := transfer.bound.ReadWithLifetime(ctx, TransferBarrierKey, 4096)
	switch {
	case errors.Is(err, ErrNotFound):
	case err != nil:
		return 0, err
	case ttl != 0 || string(barrier) != string(claim):
		return 0, fmt.Errorf("upgrade namespace barrier: %w: another import holds it", ErrConflict)
	}
	const script = valkeyApprovedIncarnation + `
return redis.call('DEL', unpack(KEYS))`
	store := transfer.bound.store
	deleted := 0
	for start := 0; start < len(keys); start += upgradeDeleteBatch {
		batch := keys[start:min(start+upgradeDeleteBatch, len(keys))]
		physical := make([]string, len(batch))
		for i, key := range batch {
			physical[i] = store.prefix + key
		}
		count, err := store.do(ctx, store.client.B().Eval().Script(script).Numkeys(int64(len(physical))).Key(physical...).Arg(transfer.bound.identity).Build()).AsInt64()
		if err != nil {
			return deleted, transferValkeyError(err)
		}
		deleted += int(count)
	}
	const barrierScript = valkeyApprovedIncarnation + `
local barrier = redis.call('GET', KEYS[1])
if not barrier then return 1 end
if barrier ~= ARGV[2] or redis.call('PTTL', KEYS[1]) ~= -1 then return 0 end
redis.call('DEL', KEYS[1])
return 1`
	result, err := store.do(ctx, store.client.B().Eval().Script(barrierScript).Numkeys(1).Key(store.prefix+TransferBarrierKey).Arg(transfer.bound.identity, string(claim)).Build()).AsInt64()
	if err != nil {
		return deleted, transferValkeyError(err)
	}
	if result != 1 {
		return deleted, fmt.Errorf("upgrade namespace barrier: %w: another import holds it", ErrConflict)
	}
	return deleted, nil
}

// UpgradeNamespaceFinish deletes the unprefixed source keys whose value digest equals
// the capture. It reads every listed key before it deletes any. A changed key refuses,
// names the key, and deletes nothing. A key that is already absent counts as deleted,
// so a rerun is safe. WATCH makes a concurrent change abort the delete as a whole.
// It returns how many keys it deleted.
func UpgradeNamespaceFinish(ctx context.Context, config ValkeyConfig, captured []UpgradeCapturedKey) (_ int, resultErr error) {
	if ctx == nil {
		return 0, ErrStorageClosed
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := deployment.ValidateID(config.DeploymentID); err != nil {
		return 0, err
	}
	if config.ClusterMode {
		return 0, errors.New("upgrade finish requires standalone Valkey")
	}
	seen := make(map[string]struct{}, len(captured))
	for _, entry := range captured {
		if entry.Key == "" || len(entry.Key) > TransferMaxKeyBytes || strings.HasPrefix(entry.Key, "{starport:") || !transferDigest(entry.ValueSHA256) {
			return 0, fmt.Errorf("upgrade source key %q: %w", entry.Key, ErrInvalidKey)
		}
		if _, ok := seen[entry.Key]; ok {
			return 0, fmt.Errorf("upgrade source key %q: %w: duplicate key", entry.Key, ErrInvalidMutation)
		}
		seen[entry.Key] = struct{}{}
	}
	if len(captured) == 0 {
		return 0, nil
	}
	opened, err := openValkey(config, "")
	if err != nil {
		return 0, err
	}
	store := opened.(*ValkeyStore)
	defer func() { resultErr = errors.Join(resultErr, store.Close()) }()
	deleted := 0
	err = store.client.Dedicated(func(client valkey.DedicatedClient) error {
		present, err := upgradeFinishCheck(ctx, store, client, captured)
		if err != nil || len(present) == 0 {
			return err
		}
		deleted, err = upgradeFinishDelete(ctx, store, client, present)
		return err
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// upgradeFinishCheck WATCHes every captured key and returns the keys whose value
// digest still equals the capture. It leaves no WATCH after a refusal or when no key
// remains. A changed key refuses and names the key.
func upgradeFinishCheck(ctx context.Context, store *ValkeyStore, client valkey.DedicatedClient, captured []UpgradeCapturedKey) ([]string, error) {
	unwatch := func() error { return upgradeDedicatedDo(ctx, store, client, client.B().Unwatch().Build()).Error() }
	for start := 0; start < len(captured); start += upgradeDeleteBatch {
		batch := captured[start:min(start+upgradeDeleteBatch, len(captured))]
		keys := make([]string, len(batch))
		for i, entry := range batch {
			keys[i] = entry.Key
		}
		if err := upgradeDedicatedDo(ctx, store, client, client.B().Watch().Key(keys...).Build()).Error(); err != nil {
			return nil, errors.Join(err, unwatch())
		}
	}
	present := make([]string, 0, len(captured))
	for _, entry := range captured {
		state, err := upgradeSourceState(ctx, store, client, entry)
		if err != nil {
			return nil, errors.Join(err, unwatch())
		}
		if state == upgradeNamespaceEqual {
			present = append(present, entry.Key)
		}
	}
	if len(present) == 0 {
		return nil, unwatch()
	}
	return present, nil
}

// upgradeFinishDelete deletes the checked keys in one transaction. A write to any
// watched key after the check aborts the transaction, so it deletes nothing.
func upgradeFinishDelete(ctx context.Context, store *ValkeyStore, client valkey.DedicatedClient, present []string) (int, error) {
	commands := valkey.Commands{client.B().Multi().Build()}
	for start := 0; start < len(present); start += upgradeDeleteBatch {
		commands = append(commands, client.B().Del().Key(present[start:min(start+upgradeDeleteBatch, len(present))]...).Build())
	}
	commands = append(commands, client.B().Exec().Build())
	ctx, cancel := store.commandContext(ctx)
	defer cancel()
	results := client.DoMulti(ctx, commands...)
	for _, result := range results[:len(results)-1] {
		if err := result.Error(); err != nil {
			return 0, err
		}
	}
	exec, err := results[len(results)-1].ToArray()
	if valkey.IsValkeyNil(err) {
		// The server does not report which watched key changed.
		return 0, fmt.Errorf("%w: a source key changed after the check; nothing was deleted", ErrUpgradeRecordChanged)
	}
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, reply := range exec {
		count, err := reply.AsInt64()
		if err != nil {
			return 0, err
		}
		deleted += int(count)
	}
	return deleted, nil
}

func upgradeDedicatedDo(ctx context.Context, store *ValkeyStore, client valkey.DedicatedClient, command valkey.Completed) valkey.ValkeyResult {
	ctx, cancel := store.commandContext(ctx)
	defer cancel()
	return client.Do(ctx, command)
}

// upgradeSourceState returns upgradeNamespaceEqual or upgradeNamespaceAbsent.
// Any other state is an error that names the key.
func upgradeSourceState(ctx context.Context, store *ValkeyStore, client valkey.DedicatedClient, entry UpgradeCapturedKey) (int, error) {
	kind, err := upgradeDedicatedDo(ctx, store, client, client.B().Type().Key(entry.Key).Build()).ToString()
	if err != nil {
		return 0, err
	}
	switch kind {
	case "none":
		return upgradeNamespaceAbsent, nil
	case "string":
	default:
		return 0, fmt.Errorf("upgrade source key %q: %w: type %s", entry.Key, ErrUpgradeRecordChanged, kind)
	}
	size, err := upgradeDedicatedDo(ctx, store, client, client.B().Strlen().Key(entry.Key).Build()).AsInt64()
	if err != nil {
		return 0, err
	}
	if size > TransferMaxValueBytes {
		return 0, fmt.Errorf("upgrade source key %q: %w", entry.Key, ErrUpgradeRecordChanged)
	}
	value, err := upgradeDedicatedDo(ctx, store, client, client.B().Get().Key(entry.Key).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return upgradeNamespaceAbsent, nil
	}
	if err != nil {
		return 0, err
	}
	if UpgradeValueSHA256(value) != entry.ValueSHA256 {
		return 0, fmt.Errorf("upgrade source key %q: %w", entry.Key, ErrUpgradeRecordChanged)
	}
	return upgradeNamespaceEqual, nil
}

func openUpgradeNamespace(ctx context.Context, config ValkeyConfig) (KVStore, *valkeyTransfer, error) {
	if config.ClusterMode {
		return nil, nil, errors.New("upgrade install requires standalone Valkey")
	}
	target, transfer, err := OpenImportTarget(ctx, Config{Type: StorageTypeValkey, Valkey: config})
	if err != nil {
		return nil, nil, err
	}
	native, ok := transfer.(*valkeyTransfer)
	if !ok {
		return nil, nil, errors.Join(errors.New("upgrade namespace requires Valkey"), target.Close())
	}
	return target, native, nil
}

func (v *valkeyTransfer) upgradeRecordStates(ctx context.Context, records []TransferRecord) ([]int, error) {
	states := make([]int, len(records))
	for i, record := range records {
		state, err := v.upgradeRecordState(ctx, record)
		if err != nil {
			return nil, fmt.Errorf("upgrade record %q: %w", record.Key, err)
		}
		if state == upgradeNamespaceDiffers {
			return nil, fmt.Errorf("upgrade record %q: %w", record.Key, ErrUpgradeRecordChanged)
		}
		states[i] = state
	}
	return states, nil
}

// upgradeRecordState compares one namespaced record on the server and returns no value.
// It reads through the barrier, because the caller holds it during install and verify.
func (v *valkeyTransfer) upgradeRecordState(ctx context.Context, record TransferRecord) (int, error) {
	const script = valkeyApprovedIncarnation + `
local kind = redis.call('TYPE', KEYS[1])['ok']
if kind == 'none' then
 local expected = tonumber(ARGV[3])
 if expected ~= 0 then
  local now = redis.call('TIME')
  if expected <= tonumber(now[1])*1000 + math.floor(tonumber(now[2])/1000) then return 3 end
 end
 return 0
end
if kind ~= 'string' then return 2 end
local expires = redis.call('PEXPIRETIME', KEYS[1])
if expires == -1 then expires = 0 end
if expires ~= tonumber(ARGV[3]) or redis.call('GET', KEYS[1]) ~= ARGV[2] then return 2 end
return 1`
	store := v.bound.store
	state, err := store.do(ctx, store.client.B().Eval().Script(script).Numkeys(1).Key(store.prefix+record.Key).
		Arg(v.bound.identity, string(record.Value), strconv.FormatInt(record.ExpiresAtMillis, 10)).Build()).AsInt64()
	if err != nil {
		return 0, transferValkeyError(err)
	}
	return int(state), nil
}

// releaseUpgradeBarrier removes this claim's barrier without activation records.
// InspectRecoveryStartup then takes its unactivated branch.
func (v *valkeyTransfer) releaseUpgradeBarrier(ctx context.Context, claim []byte) error {
	const script = valkeyApprovedIncarnation + `
if redis.call('GET', KEYS[1]) ~= ARGV[2] or redis.call('PTTL', KEYS[1]) ~= -1 or redis.call('EXISTS', KEYS[2], KEYS[3]) ~= 0 then return 0 end
redis.call('DEL', KEYS[1])
return 1`
	store := v.bound.store
	result, err := store.do(ctx, store.client.B().Eval().Script(script).Numkeys(3).
		Key(store.prefix+TransferBarrierKey, store.prefix+transferActivationCurrent, store.prefix+transferReconciliationCurrent).
		Arg(v.bound.identity, string(claim)).Build()).AsInt64()
	if err != nil {
		return transferValkeyError(err)
	}
	if result != 1 {
		return ErrConflict
	}
	return nil
}
