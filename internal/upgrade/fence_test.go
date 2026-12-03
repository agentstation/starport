package upgrade

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/valkey-io/valkey-go"

	"github.com/agentstation/starport/internal/storage"
)

// The fence tests use a Valkey database index that no other test in this
// package uses. They do not run in parallel, because each one counts clients.
const (
	fenceDatabase = 5
	otherDatabase = 6
	fenceEvidence = "gateway replicas scaled to zero; store credentials rotated"
)

func fenceServices(t *testing.T) (string, string) {
	t.Helper()
	valkeyURL, postgresURL := os.Getenv("TEST_VALKEY_URL"), os.Getenv("TEST_POSTGRES_URL")
	if valkeyURL == "" || postgresURL == "" {
		t.Skip("UNVERIFIED: TEST_VALKEY_URL and TEST_POSTGRES_URL are required for the fence check")
	}
	return valkeyURL, postgresURL
}

// valkeyFence reads the client lists and the keyspace on one connection.
type valkeyFence struct{ client valkey.Client }

func openValkey(t *testing.T, address, name string, database int) valkey.Client {
	t.Helper()
	options, err := valkey.ParseURL(address)
	if err != nil {
		t.Fatal(err)
	}
	options.SelectDB = database
	options.ClientName = name
	options.PipelineMultiplex = -1
	options.DisableCache = true
	client, err := valkey.NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func (v valkeyFence) ClientView(ctx context.Context) (string, string, error) {
	replies := v.client.DoMulti(ctx, v.client.B().ClientInfo().Build(), v.client.B().ClientList().Build())
	self, err := replies[0].ToString()
	if err != nil {
		return "", "", err
	}
	clients, err := replies[1].ToString()
	return verbatimText(self), verbatimText(clients), err
}

// verbatimText removes the RESP3 verbatim string format that valkey-go keeps.
func verbatimText(reply string) string {
	text, _ := strings.CutPrefix(reply, "txt:")
	return text
}

func (v valkeyFence) Enumerate(ctx context.Context, yield func(storage.TransferRecord) error) error {
	cursor := uint64(0)
	for {
		page, err := v.client.Do(ctx, v.client.B().Scan().Cursor(cursor).Count(100).Build()).AsScanEntry()
		if err != nil {
			return err
		}
		for _, key := range page.Elements {
			replies := v.client.DoMulti(ctx, v.client.B().Get().Key(key).Build(), v.client.B().Pexpiretime().Key(key).Build())
			value, err := replies[0].AsBytes()
			if err != nil {
				return err
			}
			expires, err := replies[1].AsInt64()
			if err != nil {
				return err
			}
			record := storage.TransferRecord{Key: key, Value: value}
			if expires > 0 {
				record.ExpiresAtMillis = expires
			}
			if err := yield(record); err != nil {
				return err
			}
		}
		if page.Cursor == 0 {
			return nil
		}
		cursor = page.Cursor
	}
}

// postgresDatabase creates a private database for one test and drops it after.
func postgresDatabase(t *testing.T, address string) string {
	t.Helper()
	config, err := pgx.ParseConfig(address)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = admin.Close() })
	name := "su2_fence_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := admin.ExecContext(t.Context(), "CREATE DATABASE "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP DATABASE "+quoted+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	return parsed.String()
}

