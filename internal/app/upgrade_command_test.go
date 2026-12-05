package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscredentials "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/valkey-io/valkey-go"

	"github.com/agentstation/starport/internal/upgrade"
)

// The binary acceptance test of the upgrade command runs the binary that
// STARPORT_UPGRADE_BINARY names (the output of make build) against the
// v1.2.1 fixture that STARPORT_UPGRADE_FIXTURE names. It loads the fixture
// into a new PostgreSQL database, Valkey database
// upgradeCommandValkeyDatabase, and a new bucket. It skips as UNVERIFIED when
// a name is not set.
const (
	upgradeCommandDeployment = "su9-upgrade"
	upgradeCommandEvidence   = "gateway replicas scaled to zero; store credentials rotated"
	upgradeCommandKey        = "env:STARPORT_SECURITY_MASTER_KEY"
	// upgradeCommandSteps is the number of steps of the v1.2 path.
	upgradeCommandSteps = 9
	// upgradeCommandKillAfter is the least number of done steps before the
	// kill: fence, sql-schema, closed-boundary, and capture-source.
	upgradeCommandKillAfter = 4
	// upgradeCommandValkeyDatabase is the Valkey database index of this test. The
	// test empties it before and after each load, so it is not database 0, which
	// a shared local Valkey uses, and no other test names it as a fixed index.
	// A test that takes any empty database at run time can still select it.
	upgradeCommandValkeyDatabase = 10
)

type upgradeCommandEnvironment struct {
	binary, fixture, postgresURL, valkeyURL, endpoint, accessKey, secretKey string
}

// upgradeCommandSource is one loaded copy of the fixture.
type upgradeCommandSource struct {
	env         upgradeCommandEnvironment
	postgresURL string
	bucket      string
	masterKey   string
	journal     string
	home        string
}

// upgradeCommandOutcome is one binary call.
type upgradeCommandOutcome struct {
	code           int
	stdout, stderr string
}

func upgradeCommandEnv(t *testing.T) upgradeCommandEnvironment {
	t.Helper()
	names := []string{"STARPORT_UPGRADE_BINARY", "STARPORT_UPGRADE_FIXTURE", "TEST_POSTGRES_URL", "TEST_VALKEY_URL", "TEST_BLOB_S3_ENDPOINT", "MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD"}
	values := map[string]string{}
	for _, name := range names {
		values[name] = os.Getenv(name)
		if values[name] == "" {
			t.Skipf("UNVERIFIED: the upgrade command acceptance test requires %s", strings.Join(names, ", "))
		}
	}
	return upgradeCommandEnvironment{
		binary: values["STARPORT_UPGRADE_BINARY"], fixture: values["STARPORT_UPGRADE_FIXTURE"],
		postgresURL: values["TEST_POSTGRES_URL"], valkeyURL: values["TEST_VALKEY_URL"],
		endpoint: values["TEST_BLOB_S3_ENDPOINT"], accessKey: values["MINIO_ROOT_USER"], secretKey: values["MINIO_ROOT_PASSWORD"],
	}
}

