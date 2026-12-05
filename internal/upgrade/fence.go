package upgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/agentstation/starport/internal/storage"
)

// ErrFenceOpen refuses an upgrade while another client can write the stores.
var ErrFenceOpen = errors.New("upgrade fence is open")

// ValkeyConnection is one Valkey connection of the upgrade tool.
// ClientView returns the CLIENT INFO line of that connection and the CLIENT
// LIST reply, both read on that same connection, as plain text without a
// RESP3 verbatim format prefix. The fence identifies the tool's entry by its
// connection ID, so every other connection refuses, including other pooled
// connections of the tool. The keyspace source must read through this same
// connection.
type ValkeyConnection interface {
	ClientView(context.Context) (self, clients string, err error)
}

// SQLSession is one PostgreSQL session of the upgrade tool, such as *sql.Conn.
// The fence counts every other client session on the database, including
// other pooled sessions of the tool itself.
type SQLSession interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Fence holds the inputs of the fence check.
type Fence struct {
	// OperatorEvidence is the operator's statement of how the writers are stopped.
	OperatorEvidence string
	Valkey           ValkeyConnection
	SQL              SQLSession
	// Keyspace enumerates the unprefixed Valkey keyspace.
	Keyspace storage.RecordSource
}

// FenceResult is the evidence of a closed fence.
type FenceResult struct {
	OperatorEvidence string
	ValkeyDatabase   int
	SQLDatabase      string
	KeyspaceDigest   string
	KeyspaceRecords  int
}

// Record returns the result as step evidence.
func (r FenceResult) Record() map[string]string {
	return map[string]string{
		"operator_evidence": r.OperatorEvidence,
		"valkey_database":   strconv.Itoa(r.ValkeyDatabase),
		"sql_database":      r.SQLDatabase,
		"keyspace_digest":   r.KeyspaceDigest,
		"keyspace_records":  strconv.Itoa(r.KeyspaceRecords),
	}
}

const maxOperatorEvidenceBytes = 2048

// CheckFence refuses when another client is connected to the Valkey database
// or another client session is open on the PostgreSQL database. It then
// digests the keyspace and checks both stores again, so a client that connects
// during the digest also refuses.
func CheckFence(ctx context.Context, fence Fence) (FenceResult, error) {
	evidence := fence.OperatorEvidence
	if strings.TrimSpace(evidence) == "" || len(evidence) > maxOperatorEvidenceBytes || strings.ContainsFunc(evidence, unicode.IsControl) {
		return FenceResult{}, fmt.Errorf("upgrade fence requires operator evidence of 1–%d bytes without control characters", maxOperatorEvidenceBytes)
	}
	if fence.Valkey == nil || fence.SQL == nil || fence.Keyspace == nil {
		return FenceResult{}, errors.New("upgrade fence requires a Valkey connection, a PostgreSQL session, and a keyspace source")
	}
	result := FenceResult{OperatorEvidence: evidence}
	check := func() error {
		database, err := checkValkeyClients(ctx, fence.Valkey)
		if err != nil {
			return err
		}
		name, err := checkSQLSessions(ctx, fence.SQL)
		if err != nil {
			return err
		}
		result.ValkeyDatabase, result.SQLDatabase = database, name
		return nil
	}
	if err := check(); err != nil {
		return FenceResult{}, err
	}
	before := result
	digest, records, err := DigestKeyspace(ctx, fence.Keyspace)
	if err != nil {
		return FenceResult{}, err
	}
	if err := check(); err != nil {
		return FenceResult{}, err
	}
	if result != before {
		return FenceResult{}, fmt.Errorf("%w: the fence connections changed database during the check", ErrFenceOpen)
	}
	result.KeyspaceDigest, result.KeyspaceRecords = digest, records
	return result, nil
}

type valkeyClient map[string]string

func parseValkeyClient(line string) valkeyClient {
	client := valkeyClient{}
	for field := range strings.FieldsSeq(line) {
		name, value, ok := strings.Cut(field, "=")
		if ok {
			client[name] = value
		}
	}
	return client
}

