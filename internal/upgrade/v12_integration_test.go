package upgrade_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/agentstation/starmap"
	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/aws/aws-sdk-go-v2/aws"
	awscredentials "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/valkey-io/valkey-go"

	"github.com/agentstation/starport/internal/app"
	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/credentials"
	"github.com/agentstation/starport/internal/endpoint"
	"github.com/agentstation/starport/internal/providers"
	"github.com/agentstation/starport/internal/providers/keyring"
	"github.com/agentstation/starport/internal/upgrade"
)

// The released-stores test of the v1.2 path runs the current binary
// (STARPORT_UPGRADE_BINARY) and the v1.2.1 binary
// (STARPORT_UPGRADE_SOURCE_BINARY) against the SU1 fixture
// (STARPORT_UPGRADE_FIXTURE) on PostgreSQL, Valkey database 0, and an object
// store. It skips as UNVERIFIED when a name is not set.
const (
	v12Deployment   = "su11-upgrade"
	v12Evidence     = "gateway replicas scaled to zero; store credentials rotated"
	v12KeyReference = "env:STARPORT_SECURITY_MASTER_KEY"
	v12Steps        = 9
	// v12Model is the deepinfra offering of the model that the fixture seed
	// used (qwen/qwen3-14b). This release names an exact route
	// <provider>/<provider model ID>.
	v12Model = "Qwen/Qwen3-14B"
	// v12NotesText is the content of the notes file that the seed uploaded.
	v12NotesText = "upgrade fixture user data\n"
	// v12ChildStub names the stub origin for the gateway child process. The
	// name has no STARPORT_ prefix, so the configuration loader ignores it.
	v12ChildStub = "V12_GATEWAY_CHILD_STUB"
	// v12OverLimitChoices makes the token bound of one chat exceed the seeded
	// acct-alpha limit of 1,000,000 tokens a day. The bound is the declared
	// context window and output limit of the offering times n:
	// (40,960 + 40,960) x 64 = 5,242,880 tokens. One chat without n reserves
	// 81,920 tokens.
	v12OverLimitChoices = 64
)

// v12SharedCredentials are the test values of the two seeded shared
// deepinfra credentials that acct-alpha may use. The fixture seed script
// (scripts/upgrade_source_seed.sh) writes them. They are not secrets.
var v12SharedCredentials = map[string]string{
	"fixture-shared-open":    "shared-open",
	"fixture-shared-granted": "shared-granted",
}

type v12Environment struct {
	binary, source, fixture, postgresURL, valkeyURL, endpoint, accessKey, secretKey string
}

func v12Env(t *testing.T) v12Environment {
	t.Helper()
	names := []string{"STARPORT_UPGRADE_BINARY", "STARPORT_UPGRADE_SOURCE_BINARY", "STARPORT_UPGRADE_FIXTURE", "TEST_POSTGRES_URL", "TEST_VALKEY_URL", "TEST_BLOB_S3_ENDPOINT", "MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD"}
	values := map[string]string{}
	for _, name := range names {
		values[name] = os.Getenv(name)
		if values[name] == "" {
			t.Skipf("UNVERIFIED: the released-stores upgrade test requires %s", strings.Join(names, ", "))
		}
	}
	return v12Environment{
		binary: values["STARPORT_UPGRADE_BINARY"], source: values["STARPORT_UPGRADE_SOURCE_BINARY"],
		fixture: values["STARPORT_UPGRADE_FIXTURE"], postgresURL: values["TEST_POSTGRES_URL"],
		valkeyURL: values["TEST_VALKEY_URL"], endpoint: values["TEST_BLOB_S3_ENDPOINT"],
		accessKey: values["MINIO_ROOT_USER"], secretKey: values["MINIO_ROOT_PASSWORD"],
	}
}