// TestUpgradeCommandOnReleasedFixture proves the command surface through the
// built binary. The subtests share Valkey database
// upgradeCommandValkeyDatabase, so they run in order.
func TestUpgradeCommandOnReleasedFixture(t *testing.T) {
	env := upgradeCommandEnv(t)
	t.Run("inspect, interrupted run, resume, and refusals", func(t *testing.T) {
		source := loadUpgradeCommandSource(t, env)

		before := source.digest(t)
		inspect := source.call(t, "inspect", "--operation", "su9-approve", "--json")
		requireUpgradeCommandCode(t, inspect, 0)
		upgradeCommandSchema(t, "inspect", inspect.stdout)
		after := source.digest(t)
		if before != after {
			t.Fatalf("inspect changed the stores:\nbefore %s\nafter  %s", before, after)
		}
		if entries, err := os.ReadDir(source.journal); err != nil || len(entries) != 0 {
			t.Fatalf("inspect left journal entries %v (%v)", entries, err)
		}
		t.Logf("inspect wrote nothing: store digest %s", before)

		done := source.interruptedRun(t, "su9-approve", upgradeCommandKillAfter, upgradeCommandSteps-1)
		t.Logf("SIGKILL after %d of %d steps", done, upgradeCommandSteps)

		resumed := source.runUntilFenceCloses(t, "su9-approve", "--fence-evidence", upgradeCommandEvidence, "--json")
		requireUpgradeCommandCode(t, resumed, 0)
		result := upgradeCommandSchema(t, "run", resumed.stdout)
		if result["status"] != string(upgrade.StatusCompleted) {
			t.Fatalf("resumed run status %v, want completed", result["status"])
		}
		if steps := result["steps"].([]any); len(steps) != upgradeCommandSteps || steps[upgradeCommandSteps-1].(map[string]any)["name"] != "approve" {
			t.Fatalf("resumed run steps %v", steps)
		}

		changed := source.call(t, "run", "--operation", "su9-approve", "--fence-evidence", "other evidence")
		requireUpgradeCommandRefusal(t, changed, upgrade.ErrFlagsChanged.Error())

		rollback := source.call(t, "rollback", "--operation", "su9-approve")
		requireUpgradeCommandRefusal(t, rollback, upgrade.ErrRollbackClosed.Error())

		finish := source.call(t, "finish", "--operation", "su9-approve")
		requireUpgradeCommandRefusal(t, finish, upgrade.ErrGatewayNotStarted.Error())
	})
	t.Run("rollback before approve closes the operation", func(t *testing.T) {
		source := loadUpgradeCommandSource(t, env)
		done := source.interruptedRun(t, "su9-rollback", upgradeCommandKillAfter, upgradeCommandSteps-1)
		t.Logf("SIGKILL after %d of %d steps", done, upgradeCommandSteps)

		rollback := source.untilFenceCloses(t, func() upgradeCommandOutcome {
			return source.call(t, "rollback", "--operation", "su9-rollback", "--json")
		})
		requireUpgradeCommandCode(t, rollback, 0)
		result := upgradeCommandSchema(t, "rollback", rollback.stdout)
		if result["status"] != string(upgrade.StatusRolledBack) {
			t.Fatalf("rollback status %v, want rolled_back", result["status"])
		}

		closed := source.call(t, "run", "--operation", "su9-rollback", "--fence-evidence", upgradeCommandEvidence)
		requireUpgradeCommandRefusal(t, closed, `"starport upgrade run"`)
		requireUpgradeCommandRefusal(t, closed, upgrade.ErrRolledBack.Error())
	})
}

func requireUpgradeCommandCode(t *testing.T, outcome upgradeCommandOutcome, code int) {
	t.Helper()
	if outcome.code != code {
		t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", outcome.code, code, outcome.stdout, outcome.stderr)
	}
}

func requireUpgradeCommandRefusal(t *testing.T, outcome upgradeCommandOutcome, message string) {
	t.Helper()
	if outcome.code == 0 || !strings.Contains(outcome.stderr, message) {
		t.Fatalf("exit %d, want a refusal that names %q\nstdout:\n%s\nstderr:\n%s", outcome.code, message, outcome.stdout, outcome.stderr)
	}
	lines := strings.Split(strings.TrimSpace(outcome.stderr), "\n")
	t.Logf("refused with exit %d: %s", outcome.code, lines[len(lines)-1])
}