func openPostgres(t *testing.T, address, application string) *sql.DB {
	t.Helper()
	config, err := pgx.ParseConfig(address)
	if err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["application_name"] = application
	db := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func pinSession(t *testing.T, db *sql.DB) *sql.Conn {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

type fenceFixture struct {
	valkeyURL   string
	postgresURL string
	fence       Fence
	keys        int
	// sqlPool holds the tool's PostgreSQL session. A test closes it to
	// replace the session.
	sqlPool *sql.DB
}

// newFenceFixture opens the tool's one Valkey connection and one PostgreSQL
// session, and writes a small unprefixed keyspace.
func newFenceFixture(t *testing.T) fenceFixture {
	t.Helper()
	valkeyURL, postgresURL := fenceServices(t)
	database := postgresDatabase(t, postgresURL)
	tool := openValkey(t, valkeyURL, ClientName, fenceDatabase)
	t.Cleanup(tool.Close)
	if err := tool.Do(t.Context(), tool.B().Flushdb().Build()).Error(); err != nil {
		t.Fatal(err)
	}
	keys := []string{"apikey:one", "account:two", "rate:three"}
	for _, key := range keys {
		if err := tool.Do(t.Context(), tool.B().Set().Key(key).Value("value-"+key).Build()).Error(); err != nil {
			t.Fatal(err)
		}
	}
	if err := tool.Do(t.Context(), tool.B().Pexpireat().Key("rate:three").MillisecondsTimestamp(time.Now().Add(time.Hour).UnixMilli()).Build()).Error(); err != nil {
		t.Fatal(err)
	}
	connection := valkeyFence{tool}
	pool := openPostgres(t, database, ClientName)
	fixture := fenceFixture{
		valkeyURL: valkeyURL, postgresURL: database, keys: len(keys), sqlPool: pool,
		fence: Fence{
			OperatorEvidence: fenceEvidence,
			Valkey:           connection,
			SQL:              pinSession(t, pool),
			Keyspace:         connection,
		},
	}
	fixture.waitClosed(t)
	return fixture
}

// waitClosed polls until the fence passes. A closed client can stay in the
// server's client list for a short time after the close returns.
func (f fenceFixture) waitClosed(t *testing.T) FenceResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for {
		result, err := CheckFence(ctx, f.fence)
		if err == nil {
			return result
		}
		if !errors.Is(err, ErrFenceOpen) {
			t.Fatalf("fence check: %v", err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("fence did not close before the deadline: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func TestFencePassesWithOnlyTheToolConnected(t *testing.T) {
	fixture := newFenceFixture(t)
	result, err := CheckFence(t.Context(), fixture.fence)
	if err != nil {
		t.Fatal(err)
	}
	digest, records, err := DigestKeyspace(t.Context(), fixture.fence.Keyspace)
	if err != nil {
		t.Fatal(err)
	}
	if result.ValkeyDatabase != fenceDatabase || result.KeyspaceRecords != fixture.keys || result.KeyspaceDigest != digest || records != fixture.keys {
		t.Fatalf("fence result = %+v, digest %s records %d", result, digest, records)
	}
	record := result.Record()
	if record["operator_evidence"] != fenceEvidence || record["valkey_database"] != strconv.Itoa(fenceDatabase) || record["sql_database"] == "" || record["keyspace_digest"] != digest {
		t.Fatalf("fence evidence = %v", record)
	}
}

// TestFenceRefusesSecondValkeyClient shows that any other client on the
// database refuses, including one with the tool's own client name.
func TestFenceRefusesSecondValkeyClient(t *testing.T) {
	fixture := newFenceFixture(t)
	for _, name := range []string{"starport", ClientName, ""} {
		t.Run("name="+name, func(t *testing.T) {
			other := openValkey(t, fixture.valkeyURL, name, fenceDatabase)
			if err := other.Do(t.Context(), other.B().Ping().Build()).Error(); err != nil {
				t.Fatal(err)
			}
			_, err := CheckFence(t.Context(), fixture.fence)
			if !errors.Is(err, ErrFenceOpen) || !strings.Contains(err.Error(), "other Valkey clients") {
				other.Close()
				t.Fatalf("fence with a second client named %q = %v, want ErrFenceOpen", name, err)
			}
			other.Close()
			fixture.waitClosed(t)
		})
	}
}

// TestFenceIgnoresClientOnOtherValkeyDatabase pins the plan's scope: the
// fence counts clients of the selected database only.
func TestFenceIgnoresClientOnOtherValkeyDatabase(t *testing.T) {
	fixture := newFenceFixture(t)
	other := openValkey(t, fixture.valkeyURL, "starport", otherDatabase)
	defer other.Close()
	if err := other.Do(t.Context(), other.B().Ping().Build()).Error(); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckFence(t.Context(), fixture.fence); err != nil {
		t.Fatalf("fence with a client on database %d = %v", otherDatabase, err)
	}
}

// TestFenceRefusesClientThatConnectsDuringDigest shows the second check.
func TestFenceRefusesClientThatConnectsDuringDigest(t *testing.T) {
	fixture := newFenceFixture(t)
	var late valkey.Client
	defer func() {
		if late != nil {
			late.Close()
		}
	}()
	fixture.fence.Keyspace = enumerateHook{fixture.fence.Keyspace, func() {
		if late == nil {
			late = openValkey(t, fixture.valkeyURL, "starport", fenceDatabase)
		}
	}}
	if _, err := CheckFence(t.Context(), fixture.fence); !errors.Is(err, ErrFenceOpen) {
		t.Fatalf("fence with a client that connected during the digest = %v, want ErrFenceOpen", err)
	}
}

type enumerateHook struct {
	storage.RecordSource
	before func()
}

func (h enumerateHook) Enumerate(ctx context.Context, yield func(storage.TransferRecord) error) error {
	h.before()
	return h.RecordSource.Enumerate(ctx, yield)
}

func TestFenceRefusesWrongValkeyClientName(t *testing.T) {
	fixture := newFenceFixture(t)
	wrong := openValkey(t, fixture.valkeyURL, "starport", fenceDatabase)
	defer wrong.Close()
	fixture.fence.Valkey = valkeyFence{wrong}
	fixture.fence.Keyspace = valkeyFence{wrong}
	_, err := CheckFence(t.Context(), fixture.fence)
	if err == nil || errors.Is(err, ErrFenceOpen) || !strings.Contains(err.Error(), "client name") {
		t.Fatalf("fence on a connection named starport = %v, want a client name refusal", err)
	}
}

func TestFenceRefusesOtherPostgresSession(t *testing.T) {
	fixture := newFenceFixture(t)
	t.Run("other application", func(t *testing.T) {
		other := openPostgres(t, fixture.postgresURL, "starport")
		conn := pinSession(t, other)
		_, err := CheckFence(t.Context(), fixture.fence)
		if !errors.Is(err, ErrFenceOpen) || !strings.Contains(err.Error(), "other PostgreSQL sessions") {
			t.Fatalf("fence with another session = %v, want ErrFenceOpen", err)
		}
		_ = conn.Close()
		_ = other.Close()
		fixture.waitClosed(t)
	})
	t.Run("second session of the tool", func(t *testing.T) {
		pool := openPostgres(t, fixture.postgresURL, ClientName)
		first, second := pinSession(t, pool), pinSession(t, pool)
		fixture.fence.SQL = first
		_, err := CheckFence(t.Context(), fixture.fence)
		if !errors.Is(err, ErrFenceOpen) {
			t.Fatalf("fence with two tool sessions = %v, want ErrFenceOpen", err)
		}
		_ = second.Close()
		_ = first.Close()
		_ = pool.Close()
	})
}

// postgresRole creates a plain role that can connect (CREATE USER) for one
// test and returns the address with that role as the user. The role has no
// pg_read_all_stats.
func postgresRole(t *testing.T, admin, address string) string {
	t.Helper()
	config, err := pgx.ParseConfig(admin)
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = db.Close() })
	name := "su2_role_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := db.ExecContext(t.Context(), "CREATE USER "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP ROLE "+quoted); err != nil {
			t.Error(err)
		}
	})
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.User(name)
	return parsed.String()
}