// TestV12UpgradeOnReleasedStores proves the v1.2 path on stores that the
// released v1.2.1 binary wrote. The subtests share Valkey database 0, so they
// run in order, and each one starts on an empty database 0 (see v12LoadKV).
func TestV12UpgradeOnReleasedStores(t *testing.T) {
	if stub := os.Getenv(v12ChildStub); stub != "" {
		runV12GatewayChild(t, stub)
		return
	}
	env := v12Env(t)
	t.Run("interrupted upgrade, the current gateway, and a backup", func(t *testing.T) {
		stores := loadV12Stores(t, env)
		stores.killAfterInstallKV(t, "su11-upgrade")
		resumed := stores.untilFenceCloses(t, func() v12Outcome {
			return stores.upgrade(t, "run", "--operation", "su11-upgrade", "--fence-evidence", v12Evidence, "--json")
		})
		requireV12Completed(t, resumed)

		gateway := stores.startGateway(t, "current", env.binary, stores.gatewayEnvironment(t, nil))
		gateway.requireAdminAccounts(t, stores.adminKey)
		gateway.requireCatalog(t, stores.adminKey, stores.catalogGeneration)
		gateway.requireAccountKey(t, stores.accountKey, stores.notesFile)
		alphaKey := gateway.createKey(t, stores.adminKey, "su11-alpha")
		gateway.requireNotes(t, alphaKey, stores.notesFile)
		gateway.stop(t)

		stub := stores.stub
		child := stores.startGatewayChild(t)
		child.requireCatalog(t, stores.adminKey, stores.catalogGeneration)
		before := stub.chats()
		status, body := child.chat(t, alphaKey, "su11 credential check", 0)
		if status != http.StatusOK {
			t.Fatalf("chat through the shared credential: status %d\n%s", status, body)
		}
		if stub.chats() != before+1 {
			t.Fatalf("the stub served %d chats, want %d", stub.chats(), before+1)
		}
		stub.requireSeededCredential(t)

		before = stub.chats()
		status, body = child.chat(t, alphaKey, "su11 budget check", v12OverLimitChoices)
		if status != http.StatusPaymentRequired || !strings.Contains(body, "exceeds available budget capacity") {
			t.Fatalf("over-limit chat: status %d, want 402 with the budget refusal\n%s", status, body)
		}
		if after := stub.chats(); after != before {
			t.Fatalf("the over-limit chat reached the stub: %d chats before, %d after", before, after)
		}
		t.Logf("budget refused with 402 and the stub count stayed at %d", before)
		child.stop(t)

		// A backup closes the approval, and a shared gateway then refuses to
		// start. Thus the backup comes after the gateway checks, as in the
		// operator procedure.
		stores.backup(t)
	})
	t.Run("rollback, v1.2.1 write, and a second upgrade", func(t *testing.T) {
		stores := loadV12Stores(t, env)
		stores.killAfterInstallKV(t, "su11-rolled-back")
		rollback := stores.untilFenceCloses(t, func() v12Outcome {
			return stores.upgrade(t, "rollback", "--operation", "su11-rolled-back", "--json")
		})
		requireV12Code(t, rollback, 0)
		if status := v12Result(t, rollback)["status"]; status != string(upgrade.StatusRolledBack) {
			t.Fatalf("rollback status %v, want rolled_back", status)
		}

		source := stores.startGateway(t, "v1.2.1", env.source, stores.sourceGatewayEnvironment(t))
		source.requireAdminAccounts(t, stores.adminKey)
		written := source.createKey(t, stores.adminKey, "su11-written-by-v121")
		source.requireNotes(t, written, stores.notesFile)
		source.stop(t)

		second := stores.untilFenceCloses(t, func() v12Outcome {
			return stores.upgrade(t, "run", "--operation", "su11-second", "--fence-evidence", v12Evidence, "--json")
		})
		requireV12Completed(t, second)

		gateway := stores.startGateway(t, "current", env.binary, stores.gatewayEnvironment(t, nil))
		gateway.requireAdminAccounts(t, stores.adminKey)
		gateway.requireNotes(t, written, stores.notesFile)
		gateway.stop(t)

		closed := stores.untilFenceCloses(t, func() v12Outcome {
			return stores.upgrade(t, "run", "--operation", "su11-rolled-back", "--fence-evidence", v12Evidence)
		})
		requireV12Refusal(t, closed, upgrade.ErrRolledBack.Error())
	})
}

// --- stores ------------------------------------------------------------------

// v12Stores is one loaded copy of the fixture: a new PostgreSQL database,
// Valkey database 0, and a new bucket.
type v12Stores struct {
	env         v12Environment
	postgresURL string
	bucket      string
	masterKey   string
	adminKey    string
	// accountKey is the value of the acct-alpha gateway API key alpha-key,
	// which v1.2.1 created during the fixture seed.
	accountKey string
	// stub is the deepinfra upstream, and stubBase is its base URL in the
	// file catalog.
	stub      *v12Stub
	stubBase  string
	notesFile string
	journal   string
	home      string
	// catalog is the file catalog of the current gateway, and
	// catalogGeneration is its generation ID.
	catalog           string
	catalogGeneration string
}

func loadV12Stores(t *testing.T, env v12Environment) *v12Stores {
	t.Helper()
	s := &v12Stores{env: env, bucket: "su11-" + strings.ToLower(rand.Text())[:12], journal: t.TempDir(), home: t.TempDir()}
	// The journal root is a private directory: owner-only permissions.
	if err := os.Chmod(s.journal, 0o700); err != nil {
		t.Fatal(err)
	}
	s.readFixture(t)
	s.stub, s.stubBase = startV12Stub(t)
	s.writeCatalog(t)
	s.postgresURL = v12Database(t, env.postgresURL)
	v12LoadSQL(t, s.postgresURL, filepath.Join(env.fixture, "sql", "dump.sql"))
	v12LoadKV(t, env.valkeyURL, filepath.Join(env.fixture, "kv.jsonl"))
	s.loadObjects(t, filepath.Join(env.fixture, "objects"))
	return s
}

// readFixture reads the test secrets and the seeded IDs.
// The test never writes a secret to the repository or to its output.
func (s *v12Stores) readFixture(t *testing.T) {
	t.Helper()
	var manifest struct {
		Secrets struct {
			MasterKey  string `json:"master_key"`
			AdminKey   string `json:"admin_key"`
			AccountKey string `json:"account_key"`
		} `json:"test_secrets"`
	}
	v12ReadJSON(t, filepath.Join(s.env.fixture, "manifest.json"), &manifest)
	var seed struct {
		NotesFile string `json:"notes_file"`
	}
	v12ReadJSON(t, filepath.Join(s.env.fixture, "seed.json"), &seed)
	if manifest.Secrets.MasterKey == "" || manifest.Secrets.AdminKey == "" || manifest.Secrets.AccountKey == "" || seed.NotesFile == "" {
		t.Fatal("the fixture manifest or seed lacks the master key, the admin key, the account key, or the notes file; rebuild the fixture with scripts/build-upgrade-source-fixture.sh")
	}
	s.masterKey, s.adminKey, s.accountKey = manifest.Secrets.MasterKey, manifest.Secrets.AdminKey, manifest.Secrets.AccountKey
	s.notesFile = seed.NotesFile
}