// upgradeCommandSchema decodes one JSON envelope and checks its key paths
// against the golden schema of the CLI package.
func upgradeCommandSchema(t *testing.T, command, output string) map[string]any {
	t.Helper()
	var envelope map[string]any
	if err := json.Unmarshal([]byte(output), &envelope); err != nil {
		t.Fatalf("decode %s output: %v\n%s", command, err, output)
	}
	if envelope["command"] != "upgrade "+command {
		t.Fatalf("envelope command %v, want upgrade %s", envelope["command"], command)
	}
	golden, err := os.ReadFile(filepath.Join("..", "cli", "testdata", "upgrade", command+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	got, expected := upgradeCommandKeyPaths(envelope), upgradeCommandKeyPaths(want)
	// A list can be empty and a step omits absent evidence or reason, so
	// only the golden paths outside a list must appear.
	for path := range expected {
		if !got[path] && !strings.Contains(path, "[]") {
			t.Fatalf("%s output lacks the golden path %s", command, path)
		}
	}
	for path := range got {
		if !expected[path] && !strings.Contains(path, ".evidence.") {
			t.Fatalf("%s output has the path %s that the golden schema does not hold", command, path)
		}
	}
	result, _ := envelope["result"].(map[string]any)
	return result
}

// upgradeCommandKeyPaths returns each object key path. A list contributes the
// paths of its elements under "[]".
func upgradeCommandKeyPaths(value any) map[string]bool {
	paths := map[string]bool{}
	var walk func(prefix string, value any)
	walk = func(prefix string, value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				paths[prefix+"."+key] = true
				walk(prefix+"."+key, child)
			}
		case []any:
			for _, child := range typed {
				walk(prefix+"[]", child)
			}
		}
	}
	walk("", value)
	return paths
}

func loadUpgradeCommandSource(t *testing.T, env upgradeCommandEnvironment) *upgradeCommandSource {
	t.Helper()
	source := &upgradeCommandSource{
		env: env, bucket: "su9-" + strings.ToLower(rand.Text())[:12],
		journal: t.TempDir(), home: t.TempDir(),
	}
	// The journal root is a private directory: owner-only permissions.
	if err := os.Chmod(source.journal, 0o700); err != nil {
		t.Fatal(err)
	}
	source.masterKey = upgradeCommandMasterKey(t, env.fixture)
	source.postgresURL = upgradeCommandDatabase(t, env.postgresURL)
	upgradeCommandLoadSQL(t, source.postgresURL, filepath.Join(env.fixture, "sql", "dump.sql"))
	upgradeCommandLoadKV(t, env.valkeyURL, filepath.Join(env.fixture, "kv.jsonl"))
	source.loadObjects(t, filepath.Join(env.fixture, "objects"))
	return source
}

// upgradeCommandMasterKey reads only the master key of the fixture manifest.
// The test never writes it to the repository.
func upgradeCommandMasterKey(t *testing.T, dir string) string {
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
	if err := json.Unmarshal(data, &manifest); err != nil || manifest.Secrets.MasterKey == "" {
		t.Fatalf("fixture manifest has no master key (%v)", err)
	}
	return manifest.Secrets.MasterKey
}

// upgradeCommandDatabase creates a new database and drops it at cleanup. Its
// admin connection uses another database, so the fence does not count it.
func upgradeCommandDatabase(t *testing.T, address string) string {
	t.Helper()
	config, err := pgx.ParseConfig(address)
	if err != nil {
		t.Fatal(err)
	}
	name := "su9_upgrade_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{name}.Sanitize()
	upgradeCommandAdmin(t, config, "CREATE DATABASE "+quoted)
	t.Cleanup(func() { upgradeCommandAdmin(t, config, "DROP DATABASE "+quoted+" WITH (FORCE)") })
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	return parsed.String()
}

func upgradeCommandAdmin(t *testing.T, config *pgx.ConnConfig, statement string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin := stdlib.OpenDB(*config)
	defer func() { _ = admin.Close() }()
	if _, err := admin.ExecContext(ctx, statement); err != nil {
		t.Error(err)
	}
}

