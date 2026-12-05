package upgrade

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
	"github.com/valkey-io/valkey-go"

	"github.com/agentstation/starport/internal/blob"
	"github.com/agentstation/starport/internal/storage"
)

// fixtureDatabase is the Valkey database index of the v1.2 path tests. The
// fence tests use databases 5 and 6. The path tests do not run in parallel,
// because the fence counts clients.
const fixtureDatabase = 9

// upgradeFixture holds a v1.2.1 deployment that the loader wrote to private
// stores: a new PostgreSQL database, Valkey database fixtureDatabase, and a
// new bucket prefix. The loader closes each of its clients before it returns.
type upgradeFixture struct {
	dir         string
	postgresURL string
	valkeyURL   string
	endpoint    string
	accessKey   string
	secretKey   string
	bucket      string
	prefix      string
	masterKey   []byte
	keys        int
	objects     map[string][]byte
}

// fixtureKV is one line of kv.jsonl.
type fixtureKV struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	PTTL  int64  `json:"pttl_ms"`
	Value []byte `json:"value"`
}

// fixtureObject is one line of objects/objects.jsonl.
type fixtureObject struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// loadUpgradeFixture loads the SU1 fixture that STARPORT_UPGRADE_FIXTURE
// names. It skips as UNVERIFIED when the fixture or a store is not configured.
func loadUpgradeFixture(t *testing.T) upgradeFixture {
	t.Helper()
	return loadUpgradeFixtureAt(t, time.Now())
}

// loadUpgradeFixtureAt loads the fixture with each expiry at base plus the
// fixture's remaining time to live. Two loads with one base hold equal
// absolute expiries, so their runs can compare.
func loadUpgradeFixtureAt(t *testing.T, base time.Time) upgradeFixture {
	t.Helper()
	names := []string{"STARPORT_UPGRADE_FIXTURE", "TEST_POSTGRES_URL", "TEST_VALKEY_URL", "TEST_BLOB_S3_ENDPOINT", "MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD"}
	values := map[string]string{}
	for _, name := range names {
		values[name] = os.Getenv(name)
		if values[name] == "" {
			t.Skipf("UNVERIFIED: the v1.2 path tests require %s", strings.Join(names, ", "))
		}
	}
	f := upgradeFixture{
		dir:       values["STARPORT_UPGRADE_FIXTURE"],
		valkeyURL: values["TEST_VALKEY_URL"],
		endpoint:  values["TEST_BLOB_S3_ENDPOINT"],
		accessKey: values["MINIO_ROOT_USER"],
		secretKey: values["MINIO_ROOT_PASSWORD"],
		bucket:    "su5-" + strings.ToLower(rand.Text())[:12],
		prefix:    "fixture",
	}
	f.masterKey = fixtureMasterKey(t, f.dir)
	f.postgresURL = postgresDatabase(t, values["TEST_POSTGRES_URL"])
	loadFixtureSQL(t, f.postgresURL, filepath.Join(f.dir, "sql", "dump.sql"))
	f.keys = loadFixtureKV(t, f.valkeyURL, filepath.Join(f.dir, "kv.jsonl"), base)
	f.objects = loadFixtureObjects(t, f, filepath.Join(f.dir, "objects"))
	return f
}

// fixtureMasterKey reads only the master key of the fixture manifest. The
// test never copies it into the repository.
func fixtureMasterKey(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Secrets struct {
			MasterKey string `json:"master_key"`
		} `json:"test_secrets"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Secrets.MasterKey == "" {
		t.Fatal("fixture manifest has no master key")
	}
	return []byte(manifest.Secrets.MasterKey)
}

// fixtureKVRecords reads the record count of kv.jsonl that the fixture build
// wrote to the manifest. The count differs between source releases.
func fixtureKVRecords(t *testing.T, dir string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Stores struct {
			KV struct {
				Records int `json:"records"`
			} `json:"kv"`
		} `json:"stores"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Stores.KV.Records <= 0 {
		t.Fatal("fixture manifest has no stores.kv.records count; rebuild the fixture with scripts/build-upgrade-source-fixture.sh")
	}
	return manifest.Stores.KV.Records
}