// writeCatalog writes the embedded catalog of this release with the deepinfra
// inference base URL set to the fixture stub, as the fixture build does for
// v1.2.1. The embedded catalog names the real deepinfra address.
func (s *v12Stores) writeCatalog(t *testing.T) {
	t.Helper()
	builder, err := starmap.EmbeddedBuilder()
	if err != nil {
		t.Fatal(err)
	}
	provider, err := builder.Provider("deepinfra")
	if err != nil {
		t.Fatal(err)
	}
	if provider.Inference == nil {
		t.Fatal("the embedded deepinfra provider has no inference descriptor")
	}
	inference := *provider.Inference
	inference.BaseURL = s.stubBase
	provider.Inference = &inference
	if err := builder.SetProvider(provider); err != nil {
		t.Fatal(err)
	}
	// The embedded offering has prices but no billing declaration, and a
	// spend budget refuses an offering without one. The declaration charges
	// input and output tokens at the embedded prices.
	model, err := builder.ProviderModel("deepinfra", v12Model)
	if err != nil {
		t.Fatal(err)
	}
	model.Billing = &catalogs.ModelBilling{TextChat: &catalogs.TextChatBilling{
		Input:         []catalogs.TokenBillingClass{catalogs.TokenBillingInput},
		Output:        []catalogs.TokenBillingClass{catalogs.TokenBillingOutput},
		RequestCharge: new(false),
	}}
	if err := builder.SetProviderModel("deepinfra", model); err != nil {
		t.Fatal(err)
	}
	// A file source without a generation manifest holds no membership
	// scopes, removal policies, or canonical aliases.
	if err := errors.Join(builder.SetMembershipScopes(nil), builder.SetRemovalPolicies(nil), builder.SetCanonicalAliasRecords(nil)); err != nil {
		t.Fatal(err)
	}
	payload, err := catalogs.EncodeCatalogPayload(builder)
	if err != nil {
		t.Fatal(err)
	}
	s.catalog = filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(s.catalog, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	s.catalogGeneration = "sha256:" + hex.EncodeToString(sum[:])
}

func v12ReadJSON(t *testing.T, path string, target any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

// v12Database creates a new database and drops it at cleanup. Its admin
// connection uses another database, so the fence does not count it.
func v12Database(t *testing.T, address string) string {
	t.Helper()
	cfg, err := pgx.ParseConfig(address)
	if err != nil {
		t.Fatal(err)
	}
	name := "su11_upgrade_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{name}.Sanitize()
	v12Admin(t, cfg, "CREATE DATABASE "+quoted)
	t.Cleanup(func() { v12Admin(t, cfg, "DROP DATABASE "+quoted+" WITH (FORCE)") })
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	return parsed.String()
}

func v12Admin(t *testing.T, cfg *pgx.ConnConfig, statement string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin := stdlib.OpenDB(*cfg)
	defer func() { _ = admin.Close() }()
	if _, err := admin.ExecContext(ctx, statement); err != nil {
		t.Error(err)
	}
}

// v12LoadSQL replays a plain pg_dump file. It skips the psql meta-commands
// and sends each COPY block through the COPY protocol.
func v12LoadSQL(t *testing.T, address, path string) {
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
		trimmed := strings.TrimSpace(lines[i])
		if statement.Len() == 0 && (trimmed == "" || strings.HasPrefix(trimmed, "--") || strings.HasPrefix(trimmed, `\`)) {
			continue
		}
		if statement.Len() == 0 && strings.HasPrefix(trimmed, "COPY ") && strings.HasSuffix(trimmed, "FROM stdin;") {
			var rows bytes.Buffer
			for i++; i < len(lines) && lines[i] != `\.`; i++ {
				rows.WriteString(lines[i])
				rows.WriteByte('\n')
			}
			if _, err := conn.PgConn().CopyFrom(ctx, &rows, strings.TrimSuffix(trimmed, ";")); err != nil {
				t.Fatalf("%s: %v", trimmed, err)
			}
			continue
		}
		statement.WriteString(lines[i])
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

func v12Valkey(t *testing.T, address string) valkey.Client {
	t.Helper()
	options, err := valkey.ParseURL(address)
	if err != nil {
		t.Fatal(err)
	}
	options.SelectDB, options.ClientName = 0, "su11-load"
	options.DisableCache, options.PipelineMultiplex = true, -1
	client, err := valkey.NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// v12LoadKV writes each fixture record into Valkey database 0. A record with a
// time to live expires at load time plus that time.
//
// v1.2.1 reads no database index: on the v1.2.1 tag, OpenValkey in
// internal/storage/valkey.go dials the URL without its scheme, and
// RuntimeStorage in internal/config/storage.go sets no database. Thus v1.2.1
// always uses database 0, and the test cannot use another index. The loader
// refuses a database 0 that holds any key, so the test never deletes data that
// it did not write. It empties database 0 in cleanup, which also runs after a
// failure, so the next subtest starts on an empty database.
func v12LoadKV(t *testing.T, address, path string) {
	t.Helper()
	client := v12Valkey(t, address)
	defer client.Close()
	ctx := t.Context()
	keys, err := client.Do(ctx, client.B().Dbsize().Build()).AsInt64()
	if err != nil {
		t.Fatal(err)
	}
	if keys != 0 {
		t.Fatalf("Valkey database 0 holds %d keys: the test needs an empty, dedicated Valkey, because v1.2.1 only uses database 0", keys)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	// The cleanup comes before the first write, so a load that fails part-way
	// is also removed.
	t.Cleanup(func() {
		cleanup := v12Valkey(t, address)
		defer cleanup.Close()
		_ = cleanup.Do(context.Background(), cleanup.B().Flushdb().Build()).Error()
	})
	base := time.Now()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 64<<20)
	for scanner.Scan() {
		var record struct {
			Key   string `json:"key"`
			Type  string `json:"type"`
			PTTL  int64  `json:"pttl_ms"`
			Value []byte `json:"value"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatal(err)
		}
		if record.Type != "string" {
			t.Fatalf("fixture key %q has type %q", record.Key, record.Type)
		}
		command := client.B().Set().Key(record.Key).Value(valkey.BinaryString(record.Value))
		if record.PTTL > 0 {
			err = client.Do(ctx, command.Pxat(base.Add(time.Duration(record.PTTL)*time.Millisecond)).Build()).Error()
		} else {
			err = client.Do(ctx, command.Build()).Error()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
}

func (s *v12Stores) s3() *s3.Client {
	return s3.New(s3.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(s.env.endpoint), UsePathStyle: true,
		Credentials: awscredentials.NewStaticCredentialsProvider(s.env.accessKey, s.env.secretKey, ""),
	})
}

// loadObjects creates the bucket and writes each object at its flat v1.2.1
// name under the prefix "fixture".
func (s *v12Stores) loadObjects(t *testing.T, dir string) {
	t.Helper()
	client := s.s3()
	if _, err := client.CreateBucket(t.Context(), &s3.CreateBucketInput{Bucket: aws.String(s.bucket)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.removeBucket(t) })
	file, err := os.Open(filepath.Join(dir, "objects.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var object struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &object); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "data", object.Name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.PutObject(t.Context(), &s3.PutObjectInput{Bucket: aws.String(s.bucket), Key: aws.String("fixture/" + object.Name), Body: bytes.NewReader(data)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
}

func (s *v12Stores) removeBucket(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := s.s3()
	paginator := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{Bucket: aws.String(s.bucket)})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		for _, object := range page.Contents {
			if _, err := client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: object.Key}); err != nil {
				t.Error(err)
			}
		}
	}
	if _, err := client.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(s.bucket)}); err != nil {
		t.Error(err)
	}
}