// upgradeCommandLoadSQL replays a plain pg_dump file. It skips the psql
// meta-commands and sends each COPY block through the COPY protocol.
func upgradeCommandLoadSQL(t *testing.T, address, path string) {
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

func upgradeCommandValkey(t *testing.T, address string) valkey.Client {
	t.Helper()
	options, err := valkey.ParseURL(address)
	if err != nil {
		t.Fatal(err)
	}
	options.SelectDB, options.ClientName = upgradeCommandValkeyDatabase, "su9-check"
	options.DisableCache, options.PipelineMultiplex = true, -1
	client, err := valkey.NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// upgradeCommandLoadKV empties database upgradeCommandValkeyDatabase and
// writes each fixture record. A record with a time to live expires at load
// time plus that time.
func upgradeCommandLoadKV(t *testing.T, address, path string) {
	t.Helper()
	client := upgradeCommandValkey(t, address)
	defer client.Close()
	ctx := t.Context()
	if err := client.Do(ctx, client.B().Flushdb().Build()).Error(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup := upgradeCommandValkey(t, address)
		defer cleanup.Close()
		_ = cleanup.Do(context.Background(), cleanup.B().Flushdb().Build()).Error()
	})
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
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

func (s *upgradeCommandSource) s3() *s3.Client {
	return s3.New(s3.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(s.env.endpoint), UsePathStyle: true,
		Credentials: awscredentials.NewStaticCredentialsProvider(s.env.accessKey, s.env.secretKey, ""),
	})
}

// loadObjects creates the bucket and writes each object at its flat v1.2.1
// name under the prefix "fixture".
func (s *upgradeCommandSource) loadObjects(t *testing.T, dir string) {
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

func (s *upgradeCommandSource) removeBucket(t *testing.T) {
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

// digest returns one SHA-256 over the three stores: each Valkey key with its
// serialized value and absolute expiry, the schema_migrations rows, and each
// object with its size and entity tag. Each client closes before it returns.
func (s *upgradeCommandSource) digest(t *testing.T) string {
	t.Helper()
	var lines []string
	client := upgradeCommandValkey(t, s.env.valkeyURL)
	ctx := t.Context()
	keys, err := client.Do(ctx, client.B().Keys().Pattern("*").Build()).AsStrSlice()
	if err != nil {
		client.Close()
		t.Fatal(err)
	}
	for _, key := range keys {
		dumped, err := client.Do(ctx, client.B().Dump().Key(key).Build()).ToString()
		if err == nil {
			var expiry int64
			expiry, err = client.Do(ctx, client.B().Pexpiretime().Key(key).Build()).AsInt64()
			lines = append(lines, fmt.Sprintf("kv %q %x %d", key, sha256.Sum256([]byte(dumped)), expiry))
		}
		if err != nil {
			client.Close()
			t.Fatal(err)
		}
	}
	client.Close()
	db, err := sql.Open("pgx", s.postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, "SELECT name FROM schema_migrations ORDER BY name")
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	var migrations int
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, "sql "+name)
		migrations++
	}
	if err := errors.Join(rows.Err(), rows.Close(), db.Close()); err != nil {
		t.Fatal(err)
	}
	paginator := s3.NewListObjectsV2Paginator(s.s3(), &s3.ListObjectsV2Input{Bucket: aws.String(s.bucket)})
	objects := 0
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, object := range page.Contents {
			lines = append(lines, fmt.Sprintf("object %s %d %s", aws.ToString(object.Key), aws.ToInt64(object.Size), aws.ToString(object.ETag)))
			objects++
		}
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return fmt.Sprintf("%s (%d keys, %d migrations, %d objects)", hex.EncodeToString(sum[:]), len(keys), migrations, objects)
}

// environment is the complete process environment of the binary. It holds no
// inherited value, so no setting of the host selects another store.
func (s *upgradeCommandSource) environment() []string {
	values := map[string]string{
		"HOME": s.home, "PATH": os.Getenv("PATH"), "TMPDIR": os.TempDir(),
		"STARPORT_DEPLOYMENT_ID":                        upgradeCommandDeployment,
		"STARPORT_SECURITY_MASTER_KEY":                  s.masterKey,
		"STARPORT_STORAGE_SQL_MODE":                     "postgres",
		"STARPORT_STORAGE_SQL_POSTGRES_URL":             s.postgresURL,
		"STARPORT_STORAGE_MODE":                         "valkey",
		"STARPORT_STORAGE_VALKEY_URL":                   fmt.Sprintf("%s/%d", s.env.valkeyURL, upgradeCommandValkeyDatabase),
		"STARPORT_FILES_BACKEND":                        "objectstore",
		"STARPORT_FILES_OBJECT_STORE_BUCKET":            s.bucket,
		"STARPORT_FILES_OBJECT_STORE_ENDPOINT":          s.env.endpoint,
		"STARPORT_FILES_OBJECT_STORE_REGION":            "us-east-1",
		"STARPORT_FILES_OBJECT_STORE_PREFIX":            "fixture",
		"STARPORT_FILES_OBJECT_STORE_ACCESS_KEY_ID":     s.env.accessKey,
		"STARPORT_FILES_OBJECT_STORE_SECRET_ACCESS_KEY": s.env.secretKey,
	}
	if timeout := os.Getenv("STARPORT_STORAGE_VALKEY_READ_TIMEOUT"); timeout != "" {
		values["STARPORT_STORAGE_VALKEY_READ_TIMEOUT"] = timeout
	}
	environment := make([]string, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		environment = append(environment, name+"="+values[name])
	}
	return environment
}

func (s *upgradeCommandSource) command(ctx context.Context, subcommand string, args ...string) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer) {
	args = append([]string{"upgrade", subcommand, "--journal", s.journal, "--key-reference", upgradeCommandKey}, args...)
	cmd := exec.CommandContext(ctx, s.env.binary, args...)
	cmd.Env = s.environment()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	return cmd, &stdout, &stderr
}