// loadFixtureSQL replays a plain pg_dump file. It skips the psql meta-commands
// and sends each COPY block through the COPY protocol.
func loadFixtureSQL(t *testing.T, address, path string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var statement strings.Builder
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if statement.Len() == 0 && (trimmed == "" || strings.HasPrefix(trimmed, "--") || strings.HasPrefix(trimmed, `\`)) {
			continue
		}
		if statement.Len() == 0 && strings.HasPrefix(trimmed, "COPY ") && strings.HasSuffix(trimmed, "FROM stdin;") {
			var rows bytes.Buffer
			for i++; i < len(lines) && lines[i] != `\.`; i++ {
				rows.WriteString(lines[i])
				rows.WriteByte('\n')
			}
			command := strings.TrimSuffix(trimmed, ";")
			if _, err := conn.PgConn().CopyFrom(ctx, &rows, command); err != nil {
				t.Fatalf("%s: %v", command, err)
			}
			continue
		}
		statement.WriteString(line)
		statement.WriteByte('\n')
		if strings.HasSuffix(trimmed, ";") {
			if _, err := conn.Exec(ctx, statement.String()); err != nil {
				t.Fatalf("%s: %v", statement.String(), err)
			}
			statement.Reset()
		}
	}
	if statement.Len() != 0 {
		t.Fatalf("dump ends inside a statement: %s", statement.String())
	}
}

// loadFixtureKV empties fixtureDatabase and writes each string record. A record
// with a time to live expires at base plus that time. It returns the number of
// records.
func loadFixtureKV(t *testing.T, address, path string, base time.Time) int {
	t.Helper()
	client := openValkey(t, address, "su5-fixture", fixtureDatabase)
	defer client.Close()
	ctx := t.Context()
	if err := client.Do(ctx, client.B().Flushdb().Build()).Error(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup := openValkey(t, address, "su5-fixture", fixtureDatabase)
		defer cleanup.Close()
		_ = cleanup.Do(context.Background(), cleanup.B().Flushdb().Build()).Error()
	})
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 64<<20)
	count := 0
	for scanner.Scan() {
		var record fixtureKV
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatal(err)
		}
		if record.Type != "string" {
			t.Fatalf("fixture key %q has type %q", record.Key, record.Type)
		}
		command := client.B().Set().Key(record.Key).Value(valkey.BinaryString(record.Value))
		var err error
		if record.PTTL > 0 {
			err = client.Do(ctx, command.Pxat(base.Add(time.Duration(record.PTTL)*time.Millisecond)).Build()).Error()
		} else {
			err = client.Do(ctx, command.Build()).Error()
		}
		if err != nil {
			t.Fatal(err)
		}
		count++
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return count
}

// fixtureS3 opens a raw S3 client. The test writes the flat v1.2.1 names
// through it, because the blob package writes only the portable layout.
func fixtureS3(f upgradeFixture) *s3.Client {
	return s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(f.endpoint),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(f.accessKey, f.secretKey, ""),
	})
}

// loadFixtureObjects creates the bucket and writes each object at its flat
// v1.2.1 name under the prefix.
func loadFixtureObjects(t *testing.T, f upgradeFixture, dir string) map[string][]byte {
	t.Helper()
	client := fixtureS3(f)
	if _, err := client.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: aws.String(f.bucket)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeFixtureBucket(t, client, f.bucket) })
	file, err := os.Open(filepath.Join(dir, "objects.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	objects := map[string][]byte{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var object fixtureObject
		if err := json.Unmarshal(scanner.Bytes(), &object); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "data", object.Name))
		if err != nil {
			t.Fatal(err)
		}
		if int64(len(data)) != object.Size {
			t.Fatalf("fixture object %s has %d bytes, not %d", object.Name, len(data), object.Size)
		}
		if _, err := client.PutObject(t.Context(), &s3.PutObjectInput{Bucket: aws.String(f.bucket), Key: aws.String(f.prefix + "/" + object.Name), Body: bytes.NewReader(data)}); err != nil {
			t.Fatal(err)
		}
		objects[object.Name] = data
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return objects
}

func removeFixtureBucket(t *testing.T, client *s3.Client, bucket string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	listed, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	if err != nil {
		t.Error(err)
		return
	}
	for _, object := range listed.Contents {
		if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: object.Key}); err != nil {
			t.Error(err)
		}
	}
	if _, err := client.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Error(err)
	}
}

// objectListing returns each object under the prefix with its size and
// SHA-256, keyed by the name relative to the prefix.
func (f upgradeFixture) objectListing(t *testing.T) map[string]string {
	t.Helper()
	client := fixtureS3(f)
	listing := map[string]string{}
	paginator := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{Bucket: aws.String(f.bucket), Prefix: aws.String(f.prefix + "/")})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, object := range page.Contents {
			read, err := client.GetObject(t.Context(), &s3.GetObjectInput{Bucket: aws.String(f.bucket), Key: object.Key})
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(read.Body)
			_ = read.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			listing[strings.TrimPrefix(aws.ToString(object.Key), f.prefix+"/")] = fmt.Sprintf("%d %x", len(data), sha256.Sum256(data))
		}
	}
	return listing
}

// keyspace returns every record of fixtureDatabase as key → value digest and
// absolute expiry. It reads on its own connection and closes it.
func (f upgradeFixture) keyspace(t *testing.T) map[string]string {
	t.Helper()
	client := openValkey(t, f.valkeyURL, "su5-check", fixtureDatabase)
	defer client.Close()
	records := map[string]string{}
	err := valkeyFence{client: client}.Enumerate(t.Context(), func(record storage.TransferRecord) error {
		records[record.Key] = fmt.Sprintf("%x %d", sha256.Sum256(record.Value), record.ExpiresAtMillis)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return records
}

// setKey writes one raw key on its own connection and closes it.
func (f upgradeFixture) setKey(t *testing.T, key string, value []byte) {
	t.Helper()
	client := openValkey(t, f.valkeyURL, "su5-check", fixtureDatabase)
	defer client.Close()
	if err := client.Do(t.Context(), client.B().Set().Key(key).Value(valkey.BinaryString(value)).Build()).Error(); err != nil {
		t.Fatal(err)
	}
}

// sqlCounts returns the row count of each table in the public schema.
func (f upgradeFixture) sqlCounts(t *testing.T) map[string]int64 {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), f.postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(t.Context(), `SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY tablename`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, table := range tables {
		var count int64
		if err := conn.QueryRow(t.Context(), "SELECT count(*) FROM "+pgx.Identifier{"public", table}.Sanitize()).Scan(&count); err != nil {
			t.Fatal(err)
		}
		counts[table] = count
	}
	return counts
}

// sqlExec runs one statement on its own connection and closes it.
func (f upgradeFixture) sqlExec(t *testing.T, statement string, arguments ...any) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), f.postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(t.Context(), statement, arguments...); err != nil {
		t.Fatal(err)
	}
}

// teamOrigins returns team_budget_origins as team ID → "history ID|initialize_allowed".
// It returns nil when the table does not exist.
func (f upgradeFixture) teamOrigins(t *testing.T) map[string]string {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), f.postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var exists bool
	if err := conn.QueryRow(t.Context(), `SELECT to_regclass('public.team_budget_origins') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		return nil
	}
	rows, err := conn.Query(t.Context(), `SELECT team_id, history_id, initialize_allowed FROM team_budget_origins`)
	if err != nil {
		t.Fatal(err)
	}
	origins := map[string]string{}
	for rows.Next() {
		var team, history string
		var allowed int
		if err := rows.Scan(&team, &history, &allowed); err != nil {
			t.Fatal(err)
		}
		origins[team] = fmt.Sprintf("%s|%d", history, allowed)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return origins
}

func TestFixtureLoaderV12(t *testing.T) {
	f := loadUpgradeFixture(t)
	want := fixtureKVRecords(t, f.dir)
	if f.keys != want {
		t.Fatalf("loaded %d keys, want the %d of the fixture manifest", f.keys, want)
	}
	if got := len(f.keyspace(t)); got != want {
		t.Fatalf("Valkey database %d holds %d keys, want the %d of the fixture manifest", fixtureDatabase, got, want)
	}
	if got := len(f.objectListing(t)); got != 4 {
		t.Fatalf("loaded %d objects, want 4", got)
	}
	counts := f.sqlCounts(t)
	if counts["schema_migrations"] == 0 || counts["teams"] == 0 {
		t.Fatalf("SQL counts %v lack migrations or teams", counts)
	}
}

// TestFixtureV12FileBytesReadableAfterLayout proves that the current files
// service reads each v1.2.1 file after the layout move. v1.2.1 stored each file
// with Put at its flat name. The current files service reads a file with
// ReadPublished and StatPublished, which read the retained namespace and
// require the publication envelope. The layout move writes each flat object as
// a live publication, so both reads return the v1.2.1 bytes and size.
func TestFixtureV12FileBytesReadableAfterLayout(t *testing.T) {
	f := loadUpgradeFixture(t)
	store, err := blob.NewObjectStore(t.Context(), blob.ObjectStoreOptions{
		Bucket: f.bucket, Region: "us-east-1", Endpoint: f.endpoint, Prefix: f.prefix,
		AccessKeyID: f.accessKey, SecretAccessKey: f.secretKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := blob.PlanUpgradeLayout(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	if err := blob.UpgradeLayout(t.Context(), store, manifest); err != nil {
		t.Fatal(err)
	}
	if len(f.objects) != 4 {
		t.Fatalf("fixture holds %d objects, want 4", len(f.objects))
	}
	for name, want := range f.objects {
		info, err := store.StatPublished(t.Context(), name)
		if err != nil {
			t.Fatalf("StatPublished %s after the layout move: %v", name, err)
		}
		if info.Key != name || info.Size != int64(len(want)) {
			t.Fatalf("StatPublished %s after the layout move = %+v, want size %d", name, info, len(want))
		}
		published, err := store.ReadPublished(t.Context(), name)
		if err != nil {
			t.Fatalf("ReadPublished %s after the layout move: %v", name, err)
		}
		got, err := io.ReadAll(published)
		_ = published.Close()
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("ReadPublished %s after the layout move = %d bytes, %v", name, len(got), err)
		}
	}
}

// teamState is the team budget state that the convert step changes: each
// team_budget_origins row and each teams record.
type teamState struct {
	Origins map[string]string
	Records map[string]string
}

// teams returns the team budget state. Origins is nil when
// team_budget_origins does not exist.
func (f upgradeFixture) teams(t *testing.T) teamState {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), f.postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(t.Context(), `SELECT id, revision, record FROM teams`)
	if err != nil {
		t.Fatal(err)
	}
	records := map[string]string{}
	for rows.Next() {
		var id string
		var revision int64
		var record []byte
		if err := rows.Scan(&id, &revision, &record); err != nil {
			t.Fatal(err)
		}
		records[id] = fmt.Sprintf("%d %s", revision, record)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return teamState{Origins: f.teamOrigins(t), Records: records}
}