// --- process environments ----------------------------------------------------

// storeEnvironment holds the settings that select the loaded stores. It holds
// no inherited value, so no setting of the host selects another store.
func (s *v12Stores) storeEnvironment(valkeyURL, home string) map[string]string {
	return map[string]string{
		"HOME": home, "PATH": os.Getenv("PATH"), "TMPDIR": os.TempDir(),
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"), "XDG_DATA_HOME": filepath.Join(home, ".local", "share"),
		"XDG_STATE_HOME": filepath.Join(home, ".local", "state"), "XDG_CACHE_HOME": filepath.Join(home, ".cache"),
		// Every outbound address except loopback fails, so no process reaches
		// a real provider.
		"HTTPS_PROXY": "http://127.0.0.1:1", "HTTP_PROXY": "http://127.0.0.1:1", "NO_PROXY": "127.0.0.1,localhost",
		"STARPORT_SECURITY_MASTER_KEY":                  s.masterKey,
		"STARPORT_STORAGE_SQL_MODE":                     "postgres",
		"STARPORT_STORAGE_SQL_POSTGRES_URL":             s.postgresURL,
		"STARPORT_STORAGE_MODE":                         "valkey",
		"STARPORT_STORAGE_VALKEY_URL":                   valkeyURL,
		"STARPORT_FILES_BACKEND":                        "objectstore",
		"STARPORT_FILES_OBJECT_STORE_BUCKET":            s.bucket,
		"STARPORT_FILES_OBJECT_STORE_ENDPOINT":          s.env.endpoint,
		"STARPORT_FILES_OBJECT_STORE_REGION":            "us-east-1",
		"STARPORT_FILES_OBJECT_STORE_PREFIX":            "fixture",
		"STARPORT_FILES_OBJECT_STORE_ACCESS_KEY_ID":     s.env.accessKey,
		"STARPORT_FILES_OBJECT_STORE_SECRET_ACCESS_KEY": s.env.secretKey,
	}
}

// currentEnvironment holds the configuration of this release that the
// upgrade procedure requires: the deployment ID and local configuration
// management, because the upgrade writes no shared configuration revision.
func (s *v12Stores) currentEnvironment(home string) map[string]string {
	values := s.storeEnvironment(s.env.valkeyURL+"/0", home)
	values["STARPORT_DEPLOYMENT_ID"] = v12Deployment
	values["STARPORT_CONFIG_MANAGEMENT"] = "local"
	return values
}

// commandEnvironment is the environment of the upgrade and backup commands.
func (s *v12Stores) commandEnvironment() []string {
	return v12Sorted(s.currentEnvironment(s.home))
}

// gatewayEnvironment is the environment of the current gateway. The binary
// run and the gateway child use it unchanged. Each gateway process gets a
// new home directory, as a new host or container does.
func (s *v12Stores) gatewayEnvironment(t *testing.T, extra map[string]string) []string {
	values := s.currentEnvironment(t.TempDir())
	maps.Copy(values, v12GatewaySettings())
	values["STARPORT_CATALOG_SOURCE"] = "file"
	values["STARPORT_CATALOG_SOURCE_URL"] = s.catalog
	maps.Copy(values, extra)
	return v12Sorted(values)
}

