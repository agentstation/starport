package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/valkey-io/valkey-go"
)

// upgradeValkeyClientName names the one Valkey connection of the upgrade tool.
// The upgrade fence identifies the tool's entry in CLIENT LIST by this name and
// by the connection ID.
const upgradeValkeyClientName = "starport-upgrade"

// UpgradeValkey is the one Valkey connection of the upgrade tool. It reads the
// client lists of the upgrade fence and the unprefixed keyspace of its
// database on that same connection, so the fence sees no other client of the
// tool. It exposes no write. The caller must fence every source writer.
type UpgradeValkey struct {
	store     *ValkeyStore
	keyspace  *unprefixedSnapshotSource
	namespace string
}

// OpenUpgradeValkey opens the upgrade tool's connection to a v1.2 source
// database. It applies the gateway's connection checks, TLS, and credentials,
// and refuses the same unsafe settings. It refuses a database that holds an
// unprefixed import barrier, as the unprefixed capture does.
func OpenUpgradeValkey(ctx context.Context, config ValkeyConfig) (*UpgradeValkey, error) {
	if err := checkUnprefixedSelection(ctx, config); err != nil {
		return nil, err
	}
	namespace, err := valkeyNamespace(config.DeploymentID)
	if err != nil {
		return nil, err
	}
	options, err := upgradeValkeyOptions(config)
	if err != nil {
		return nil, err
	}
	store, err := openValkeyClient(config, options, "")
	if err != nil {
		return nil, err
	}
	keyspace, err := unprefixedValkeySource(ctx, store)
	if err != nil {
		return nil, err
	}
	return &UpgradeValkey{store: store, keyspace: keyspace, namespace: namespace}, nil
}

// upgradeValkeyOptions changes the gateway options to one named connection.
// Every command of the tool is a pipelined command on that connection. A
// command that needs a pooled connection waits for the one dial slot and
// fails instead of opening a second client.
func upgradeValkeyOptions(config ValkeyConfig) (valkey.ClientOption, error) {
	options, err := valkeyConnectionOptions(config)
	if err != nil {
		return valkey.ClientOption{}, err
	}
	options.ClientName = upgradeValkeyClientName
	options.PipelineMultiplex = -1
	options.DisableAutoPipelining = false
	options.BlockingPoolSize = 1
	options.BlockingPoolMinSize = 0
	options.DialCtxFn = boundedValkeyDial(1)
	return options, nil
}

// ClientView returns the CLIENT INFO line and the CLIENT LIST reply, both read
// on the tool's connection, without the RESP3 verbatim format prefix.
func (u *UpgradeValkey) ClientView(ctx context.Context) (self, clients string, err error) {
	if self, err = u.clientText(ctx, u.store.client.B().ClientInfo().Build()); err != nil {
		return "", "", err
	}
	if clients, err = u.clientText(ctx, u.store.client.B().ClientList().Build()); err != nil {
		return "", "", err
	}
	return self, clients, nil
}

func (u *UpgradeValkey) clientText(ctx context.Context, command valkey.Completed) (string, error) {
	text, err := u.store.do(ctx, command).ToString()
	if err != nil {
		// A server reply, such as an ACL refusal, holds no endpoint or credential.
		if _, reply := errors.AsType[*valkey.ValkeyError](err); reply {
			return "", fmt.Errorf("durable KV client view: %w", err)
		}
		return "", valkeyConnectionError(err)
	}
	text, _ = strings.CutPrefix(text, "txt:")
	return text, nil
}

// Enumerate reads the unprefixed keyspace of the database on the tool's
// connection. It refuses a key in a deployment namespace and an import barrier.
func (u *UpgradeValkey) Enumerate(ctx context.Context, yield func(TransferRecord) error) error {
	return u.keyspace.Enumerate(ctx, yield)
}

// EnumerateBesideNamespace reads the unprefixed keyspace of the database on
// the tool's connection while the database also holds the configured
// deployment's namespace. The upgrade's proof step uses it after the install,
// to compare the source digest with the digest that the fence took. It skips
// every key in that deployment's namespace, which holds its import barrier.
// It refuses a key in any other deployment namespace and names the key. When
// the database holds no namespaced key, it yields the records of Enumerate.
// It reads the value of a skipped key before it skips the key.
func (u *UpgradeValkey) EnumerateBesideNamespace(ctx context.Context, yield func(TransferRecord) error) error {
	if yield == nil {
		return ErrInvalidMutation
	}
	return u.keyspace.SnapshotSource.Enumerate(ctx, func(record TransferRecord) error {
		if strings.HasPrefix(record.Key, u.namespace) {
			return nil
		}
		if strings.HasPrefix(record.Key, "{starport:") {
			return fmt.Errorf("upgrade source key %q: the database holds another deployment namespace", record.Key)
		}
		return yield(record)
	})
}

// Close releases the connection.
func (u *UpgradeValkey) Close() error { return u.keyspace.Close() }