// checkValkeyClients returns the database index of the tool's connection. It
// identifies the tool's own entry by connection ID only. Another client with
// the same name refuses.
func checkValkeyClients(ctx context.Context, connection ValkeyConnection) (int, error) {
	selfLine, list, err := connection.ClientView(ctx)
	if err != nil {
		return 0, fmt.Errorf("read Valkey clients: %w", err)
	}
	self := parseValkeyClient(selfLine)
	if self["id"] == "" || self["db"] == "" {
		return 0, fmt.Errorf("the Valkey CLIENT INFO reply has no id or db: %q", selfLine)
	}
	if self["name"] != ClientName {
		return 0, fmt.Errorf("upgrade fence requires the Valkey client name %q, got %q", ClientName, self["name"])
	}
	database, err := strconv.Atoi(self["db"])
	if err != nil {
		return 0, fmt.Errorf("the Valkey CLIENT INFO reply has an invalid db %q", self["db"])
	}
	var others []string
	found := false
	for line := range strings.Lines(list) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		client := parseValkeyClient(line)
		if client["id"] == self["id"] {
			found = true
			continue
		}
		if client["db"] == self["db"] {
			others = append(others, fmt.Sprintf("id=%s name=%q addr=%s", client["id"], client["name"], client["addr"]))
		}
	}
	if !found {
		return 0, fmt.Errorf("the Valkey CLIENT LIST reply does not include the fence connection %s", self["id"])
	}
	if len(others) != 0 {
		return 0, fmt.Errorf("%w: %d other Valkey clients on database %d: %s", ErrFenceOpen, len(others), database, strings.Join(others, "; "))
	}
	return database, nil
}

// sqlSessionQuery counts the other sessions on the tool's database. A role
// without pg_read_all_stats reads a NULL backend_type and application_name
// for a session of another role, so a NULL backend_type counts as a client.
// A background worker of another role on the database then refuses too,
// which keeps the fence closed in the safe direction.
const sqlSessionQuery = `SELECT current_database(), current_setting('application_name'),
	count(other.pid), coalesce(string_agg(other.pid::text || ' ' || quote_nullable(other.application_name), ', ' ORDER BY other.pid), '')
FROM (SELECT 1) AS self
LEFT JOIN pg_stat_activity AS other
	ON other.datname = current_database() AND other.pid <> pg_backend_pid()
	AND (other.backend_type IS NULL OR other.backend_type = 'client backend')`

// checkSQLSessions returns the database name of the tool's session.
func checkSQLSessions(ctx context.Context, session SQLSession) (string, error) {
	var database, application, sessions string
	var count int
	if err := session.QueryRowContext(ctx, sqlSessionQuery).Scan(&database, &application, &count, &sessions); err != nil {
		return "", fmt.Errorf("read PostgreSQL sessions: %w", err)
	}
	if application != ClientName {
		return "", fmt.Errorf("upgrade fence requires the PostgreSQL application name %q, got %q", ClientName, application)
	}
	if count != 0 {
		return "", fmt.Errorf("%w: %d other PostgreSQL sessions on database %q: %s", ErrFenceOpen, count, database, sessions)
	}
	return database, nil
}

// DigestKeyspace returns the SHA-256 digest of a record set and its record
// count. The digest does not depend on enumeration order. A repeated identical
// record counts once. A key repeated with a different value or expiry fails.
func DigestKeyspace(ctx context.Context, source storage.RecordSource) (string, int, error) {
	records := make(map[string][sha256.Size]byte)
	err := source.Enumerate(ctx, func(record storage.TransferRecord) error {
		sum := recordDigest(record)
		if previous, ok := records[record.Key]; ok {
			if previous != sum {
				return fmt.Errorf("keyspace enumeration returned two values for key %q", record.Key)
			}
			return nil
		}
		records[record.Key] = sum
		return nil
	})
	if err != nil {
		return "", 0, fmt.Errorf("digest keyspace: %w", err)
	}
	digest := sha256.New()
	for _, key := range slices.Sorted(maps.Keys(records)) {
		sum := records[key]
		writeField(digest, []byte(key))
		digest.Write(sum[:])
	}
	return hex.EncodeToString(digest.Sum(nil)), len(records), nil
}

func recordDigest(record storage.TransferRecord) [sha256.Size]byte {
	var buffer bytes.Buffer
	writeField(&buffer, []byte(record.Key))
	writeField(&buffer, record.Value)
	_ = binary.Write(&buffer, binary.BigEndian, record.ExpiresAtMillis)
	return sha256.Sum256(buffer.Bytes())
}

func writeField(writer io.Writer, field []byte) {
	_, _ = writer.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
	_, _ = writer.Write(field)
}