// sourceGatewayEnvironment is the environment of the v1.2.1 gateway. It is
// the environment of the fixture build without the catalog file, which the
// fixture does not keep.
func (s *v12Stores) sourceGatewayEnvironment(t *testing.T) []string {
	values := s.storeEnvironment(s.env.valkeyURL, t.TempDir())
	maps.Copy(values, v12GatewaySettings())
	return v12Sorted(values)
}

func v12GatewaySettings() map[string]string {
	return map[string]string{
		"STARPORT_SERVER_HOST":                         "127.0.0.1",
		"STARPORT_CATALOG_ACQUISITION_ENABLED":         "false",
		"STARPORT_CATALOG_STARTUP_SPREAD":              "0s",
		"STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_ID":     "upgrade-fixture-client",
		"STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_SECRET": "upgrade-fixture-secret",
	}
}

func v12Sorted(values map[string]string) []string {
	environment := make([]string, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		environment = append(environment, name+"="+values[name])
	}
	return environment
}

// --- upgrade and backup commands -----------------------------------------------

// v12Outcome is one binary call.
type v12Outcome struct {
	code           int
	stdout, stderr string
}

func (s *v12Stores) command(ctx context.Context, args ...string) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer) {
	cmd := exec.CommandContext(ctx, s.env.binary, args...)
	cmd.Env = s.commandEnvironment()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	return cmd, &stdout, &stderr
}

func (s *v12Stores) upgradeArgs(subcommand string, args ...string) []string {
	return append([]string{"upgrade", subcommand, "--journal", s.journal, "--key-reference", v12KeyReference}, args...)
}

// call runs the binary to its exit and returns the exit code.
func (s *v12Stores) call(t *testing.T, args ...string) v12Outcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd, stdout, stderr := s.command(ctx, args...)
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("start %v: %v", args[:2], err)
	}
	return v12Outcome{code: cmd.ProcessState.ExitCode(), stdout: stdout.String(), stderr: stderr.String()}
}

func (s *v12Stores) upgrade(t *testing.T, subcommand string, args ...string) v12Outcome {
	t.Helper()
	return s.call(t, s.upgradeArgs(subcommand, args...)...)
}

// untilFenceCloses repeats call while the fence refuses. A client of a
// stopped process can stay in the server client lists for a short time.
func (s *v12Stores) untilFenceCloses(t *testing.T, call func() v12Outcome) v12Outcome {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		outcome := call()
		if outcome.code == 0 || !strings.Contains(outcome.stderr, upgrade.ErrFenceOpen.Error()) || time.Now().After(deadline) {
			return outcome
		}
		t.Logf("fence still open, retrying: %s", strings.TrimSpace(outcome.stderr))
		time.Sleep(200 * time.Millisecond)
	}
}