// TestFenceRefusesPostgresSessionOfAnotherRole runs the tool as a plain
// role. PostgreSQL then hides the backend type of another role's session,
// and the fence must still count that session.
func TestFenceRefusesPostgresSessionOfAnotherRole(t *testing.T) {
	fixture := newFenceFixture(t)
	_, admin := fenceServices(t)
	toolAddress := postgresRole(t, admin, fixture.postgresURL)
	otherAddress := postgresRole(t, admin, fixture.postgresURL)
	if err := fixture.fence.SQL.(*sql.Conn).Close(); err != nil {
		t.Fatal(err)
	}
	if err := fixture.sqlPool.Close(); err != nil {
		t.Fatal(err)
	}
	fixture.fence.SQL = pinSession(t, openPostgres(t, toolAddress, ClientName))
	fixture.waitClosed(t)

	other := openPostgres(t, otherAddress, "starport")
	conn := pinSession(t, other)
	_, err := CheckFence(t.Context(), fixture.fence)
	if !errors.Is(err, ErrFenceOpen) || !strings.Contains(err.Error(), "other PostgreSQL sessions") {
		t.Fatalf("fence with a session of another role = %v, want ErrFenceOpen", err)
	}
	_ = conn.Close()
	_ = other.Close()
	fixture.waitClosed(t)
}