// call runs one subcommand to its exit and returns the exit code.
func (s *upgradeCommandSource) call(t *testing.T, subcommand string, args ...string) upgradeCommandOutcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd, stdout, stderr := s.command(ctx, subcommand, args...)
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("start %s: %v", subcommand, err)
	}
	return upgradeCommandOutcome{code: cmd.ProcessState.ExitCode(), stdout: stdout.String(), stderr: stderr.String()}
}

// untilFenceCloses repeats call while the fence refuses. A client of a killed
// process can stay in the server client lists for a short time.
func (s *upgradeCommandSource) untilFenceCloses(t *testing.T, call func() upgradeCommandOutcome) upgradeCommandOutcome {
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

func (s *upgradeCommandSource) runUntilFenceCloses(t *testing.T, operation string, args ...string) upgradeCommandOutcome {
	t.Helper()
	return s.untilFenceCloses(t, func() upgradeCommandOutcome {
		return s.call(t, "run", append([]string{"--operation", operation}, args...)...)
	})
}

// interruptedRun starts run in text form and kills the process with SIGKILL
// when the journal shows a running operation with between least and most done
// steps. It returns the number of done steps that the journal holds after the
// kill.
func (s *upgradeCommandSource) interruptedRun(t *testing.T, operation string, least, most int) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd, stdout, stderr := s.command(ctx, "run", "--operation", operation, "--fence-evidence", upgradeCommandEvidence)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	sum := sha256.Sum256([]byte(operation))
	progressPath := filepath.Join(s.journal, "starport-upgrade", hex.EncodeToString(sum[:]), "progress.json")
	for {
		select {
		case err := <-exited:
			t.Fatalf("run exited before the kill (%v)\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		default:
		}
		if done, running := upgradeCommandProgress(t, progressPath); running && done >= least && done <= most {
			if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			<-exited
			done, running = upgradeCommandProgress(t, progressPath)
			if !running || done < least || done > most {
				t.Fatalf("after the kill the journal shows %d done steps, running %v", done, running)
			}
			if !strings.HasPrefix(stdout.String(), "Before this upgrade, rotate the PostgreSQL and Valkey credentials") {
				t.Fatalf("run did not print the rotation notice first:\n%s", stdout)
			}
			return done
		}
		time.Sleep(time.Millisecond)
	}
}

// upgradeCommandProgress reads the journal progress. An absent or partly
// published file reads as no progress.
func upgradeCommandProgress(t *testing.T, path string) (done int, running bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false
	}
	if err != nil {
		t.Fatal(err)
	}
	var progress struct {
		Status string `json:"status"`
		Steps  []struct {
			State string `json:"state"`
		} `json:"steps"`
	}
	if json.Unmarshal(data, &progress) != nil {
		return 0, false
	}
	for _, step := range progress.Steps {
		if step.State == "done" {
			done++
		}
	}
	return done, progress.Status == string(upgrade.StatusRunning)
}