// killAfterInstallKV starts run and stops the process with SIGKILL when the
// journal shows install-kv done and approve not done. The kill is the
// process exit after install-kv. As untilFenceCloses does, it starts run
// again while the fence refuses, for up to 30 seconds. A health probe of the
// Valkey service also connects to database 0.
func (s *v12Stores) killAfterInstallKV(t *testing.T, operation string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !s.tryKillAfterInstallKV(t, operation) {
		if time.Now().After(deadline) {
			t.Fatal("the upgrade fence stayed open for 30 seconds")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// tryKillAfterInstallKV makes one attempt. It returns false when run exits
// because the fence is open.
func (s *v12Stores) tryKillAfterInstallKV(t *testing.T, operation string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd, stdout, stderr := s.command(ctx, s.upgradeArgs("run", "--operation", operation, "--fence-evidence", v12Evidence)...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	sum := sha256.Sum256([]byte(operation))
	path := filepath.Join(s.journal, "starport-upgrade", hex.EncodeToString(sum[:]), "progress.json")
	for {
		select {
		case err := <-exited:
			if strings.Contains(stderr.String(), upgrade.ErrFenceOpen.Error()) {
				t.Logf("fence still open, retrying: %s", strings.TrimSpace(stderr.String()))
				return false
			}
			t.Fatalf("run exited before the kill (%v)\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		default:
		}
		if progress := v12ReadProgress(t, path); progress.running && progress.done["install-kv"] && !progress.done["approve"] {
			if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			<-exited
			after := v12ReadProgress(t, path)
			if !after.running || !after.done["install-kv"] || after.done["approve"] {
				t.Fatalf("after the kill the journal shows done steps %v, running %v", slices.Sorted(maps.Keys(after.done)), after.running)
			}
			t.Logf("SIGKILL after the done steps %v", slices.Sorted(maps.Keys(after.done)))
			return true
		}
		time.Sleep(time.Millisecond)
	}
}

type v12Progress struct {
	running bool
	done    map[string]bool
}

// v12ReadProgress reads the journal progress. An absent or partly published
// file reads as no progress.
func v12ReadProgress(t *testing.T, path string) v12Progress {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return v12Progress{}
	}
	if err != nil {
		t.Fatal(err)
	}
	var progress struct {
		Status string `json:"status"`
		Steps  []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"steps"`
	}
	if json.Unmarshal(data, &progress) != nil {
		return v12Progress{}
	}
	result := v12Progress{running: progress.Status == string(upgrade.StatusRunning), done: map[string]bool{}}
	for _, step := range progress.Steps {
		if step.State == "done" {
			result.done[step.Name] = true
		}
	}
	return result
}

func requireV12Code(t *testing.T, outcome v12Outcome, code int) {
	t.Helper()
	if outcome.code != code {
		t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", outcome.code, code, outcome.stdout, outcome.stderr)
	}
}

func requireV12Refusal(t *testing.T, outcome v12Outcome, message string) {
	t.Helper()
	if outcome.code == 0 || !strings.Contains(outcome.stderr, message) {
		t.Fatalf("exit %d, want a refusal that names %q\nstdout:\n%s\nstderr:\n%s", outcome.code, message, outcome.stdout, outcome.stderr)
	}
	lines := strings.Split(strings.TrimSpace(outcome.stderr), "\n")
	t.Logf("refused with exit %d: %s", outcome.code, lines[len(lines)-1])
}

// v12Result decodes the result object of a JSON envelope.
func v12Result(t *testing.T, outcome v12Outcome) map[string]any {
	t.Helper()
	var envelope struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal([]byte(outcome.stdout), &envelope); err != nil || envelope.Result == nil {
		t.Fatalf("decode the JSON envelope: %v\n%s", err, outcome.stdout)
	}
	return envelope.Result
}

// v12Object decodes a JSON object output.
func v12Object(t *testing.T, outcome v12Outcome) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal([]byte(outcome.stdout), &object); err != nil || object == nil {
		t.Fatalf("decode the JSON output: %v\n%s", err, outcome.stdout)
	}
	return object
}

// requireV12Completed checks that a run reached approve and completed.
func requireV12Completed(t *testing.T, outcome v12Outcome) {
	t.Helper()
	requireV12Code(t, outcome, 0)
	result := v12Result(t, outcome)
	if result["status"] != string(upgrade.StatusCompleted) {
		t.Fatalf("run status %v, want completed", result["status"])
	}
	steps, _ := result["steps"].([]any)
	if len(steps) != v12Steps {
		t.Fatalf("run has %d steps, want %d", len(steps), v12Steps)
	}
	for _, step := range steps {
		fields, _ := step.(map[string]any)
		if fields["state"] != "done" {
			t.Fatalf("step %v has state %v, want done", fields["name"], fields["state"])
		}
	}
	if last, _ := steps[v12Steps-1].(map[string]any); last["name"] != "approve" {
		t.Fatalf("the last step is %v, want approve", last["name"])
	}
}

// backup captures the upgraded stores and verifies the capture. Verify
// decrypts each stored provider credential with the key reference.
func (s *v12Stores) backup(t *testing.T) {
	t.Helper()
	parent := t.TempDir()
	scratch := t.TempDir()
	for _, dir := range []string{parent, scratch} {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	destination := filepath.Join(parent, "backup")
	closed := s.call(t, "backup", "close", "--json")
	requireV12Code(t, closed, 0)
	t.Logf("backup close: %s", strings.Join(strings.Fields(closed.stdout), " "))
	created := s.untilFenceCloses(t, func() v12Outcome {
		return s.call(t, "backup", "create", "--destination", destination, "--operation", "su11-backup",
			"--fencing-evidence", v12Evidence, "--key-reference", v12KeyReference, "--json")
	})
	requireV12Code(t, created, 0)
	digest := v12FindString(v12Object(t, created), "manifest_sha256")
	if digest == "" {
		t.Fatalf("backup create reported no manifest_sha256\n%s", created.stdout)
	}
	verified := s.call(t, "backup", "verify", "--directory", destination, "--scratch", scratch, "--manifest-sha256", digest, "--json")
	requireV12Code(t, verified, 0)
	if got := v12FindString(v12Object(t, verified), "manifest_sha256"); got != digest {
		t.Fatalf("backup verify reported manifest %q, want %q\n%s", got, digest, verified.stdout)
	}
	t.Logf("backup created and verified: manifest %s", digest)
}

// v12FindString returns the first string value of key at any depth.
func v12FindString(value any, key string) string {
	switch typed := value.(type) {
	case map[string]any:
		if found, ok := typed[key].(string); ok {
			return found
		}
		for _, name := range slices.Sorted(maps.Keys(typed)) {
			if found := v12FindString(typed[name], key); found != "" {
				return found
			}
		}
	case []any:
		for _, child := range typed {
			if found := v12FindString(child, key); found != "" {
				return found
			}
		}
	}
	return ""
}

// --- gateways ------------------------------------------------------------------

// v12Gateway is one gateway process and its address.
type v12Gateway struct {
	name    string
	base    string
	cmd     *exec.Cmd
	output  *v12Buffer
	exited  chan error
	stopped bool
}

// v12Buffer is an output buffer that the process and the test share.
type v12Buffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *v12Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(p)
}

func (b *v12Buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

func v12FreePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

// startGateway starts binary serve and waits until the admin API answers.
func (s *v12Stores) startGateway(t *testing.T, name, binary string, environment []string) *v12Gateway {
	t.Helper()
	port := v12FreePort(t)
	cmd := exec.Command(binary, "serve")
	cmd.Env = append(environment, "STARPORT_SERVER_PORT="+port)
	return v12Start(t, name, cmd, port, s.adminKey)
}

// startGatewayChild starts the current gateway in a child test process. The
// child has the configuration of the binary run and one more destination
// approval: the shared deepinfra credentials may reach the stub origin.
func (s *v12Stores) startGatewayChild(t *testing.T) *v12Gateway {
	t.Helper()
	port := v12FreePort(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestV12UpgradeOnReleasedStores$", "-test.timeout=10m", "-test.v")
	cmd.Env = s.gatewayEnvironment(t, map[string]string{"STARPORT_SERVER_PORT": port, v12ChildStub: s.stubBase})
	return v12Start(t, "current (child)", cmd, port, s.adminKey)
}

func v12Start(t *testing.T, name string, cmd *exec.Cmd, port, adminKey string) *v12Gateway {
	t.Helper()
	g := &v12Gateway{name: name, base: "http://127.0.0.1:" + port, cmd: cmd, output: &v12Buffer{}, exited: make(chan error, 1)}
	cmd.Stdout, cmd.Stderr = g.output, g.output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { g.exited <- cmd.Wait() }()
	t.Cleanup(func() { g.stop(t) })
	deadline := time.Now().Add(2 * time.Minute)
	for {
		select {
		case err := <-g.exited:
			g.stopped = true
			t.Fatalf("the %s gateway exited before it was ready (%v)\n%s", name, err, g.output)
		default:
		}
		if status, _ := g.request(t, http.MethodGet, "/api/v1/admin/accounts", adminKey, nil); status == http.StatusOK {
			t.Logf("the %s gateway is ready at %s", name, g.base)
			return g
		}
		if time.Now().After(deadline) {
			t.Fatalf("the %s gateway was not ready in 2 minutes\n%s", name, g.output)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// stop sends SIGTERM and waits for the exit. It sends SIGKILL after 30
// seconds.
func (g *v12Gateway) stop(t *testing.T) {
	t.Helper()
	if g.stopped {
		return
	}
	g.stopped = true
	_ = g.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-g.exited:
		if err != nil {
			t.Errorf("the %s gateway exited with %v\n%s", g.name, err, g.output)
		}
	case <-time.After(30 * time.Second):
		_ = g.cmd.Process.Kill()
		<-g.exited
		t.Errorf("the %s gateway did not stop in 30 seconds\n%s", g.name, g.output)
	}
}

func (g *v12Gateway) request(t *testing.T, method, path, key string, body any) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, g.base+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+key)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(data)
}

// requireAdminAccounts checks a request with the seeded admin API key: the
// account list holds the seeded accounts.
func (g *v12Gateway) requireAdminAccounts(t *testing.T, adminKey string) {
	t.Helper()
	status, body := g.request(t, http.MethodGet, "/api/v1/admin/accounts", adminKey, nil)
	if status != http.StatusOK || !strings.Contains(body, `"acct-alpha"`) || !strings.Contains(body, `"acct-beta"`) {
		t.Fatalf("the %s gateway account list: status %d\n%s", g.name, status, body)
	}
	t.Logf("the %s gateway accepted the seeded admin API key and listed the seeded accounts", g.name)
}

// requireAccountKey checks a request with the seeded acct-alpha gateway API
// key. The key reads the acct-alpha notes file, and the admin plane refuses
// it, so the key keeps the scope of its account. The output never holds the
// key value.
func (g *v12Gateway) requireAccountKey(t *testing.T, accountKey, notesFile string) {
	t.Helper()
	status, body := g.request(t, http.MethodGet, "/v1/files/"+notesFile+"/content", accountKey, nil)
	if status != http.StatusOK || body != v12NotesText {
		t.Fatalf("the %s gateway notes download with the seeded account key: status %d, %d bytes\n%s", g.name, status, len(body), body)
	}
	status, body = g.request(t, http.MethodGet, "/api/v1/admin/accounts", accountKey, nil)
	if status != http.StatusForbidden || !strings.Contains(body, "Admin access required") {
		t.Fatalf("the %s gateway account list with the seeded account key: status %d, want 403 with the admin refusal\n%s", g.name, status, body)
	}
	t.Logf("the %s gateway accepted the seeded acct-alpha key for the notes file %s and refused it on the admin plane", g.name, notesFile)
}

// createKey creates an acct-alpha API key and returns its value.
func (g *v12Gateway) createKey(t *testing.T, adminKey, name string) string {
	t.Helper()
	status, body := g.request(t, http.MethodPost, "/api/v1/admin/keys", adminKey, map[string]any{
		"name": name, "account_id": "acct-alpha", "scopes": []string{"chat:write", "files:read"},
	})
	var created struct {
		Key struct {
			Key string `json:"key"`
		} `json:"key"`
	}
	if status != http.StatusCreated || json.Unmarshal([]byte(body), &created) != nil || created.Key.Key == "" {
		t.Fatalf("the %s gateway key creation: status %d", g.name, status)
	}
	t.Logf("the %s gateway created the acct-alpha key %s", g.name, name)
	return created.Key.Key
}

// requireNotes downloads the seeded notes file.
func (g *v12Gateway) requireNotes(t *testing.T, key, file string) {
	t.Helper()
	status, body := g.request(t, http.MethodGet, "/v1/files/"+file+"/content", key, nil)
	if status != http.StatusOK || body != v12NotesText {
		t.Fatalf("the %s gateway notes download: status %d, %d bytes\n%s", g.name, status, len(body), body)
	}
	t.Logf("the %s gateway served the seeded notes file %s", g.name, file)
}

// requireCatalog waits until the gateway accepts the file catalog. Until
// then, the gateway serves the embedded catalog, which names the real
// deepinfra address.
func (g *v12Gateway) requireCatalog(t *testing.T, adminKey, generation string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		status, body := g.request(t, http.MethodGet, "/api/v1/admin/catalog/status", adminKey, nil)
		var decoded any
		accepted := ""
		if status == http.StatusOK && json.Unmarshal([]byte(body), &decoded) == nil {
			accepted = v12Accepted(decoded)
		}
		// This release appends a local binding suffix to the file digest.
		if accepted == generation || strings.HasPrefix(accepted, generation+".") {
			t.Logf("the %s gateway accepted the file catalog %s", g.name, accepted)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the %s gateway did not accept the file catalog %s in 2 minutes: status %d\n%s\n%s", g.name, generation, status, body, g.output)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// v12Accepted returns the first accepted.generation_id in a catalog status.
func v12Accepted(value any) string {
	switch typed := value.(type) {
	case map[string]any:
		if accepted, ok := typed["accepted"].(map[string]any); ok {
			if generation, ok := accepted["generation_id"].(string); ok {
				return generation
			}
		}
		for _, name := range slices.Sorted(maps.Keys(typed)) {
			if found := v12Accepted(typed[name]); found != "" {
				return found
			}
		}
	case []any:
		for _, child := range typed {
			if found := v12Accepted(child); found != "" {
				return found
			}
		}
	}
	return ""
}

// chat sends one chat to deepinfra. A positive choices value sets n.
func (g *v12Gateway) chat(t *testing.T, key, text string, choices int) (int, string) {
	t.Helper()
	body := map[string]any{
		"model":    "deepinfra/" + v12Model,
		"messages": []map[string]any{{"role": "user", "content": text}},
	}
	if choices > 0 {
		body["n"] = choices
	}
	return g.request(t, http.MethodPost, "/v1/chat/completions", key, body)
}

// --- gateway child -------------------------------------------------------------

// runV12GatewayChild runs the current gateway as serve does, from the process
// environment. The one difference is the destination approval: only the
// shared role of deepinfra may reach the stub origin. It stops at SIGTERM.
func runV12GatewayChild(t *testing.T, stub string) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	load := func(ctx context.Context) (*config.Config, error) { return config.LoadWithDefaults(ctx) }
	cfg, err := load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err = app.UpgradeLocalPaths(ctx, cfg, load); err != nil {
		t.Fatal(err)
	}
	if err := cfg.CheckLegacyPaths(ctx); err != nil {
		t.Fatal(err)
	}
	bundled, err := runtimecatalog.Bundled()
	if err != nil {
		t.Fatal(err)
	}
	provider, err := bundled.Provider(catalogs.ProviderID("deepinfra"))
	if err != nil {
		t.Fatal(err)
	}
	policy, err := providers.CompileDestinationPolicy(provider, string(keyring.SourceShared), provider.Credentials.Inference.Alternatives[0], stub, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.InferenceDestinationApprovals, err = credentials.NewDestinationApprovals(nil, policy); err != nil {
		t.Fatal(err)
	}
	listener, err := endpoint.Listen(ctx, cfg.Server.Host, cfg.Server.Port)
	if err != nil {
		t.Fatal(err)
	}
	application, err := app.New(cfg, app.WithListener(listener))
	if err != nil {
		_ = listener.Close()
		t.Fatal(err)
	}
	if err := application.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

// --- provider stub -------------------------------------------------------------

// v12Stub answers deepinfra chats on a free loopback port. The file catalog
// names it, so it does not use the stub address of the fixture build. It
// keeps each bearer value that it receives in memory and never prints it.
type v12Stub struct {
	mu      sync.Mutex
	count   int
	bearers []string
	other   []string
}

// startV12Stub starts the stub and returns it with its base URL.
func startV12Stub(t *testing.T) (*v12Stub, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stub := &v12Stub{}
	const prefix = "/deepinfra"
	mux := http.NewServeMux()
	// The deepinfra connector of this release sends chats to the OpenAI
	// path under the base URL.
	mux.HandleFunc("POST "+prefix+"/openai/chat/completions", stub.chat)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		stub.mu.Lock()
		stub.other = append(stub.other, r.Method+" "+r.URL.Path)
		stub.mu.Unlock()
		http.NotFound(w, r)
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
		if len(stub.other) != 0 {
			t.Errorf("the stub got unexpected requests: %v", stub.other)
		}
	})
	return stub, "http://" + listener.Addr().String() + prefix
}

func (s *v12Stub) chat(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	s.mu.Lock()
	s.count++
	s.bearers = append(s.bearers, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"id":"chatcmpl-su11","object":"chat.completion","created":1767225600,"model":"`+v12Model+`",`+
		`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],`+
		`"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`)
}

func (s *v12Stub) chats() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.count
}

// requireSeededCredential checks that each chat carried a seeded shared
// credential. A mismatch prints only a SHA-256 prefix of the value.
func (s *v12Stub) requireSeededCredential(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.bearers) == 0 {
		t.Fatal("the stub got no chat")
	}
	for _, bearer := range s.bearers {
		label, ok := v12SharedCredentials[bearer]
		if !ok {
			sum := sha256.Sum256([]byte(bearer))
			t.Fatalf("the stub got a credential with SHA-256 prefix %x, not a seeded shared credential", sum[:4])
		}
		t.Logf("the stub got the decrypted seeded credential %s", label)
	}
}