func TestFenceRefusesWrongPostgresApplicationName(t *testing.T) {
	fixture := newFenceFixture(t)
	fixture.fence.SQL = pinSession(t, openPostgres(t, fixture.postgresURL, "starport"))
	// The name check runs before the session count, so the open fixture session does not matter.
	_, err := CheckFence(t.Context(), fixture.fence)
	if err == nil || !strings.Contains(err.Error(), "application name") {
		t.Fatalf("fence on a session named starport = %v, want an application name refusal", err)
	}
}

func TestFenceRequiresOperatorEvidence(t *testing.T) {
	for _, evidence := range []string{"", "   ", "line\nbreak", strings.Repeat("x", maxOperatorEvidenceBytes+1)} {
		if _, err := CheckFence(t.Context(), Fence{OperatorEvidence: evidence}); err == nil || errors.Is(err, ErrFenceOpen) {
			t.Errorf("evidence %q: %v", evidence, err)
		}
	}
	if _, err := CheckFence(t.Context(), Fence{OperatorEvidence: fenceEvidence}); err == nil {
		t.Fatal("fence without connections was accepted")
	}
}

type staticView struct{ self, clients string }

func (v staticView) ClientView(context.Context) (string, string, error) {
	return v.self, v.clients, nil
}

func TestValkeyClientViewRequiresOwnEntry(t *testing.T) {
	self := "id=7 addr=127.0.0.1:1 name=starport-upgrade db=5 cmd=client|info"
	if _, err := checkValkeyClients(t.Context(), staticView{self, "id=8 addr=127.0.0.1:2 name=starport-upgrade db=4\n"}); err == nil {
		t.Fatal("client list without the fence connection was accepted")
	}
	if _, err := checkValkeyClients(t.Context(), staticView{"name=starport-upgrade db=5", ""}); err == nil {
		t.Fatal("CLIENT INFO without an id was accepted")
	}
	database, err := checkValkeyClients(t.Context(), staticView{self, self + "\r\nid=8 addr=127.0.0.1:2 name=x db=4\r\n"})
	if err != nil || database != 5 {
		t.Fatalf("client view = %d, %v", database, err)
	}
}

type recordList []storage.TransferRecord

func (l recordList) Enumerate(_ context.Context, yield func(storage.TransferRecord) error) error {
	for _, record := range l {
		if err := yield(record); err != nil {
			return err
		}
	}
	return nil
}

func TestDigestKeyspace(t *testing.T) {
	a := storage.TransferRecord{Key: "a", Value: []byte("one")}
	b := storage.TransferRecord{Key: "b", Value: []byte("two"), ExpiresAtMillis: 1_900_000_000_000}
	digest := func(records ...storage.TransferRecord) (string, int) {
		t.Helper()
		sum, count, err := DigestKeyspace(t.Context(), recordList(records))
		if err != nil {
			t.Fatal(err)
		}
		return sum, count
	}
	first, count := digest(a, b)
	if count != 2 {
		t.Fatalf("records = %d", count)
	}
	if second, _ := digest(b, a); second != first {
		t.Fatal("enumeration order changed the digest")
	}
	if repeated, count := digest(a, b, a); repeated != first || count != 2 {
		t.Fatal("a repeated identical record changed the digest")
	}
	changedExpiry := b
	changedExpiry.ExpiresAtMillis++
	if other, _ := digest(a, changedExpiry); other == first {
		t.Fatal("an expiry change did not change the digest")
	}
	if left, _ := digest(storage.TransferRecord{Key: "ab", Value: []byte("c")}); left == func() string {
		right, _ := digest(storage.TransferRecord{Key: "a", Value: []byte("bc")})
		return right
	}() {
		t.Fatal("key and value boundaries are ambiguous")
	}
	if empty, count := digest(); empty == "" || count != 0 {
		t.Fatal("empty keyspace has no digest")
	}
	conflict := a
	conflict.Value = []byte("other")
	if _, _, err := DigestKeyspace(t.Context(), recordList{a, conflict}); err == nil {
		t.Fatal("a key with two values was accepted")
	}
}
