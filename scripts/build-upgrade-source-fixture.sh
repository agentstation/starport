#!/usr/bin/env bash
# Build the v1.2.1 source fixture for the shared-upgrade plan (task SU1).
#
#   bash scripts/build-upgrade-source-fixture.sh --out DIR [--keep]
#
# The builder compiles the source release from its tag in a temporary git
# worktree and runs it against PostgreSQL, Valkey, and an S3-compatible object
# store (MinIO). scripts/upgrade_source_seed.sh writes the records through the
# release's own HTTP API. The builder then stops the gateway and dumps the
# three stores into DIR:
#
#   kv.jsonl            every Valkey key: name, type, PTTL, value (base64)
#   sql/dump.sql        pg_dump of the source database
#   sql/tables/*.json   each table as one JSON array, for review
#   objects/            every object under the file prefix, and objects.jsonl
#   manifest.json       source tag and commit, test secrets (the master key, the
#                       admin key, and the acct-alpha gateway API key), store
#                       settings, and the record count of kv.jsonl
#   seed.json           the IDs the seed created
#   stub-counts.json    the requests the provider stub served
#   projection.txt      the canonical projection, without generated IDs and times
#   prefixes.txt        the key count of each known prefix
#   fixture-digest      sha256 of projection.txt
#
# Two runs give the same fixture-digest. The raw files differ, because the
# release writes random IDs and wall-clock times. --out replaces an earlier
# fixture; it refuses any other non-empty directory.
#
# --keep leaves the stores running with the source data, so a check can read
# them live. It writes DIR/keep.env with the addresses and the stop commands.
#
# Environment (defaults in brackets):
#   UPGRADE_FIXTURE_SOURCE_TAG     [v1.2.1]
#   UPGRADE_FIXTURE_PROJECT        compose project [starport-upgrade-fixture]
#   UPGRADE_FIXTURE_POSTGRES_PORT  [55439]
#   UPGRADE_FIXTURE_VALKEY_PORT    [56399]
#   UPGRADE_FIXTURE_MINIO_PORT     [59091]; the MinIO console uses the next port
#   UPGRADE_FIXTURE_STUB_PORT      [59093]
#   UPGRADE_FIXTURE_STUB_HOST      [127.0.0.1]; the stub host in URL form, so
#                                  an IPv6 host takes brackets, as in [::1]
#   UPGRADE_FIXTURE_GATEWAY_PORT   [59094]
#   UPGRADE_FIXTURE_MINIO          a prebuilt MinIO binary; else the builder
#                                  runs scripts/build-recovery-object-store.sh
#
# The provider stub address is part of the fixture catalog, so runs with
# different ports give different digests.

set -euo pipefail

usage() {
	printf 'usage: %s --out DIR [--keep]\n' "$0" >&2
	exit 2
}

out=""
keep=0
while (($#)); do
	case $1 in
	--out)
		[[ $# -ge 2 ]] || usage
		out=$2
		shift 2
		;;
	--keep)
		keep=1
		shift
		;;
	*) usage ;;
	esac
done
[[ -n $out ]] || usage

for tool in docker git go jq curl; do
	command -v "$tool" >/dev/null || {
		printf 'build-upgrade-source-fixture: %s is required\n' "$tool" >&2
		exit 1
	}
done

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
source_tag=${UPGRADE_FIXTURE_SOURCE_TAG:-v1.2.1}
project=${UPGRADE_FIXTURE_PROJECT:-starport-upgrade-fixture}
pg_port=${UPGRADE_FIXTURE_POSTGRES_PORT:-55439}
valkey_port=${UPGRADE_FIXTURE_VALKEY_PORT:-56399}
minio_port=${UPGRADE_FIXTURE_MINIO_PORT:-59091}
minio_console_port=$((minio_port + 1))
stub_port=${UPGRADE_FIXTURE_STUB_PORT:-59093}
stub_host=${UPGRADE_FIXTURE_STUB_HOST:-127.0.0.1}
gateway_port=${UPGRADE_FIXTURE_GATEWAY_PORT:-59094}
minio_bin=${UPGRADE_FIXTURE_MINIO:-}

toolchain=$(sed -n 's/^export GOTOOLCHAIN := //p' "$repo/Makefile")
[[ -n $toolchain ]] || {
	echo 'build-upgrade-source-fixture: the Makefile names no GOTOOLCHAIN' >&2
	exit 1
}
export GOTOOLCHAIN=$toolchain GOWORK=off

# Test-only values. They protect nothing outside this fixture.
master_key=upgrade-fixture-master-key-0123456789abcdef
object_access_key=starport-test
object_secret_key=starport-local-test-only
bucket=upgrade-source
object_prefix=fixture
database=starport_upgrade_source
marker=.upgrade-source-fixture

if [[ -e $out ]]; then
	if [[ -f $out/$marker ]]; then
		rm -rf -- "$out"
	elif [[ -n $(ls -A -- "$out") ]]; then
		printf 'build-upgrade-source-fixture: %s is not empty and holds no earlier fixture\n' "$out" >&2
		exit 1
	fi
fi
mkdir -p -- "$out"
out=$(cd "$out" && pwd)
touch "$out/$marker"

work=$(mktemp -d "${TMPDIR:-/tmp}/upgrade-source-fixture.XXXXXX")
source_tree=$work/source
bin=$work/bin
compose_file=$work/compose.yml
gateway_pid=""
stub_pid=""
minio_pid=""
worktree_added=0
compose_started=0

cleanup() {
	local status=$?
	# A failed stop or wait must not end the cleanup early.
	set +e
	[[ -n $gateway_pid ]] && kill "$gateway_pid" 2>/dev/null && wait "$gateway_pid" 2>/dev/null
	[[ -n $stub_pid ]] && kill "$stub_pid" 2>/dev/null && wait "$stub_pid" 2>/dev/null
	if ((worktree_added)); then
		git -C "$repo" worktree remove --force "$source_tree" >/dev/null 2>&1 || true
	fi
	if ((status != 0)); then
		# Keep the process logs for diagnosis.
		mkdir -p "$out/logs"
		cp "$work"/*.log "$out/logs/" 2>/dev/null || true
		[[ -d $work/seed ]] && cp -R "$work/seed" "$out/logs/seed"
	fi
	if ((keep && status == 0)); then
		printf 'build-upgrade-source-fixture: stores kept; see %s/keep.env\n' "$out" >&2
		exit 0
	fi
	[[ -n $minio_pid ]] && kill "$minio_pid" 2>/dev/null && wait "$minio_pid" 2>/dev/null
	if ((compose_started)); then
		docker compose -p "$project" -f "$compose_file" down -v >/dev/null 2>&1 || true
	fi
	rm -rf -- "$work"
	exit "$status"
}
trap cleanup EXIT

step() { printf 'build-upgrade-source-fixture: %s\n' "$*" >&2; }

# wait_http URL PID SECONDS waits until URL answers with any HTTP status.
wait_http() {
	local url=$1 pid=$2 limit=$3 code
	for _ in $(seq 1 $((limit * 5))); do
		if [[ -n $pid ]] && ! kill -0 "$pid" 2>/dev/null; then
			printf 'build-upgrade-source-fixture: the process for %s exited\n' "$url" >&2
			return 1
		fi
		code=$(curl -s -o /dev/null -w '%{http_code}' "$url" || true)
		[[ $code != 000 ]] && return 0
		sleep 0.2
	done
	printf 'build-upgrade-source-fixture: %s did not answer in %s s\n' "$url" "$limit" >&2
	return 1
}

for address in "127.0.0.1:$minio_port" "127.0.0.1:$minio_console_port" "$stub_host:$stub_port" "127.0.0.1:$gateway_port"; do
	if curl -s -o /dev/null --max-time 2 "http://$address/"; then
		printf 'build-upgrade-source-fixture: address %s is already in use\n' "$address" >&2
		exit 1
	fi
done

# --- 1. The source release, built from its tag -------------------------------
step "build $source_tag"
mkdir -p "$bin"
git -C "$repo" rev-parse --verify --quiet "refs/tags/$source_tag" >/dev/null || {
	printf 'build-upgrade-source-fixture: tag %s is not in %s; run git fetch --tags\n' "$source_tag" "$repo" >&2
	exit 1
}
git -C "$repo" worktree add --detach --quiet "$source_tree" "refs/tags/$source_tag"
worktree_added=1
source_commit=$(git -C "$source_tree" rev-parse HEAD)
(cd "$source_tree" && go build -trimpath -o "$bin/starport" ./cmd/starport)

# --- 2. The fixture tool, built inside the source module ---------------------
# It links the release's own Starmap, Valkey, and S3 clients.
mkdir -p "$source_tree/.upgrade-fixture-tool"
cat >"$source_tree/.upgrade-fixture-tool/main.go" <<'GO'
// Command upgrade-fixture-tool supports scripts/build-upgrade-source-fixture.sh.
// The builder compiles it inside the temporary source-release worktree, so it
// links that release's own dependencies.
//
//	stub <addr>                                 deterministic provider upstream
//	catalog <stub-base-url> <out>               embedded catalog with a stub base URL
//	bucket <endpoint> <bucket>                  create the object store bucket
//	dump-kv <valkey-addr> <out.jsonl>           every key in database 0
//	dump-objects <endpoint> <bucket> <prefix> <dir>
//	project <fixture-dir>                       canonical projection and digest
//
// A release file, which the builder adds for some tags, can add modes and
// change the known prefixes.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/agentstation/starmap"
	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/valkey-io/valkey-go"
)

const (
	objectAccessKey = "starport-test"
	objectSecretKey = "starport-local-test-only"
	objectRegion    = "us-east-1"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "upgrade-fixture-tool:", err)
		os.Exit(1)
	}
}

// releaseModes holds the modes of the release file, if the builder added one.
var releaseModes = map[string]func(context.Context, []string) error{}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("missing mode")
	}
	if mode, ok := releaseModes[args[0]]; ok {
		return mode(ctx, args[1:])
	}
	switch mode, rest := args[0], args[1:]; {
	case mode == "stub" && len(rest) == 1:
		return serveStub(rest[0])
	case mode == "catalog" && len(rest) == 2:
		return writeCatalog(rest[0], rest[1])
	case mode == "bucket" && len(rest) == 2:
		_, err := objectClient(rest[0]).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(rest[1])})
		return err
	case mode == "dump-kv" && len(rest) == 2:
		return dumpKV(ctx, rest[0], rest[1])
	case mode == "dump-objects" && len(rest) == 4:
		return dumpObjects(ctx, rest[0], rest[1], rest[2], rest[3])
	case mode == "project" && len(rest) == 1:
		return project(rest[0])
	}
	return fmt.Errorf("unknown mode or argument count: %q", args)
}

// --- stub upstream -----------------------------------------------------------

// stub answers the deepinfra routes that the seed uses. A chat whose text
// holds "su1-fail" gets 503, which makes the gateway write a health record.
// A video whose prompt holds "finish" completes; every other video stays in
// progress, so its job slot stays outstanding.
type stub struct {
	mu     sync.Mutex
	counts map[string]int
	jobs   map[string]string
	next   int
}

func serveStub(addr string) error {
	s := &stub{counts: map[string]int{}, jobs: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /deepinfra/chat/completions", s.chat)
	mux.HandleFunc("POST /deepinfra/videos", s.submit)
	mux.HandleFunc("GET /deepinfra/videos/{id}", s.poll)
	mux.HandleFunc("GET /deepinfra/videos/{id}/content", s.content)
	mux.HandleFunc("GET /counts", s.report)
	mux.HandleFunc("/", s.other)
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	return server.ListenAndServe()
}

func (s *stub) count(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts[name]++
}

func (s *stub) chat(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("Authorization") == "" {
		s.count("chat unauthorized")
		http.Error(w, `{"error":{"message":"missing key"}}`, http.StatusUnauthorized)
		return
	}
	var request struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &request)
	if bytes.Contains(body, []byte("su1-fail")) {
		s.count("chat unavailable")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"fixture upstream unavailable"}}`))
		return
	}
	s.count("chat ok")
	writeJSON(w, map[string]any{
		"id": "chatcmpl-su1", "object": "chat.completion", "created": 1767225600, "model": request.Model,
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": "su1 fixture reply"}}},
		"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7, "total_tokens": 18},
	})
}

func (s *stub) submit(w http.ResponseWriter, r *http.Request) {
	s.count("video submit")
	var request struct {
		Prompt string `json:"prompt"`
	}
	_ = json.NewDecoder(r.Body).Decode(&request)
	s.mu.Lock()
	s.next++
	id := fmt.Sprintf("vid_su1_%d", s.next)
	status := "in_progress"
	if strings.Contains(request.Prompt, "finish") {
		status = "completed"
	}
	s.jobs[id] = status
	s.mu.Unlock()
	writeJSON(w, map[string]any{"id": id, "status": "queued"})
}

func (s *stub) poll(w http.ResponseWriter, r *http.Request) {
	s.count("video poll")
	s.mu.Lock()
	status, ok := s.jobs[r.PathValue("id")]
	s.mu.Unlock()
	if !ok {
		http.Error(w, `{"error":{"message":"no job"}}`, http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"id": r.PathValue("id"), "status": status})
}

func (s *stub) content(w http.ResponseWriter, _ *http.Request) {
	s.count("video content")
	w.Header().Set("Content-Type", "video/mp4")
	_, _ = w.Write([]byte("su1 fixture video bytes\n"))
}

func (s *stub) other(w http.ResponseWriter, r *http.Request) {
	s.count("unmatched " + r.Method + " " + r.URL.Path)
	http.Error(w, `{"error":{"message":"not served"}}`, http.StatusNotFound)
}

func (s *stub) report(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, s.counts)
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// --- catalog -----------------------------------------------------------------

// writeCatalog re-encodes the release's embedded catalog with the deepinfra
// inference base URL set to the stub. Deepinfra is the only provider that
// serves video generation, and its base URL is fixed in the catalog.
func writeCatalog(stubBase, out string) error {
	builder, err := stubBuilder(stubBase)
	if err != nil {
		return err
	}
	payload, err := catalogs.EncodeCatalogPayload(builder)
	if err != nil {
		return err
	}
	return os.WriteFile(out, payload, 0o600)
}

// stubBuilder returns the embedded catalog with the stub deepinfra base URL.
func stubBuilder(stubBase string) (*catalogs.Builder, error) {
	builder, err := starmap.EmbeddedBuilder()
	if err != nil {
		return nil, err
	}
	provider, err := builder.Provider("deepinfra")
	if err != nil {
		return nil, err
	}
	if provider.Inference == nil {
		return nil, errors.New("deepinfra has no inference descriptor")
	}
	inference := *provider.Inference
	inference.BaseURL = stubBase
	provider.Inference = &inference
	if err := builder.SetProvider(provider); err != nil {
		return nil, err
	}
	return builder, nil
}

// --- dumps -------------------------------------------------------------------

type kvRecord struct {
	Key    string `json:"key"`
	Type   string `json:"type"`
	PTTLMs int64  `json:"pttl_ms"`
	Value  []byte `json:"value"`
}

func dumpKV(ctx context.Context, addr, out string) error {
	client, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}, DisableCache: true})
	if err != nil {
		return err
	}
	defer client.Close()
	var keys []string
	cursor := uint64(0)
	for {
		entry, err := client.Do(ctx, client.B().Scan().Cursor(cursor).Count(1000).Build()).AsScanEntry()
		if err != nil {
			return err
		}
		keys = append(keys, entry.Elements...)
		if cursor = entry.Cursor; cursor == 0 {
			break
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	var buf bytes.Buffer
	for _, key := range keys {
		kind, err := client.Do(ctx, client.B().Type().Key(key).Build()).ToString()
		if err != nil {
			return err
		}
		if kind != "string" {
			return fmt.Errorf("key %q has type %s; the fixture dump reads strings only", key, kind)
		}
		value, err := client.Do(ctx, client.B().Get().Key(key).Build()).AsBytes()
		if err != nil {
			return fmt.Errorf("get %q: %w", key, err)
		}
		pttl, err := client.Do(ctx, client.B().Pttl().Key(key).Build()).AsInt64()
		if err != nil {
			return err
		}
		line, err := json.Marshal(kvRecord{Key: key, Type: kind, PTTLMs: pttl, Value: value})
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return os.WriteFile(out, buf.Bytes(), 0o600)
}

func objectClient(endpoint string) *s3.Client {
	return s3.New(s3.Options{
		Region:       objectRegion,
		Credentials:  credentials.NewStaticCredentialsProvider(objectAccessKey, objectSecretKey, ""),
		BaseEndpoint: aws.String(endpoint),
		UsePathStyle: true,
	})
}

type objectEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func dumpObjects(ctx context.Context, endpoint, bucket, prefix, dir string) error {
	client := objectClient(endpoint)
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		return err
	}
	var entries []objectEntry
	paginator := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String(prefix + "/")})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, object := range page.Contents {
			name := strings.TrimPrefix(aws.ToString(object.Key), prefix+"/")
			if name == "" || strings.Contains(name, "..") {
				return fmt.Errorf("unexpected object name %q", aws.ToString(object.Key))
			}
			result, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: object.Key})
			if err != nil {
				return err
			}
			body, err := io.ReadAll(result.Body)
			result.Body.Close()
			if err != nil {
				return err
			}
			target := filepath.Join(dir, "data", filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(target, body, 0o600); err != nil {
				return err
			}
			sum := sha256.Sum256(body)
			entries = append(entries, objectEntry{Name: name, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	var buf bytes.Buffer
	for _, entry := range entries {
		line, _ := json.Marshal(entry)
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return os.WriteFile(filepath.Join(dir, "objects.jsonl"), buf.Bytes(), 0o600)
}

// --- projection --------------------------------------------------------------

// requiredPrefixes lists every key prefix the source release writes. The
// builder fails when a prefix has no key, or when a key matches none.
var requiredPrefixes = []string{
	"account:v1:",
	"authmode:v1:",
	"batches:v1:account:",
	"catalog:runtime:lease",
	"catalog_candidate_generation:v1:",
	"catalog_generation:v1:",
	"credentials:v1:",
	"extraction:",
	"files:v1:account:",
	"identity:v1:",
	"jobs:v1:account:",
	"limits:v1:outstanding_jobs:",
	"limits:v1:stored_bytes:",
	"presets:v1:",
	"provider-health:instance:",
	"provider-latency:instance:",
	"ratelimit:v1:subject:",
	"response:",
	"usage:v1:",
}

// shapeOnly prefixes hold per-process or per-window state. Their values
// change with timing, so the projection keeps the JSON shape alone.
var shapeOnly = []string{"catalog:runtime:lease", "provider-health:instance:", "provider-latency:instance:", "ratelimit:v1:subject:"}

// The catalog generation stores its document as chunks named by their own
// digest. The document holds the acceptance time, so the chunk digests differ
// between equal runs. The projection joins the chunks in the order the
// generation record lists them and hashes the canonical document instead.
const (
	chunkPrefix      = "catalog_generation:v1:chunk:"
	generationPrefix = "catalog_generation:v1:generation:"
)

// volatileFields hold timings that differ between equal runs. The source
// release omits a zero timing, so the projection drops these fields.
var volatileFields = map[string]bool{"latency_ms": true, "routing_ms": true, "overhead_ms": true, "duration_ms": true}

var tokenRules = []struct {
	pattern *regexp.Regexp
	token   string
}{
	{regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:?\d{2})?`), "<time>"},
	{regexp.MustCompile(`STARPORT_[0-9A-Z]{20,}`), "<api-key>"},
	{regexp.MustCompile(`file-[0-9a-f]{32}`), "<file>"},
	{regexp.MustCompile(`job-[0-9a-f]{32}`), "<job>"},
	{regexp.MustCompile(`batch-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`), "<batch>"},
	{regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`), "<uuid>"},
	{regexp.MustCompile(`[A-Za-z0-9.-]+/[A-Za-z0-9]{10}-\d{6}`), "<request-id>"},
	{regexp.MustCompile(`[0-9a-f]{16,}`), "<hex>"},
}

func tokenize(text string, keepHex bool) string {
	if strings.HasPrefix(text, "0001-01-01T00:00:00") {
		return text
	}
	for _, rule := range tokenRules {
		if keepHex && rule.token == "<hex>" {
			continue
		}
		text = rule.pattern.ReplaceAllString(text, rule.token)
	}
	return text
}

func printable(text string) bool {
	if len(text) < 2 {
		return false
	}
	for _, r := range text {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

var (
	digits = regexp.MustCompile(`^\d+$`)
	// plainSegment matches a literal key word or a hex digest. Such a
	// segment is never decoded, though some of them are valid base64.
	plainSegment = regexp.MustCompile(`^[a-z_-]+$|^[0-9a-f]+$`)
)

// asciiText reports whether text is printable ASCII, which every encoded
// key segment of the source release decodes to.
func asciiText(text string) bool {
	for _, r := range text {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return text != ""
}

// keyShape decodes base64url key segments and replaces generated IDs.
func keyShape(key string) string {
	keepHex := strings.HasPrefix(key, "catalog_generation:") || strings.HasPrefix(key, "catalog_candidate_generation:")
	parts := strings.Split(key, ":")
	for i, part := range parts {
		switch {
		case digits.MatchString(part):
			parts[i] = "<n>"
		case plainSegment.MatchString(part):
			parts[i] = tokenize(part, keepHex)
		case len(part) >= 2:
			if decoded, err := base64.RawURLEncoding.DecodeString(part); err == nil && asciiText(string(decoded)) {
				parts[i] = "b64(" + tokenize(string(decoded), keepHex) + ")"
			} else {
				parts[i] = tokenize(part, keepHex)
			}
		}
	}
	return strings.Join(parts, ":")
}

func canonical(value any, shape bool, field string) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for name, item := range typed {
			if volatileFields[name] {
				continue
			}
			// AES-GCM uses a random nonce, so only the length is stable.
			if text, ok := item.(string); ok && name == "encrypted_credential" {
				sealed, err := base64.StdEncoding.DecodeString(text)
				if err != nil {
					out[name] = "<not-base64>"
				} else {
					out[name] = fmt.Sprintf("<ciphertext:%d bytes>", len(sealed))
				}
				continue
			}
			out[name] = canonical(item, shape, name)
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, canonical(item, shape, field))
		}
		return out
	case string:
		if shape {
			return "<string>"
		}
		return tokenize(typed, false)
	case json.Number:
		if shape || strings.HasSuffix(field, "_at") || field == "timestamp" {
			return "<number>"
		}
		return typed.String()
	}
	return value
}

func canonicalBytes(raw []byte, shape bool) string {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil || decoder.More() {
		text := string(raw)
		switch {
		case digits.MatchString(text):
			if shape {
				return "<number>"
			}
			return text
		case printable(text) && !shape:
			return "text:" + tokenize(text, false)
		}
		return fmt.Sprintf("bytes:%d", len(raw))
	}
	out, _ := json.Marshal(canonical(value, shape, ""))
	return string(out)
}

func hasAnyPrefix(key string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(key, prefix) })
}

// generationLine projects a catalog generation record and its document. The
// key carries the payload checksum, which is stable. A v1.2.0 key carries a
// random UUID instead, which keyShape replaces; keyShape keeps the checksum.
// The record's size and digest cover the document with its acceptance time,
// so they are dropped.
func generationLine(key string, raw []byte, chunks map[string][]byte) (string, error) {
	var record struct {
		Encoding  string   `json:"encoding"`
		ChunkSize int      `json:"chunk_size"`
		Chunks    []string `json:"chunks"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return "", fmt.Errorf("%s: %w", key, err)
	}
	var document []byte
	for _, name := range record.Chunks {
		chunk, ok := chunks[name]
		if !ok {
			return "", fmt.Errorf("%s: chunk %s is missing", key, name)
		}
		document = append(document, chunk...)
	}
	sum := sha256.Sum256([]byte(canonicalBytes(document, false)))
	return fmt.Sprintf("kv\t%s\tpersistent\t{\"encoding\":%q,\"chunk_size\":%d,\"chunks\":%d,\"document\":\"canonical-sha256:%s\"}",
		keyShape(key), record.Encoding, record.ChunkSize, len(record.Chunks), hex.EncodeToString(sum[:])), nil
}

func project(dir string) error {
	var lines []string
	counts := map[string]int{}
	var unknown []string
	seen := map[string]bool{}
	chunks := map[string][]byte{}
	generations := map[string][]byte{}
	kvFile, err := os.Open(filepath.Join(dir, "kv.jsonl"))
	if err != nil {
		return err
	}
	defer kvFile.Close()
	scanner := bufio.NewScanner(kvFile)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for scanner.Scan() {
		var record kvRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return err
		}
		matched := false
		for _, prefix := range requiredPrefixes {
			if strings.HasPrefix(record.Key, prefix) {
				counts[prefix]++
				matched = true
			}
		}
		if !matched {
			unknown = append(unknown, record.Key)
		}
		lifetime := "persistent"
		if record.PTTLMs > 0 {
			lifetime = "expiring"
		}
		var value string
		switch {
		case strings.HasPrefix(record.Key, chunkPrefix):
			chunks[strings.TrimPrefix(record.Key, chunkPrefix)] = record.Value
			value = "<chunk>"
		case strings.HasPrefix(record.Key, generationPrefix):
			generations[record.Key] = record.Value
			continue
		default:
			value = canonicalBytes(record.Value, hasAnyPrefix(record.Key, shapeOnly))
		}
		line := "kv\t" + keyShape(record.Key) + "\t" + lifetime + "\t" + value
		if strings.HasPrefix(record.Key, chunkPrefix) {
			line = "kv\t" + chunkPrefix + "<chunk>\t" + lifetime + "\t" + value
		}
		if hasAnyPrefix(record.Key, shapeOnly) {
			// The count of these keys depends on window timing, so the
			// projection keeps each distinct shape once.
			if seen[line] {
				continue
			}
			seen[line] = true
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	for key, raw := range generations {
		line, err := generationLine(key, raw, chunks)
		if err != nil {
			return err
		}
		lines = append(lines, line)
	}

	tables, err := filepath.Glob(filepath.Join(dir, "sql", "tables", "*.json"))
	if err != nil {
		return err
	}
	for _, path := range tables {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var rows []any
		if err := decoder.Decode(&rows); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		table := strings.TrimSuffix(filepath.Base(path), ".json")
		lines = append(lines, fmt.Sprintf("sql-count\t%s\t%d", table, len(rows)))
		for _, row := range rows {
			out, _ := json.Marshal(canonical(row, false, ""))
			lines = append(lines, "sql\t"+table+"\t"+string(out))
		}
	}

	objects, err := os.ReadFile(filepath.Join(dir, "objects", "objects.jsonl"))
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(objects)) {
		var entry objectEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return err
		}
		body, err := os.ReadFile(filepath.Join(dir, "objects", "data", filepath.FromSlash(entry.Name)))
		if err != nil {
			return err
		}
		var content []string
		for row := range strings.Lines(string(body)) {
			content = append(content, canonicalBytes([]byte(strings.TrimSuffix(row, "\n")), false))
		}
		// A batch output lists its lines in completion order, which varies.
		slices.Sort(content)
		sum := sha256.Sum256([]byte(strings.Join(content, "\n")))
		lines = append(lines, fmt.Sprintf("object\t%s\t%d\tcanonical-sha256:%s", tokenize(entry.Name, false), entry.Size, hex.EncodeToString(sum[:8])))
	}

	sort.Strings(lines)
	projection := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "projection.txt"), []byte(projection), 0o600); err != nil {
		return err
	}
	var report strings.Builder
	var missing []string
	for _, prefix := range requiredPrefixes {
		fmt.Fprintf(&report, "%s\t%d\n", prefix, counts[prefix])
		if counts[prefix] == 0 {
			missing = append(missing, prefix)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "prefixes.txt"), []byte(report.String()), 0o600); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(projection))
	digest := "sha256:" + hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(dir, "fixture-digest"), []byte(digest+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Println(digest)
	var problems []error
	if len(missing) > 0 {
		problems = append(problems, fmt.Errorf("fixture has no key under %s", strings.Join(missing, ", ")))
	}
	if len(unknown) > 0 {
		problems = append(problems, fmt.Errorf("fixture holds %d keys outside the known prefixes, first %q", len(unknown), unknown[0]))
	}
	return errors.Join(problems...)
}
GO
if [[ $source_tag == v1.2.0 ]]; then
	cat >"$source_tree/.upgrade-fixture-tool/release.go" <<'GO'
package main

// This file is added only for v1.2.0. That release has no catalog file
// source, so the builder commits the stub catalog to the accepted catalog
// store before the gateway starts. v1.2.0 also writes the remote catalog head
// and does not write the catalog lease or the candidate head of v1.2.1.

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentstation/starmap"
	"github.com/agentstation/starmap/pkg/catalogs"

	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/storage"
)

// remoteHeadKey is remoteCurrentGenerationKey of v1.2.0
// internal/catalog/generation_store.go. Only a remote catalog runtime writes
// it, and the builder does not run one.
const remoteHeadKey = "catalog_remote_generation:v1:current"

func init() {
	releaseModes["commit-catalog"] = commitCatalog
	requiredPrefixes = []string{
		"account:v1:",
		"authmode:v1:",
		"batches:v1:account:",
		"catalog_generation:v1:",
		"catalog_remote_generation:v1:",
		"credentials:v1:",
		"extraction:",
		"files:v1:account:",
		"identity:v1:",
		"jobs:v1:account:",
		"limits:v1:outstanding_jobs:",
		"limits:v1:stored_bytes:",
		"presets:v1:",
		"provider-health:instance:",
		"provider-latency:instance:",
		"ratelimit:v1:subject:",
		"response:",
		"usage:v1:",
	}
}

// commitCatalog takes <valkey-url> <stub-base-url>. It commits the stub
// catalog through the release's own generation store, as a catalog update
// does. Then it sets the remote head to the same generation with the
// compare-and-swap that the remote store's Commit uses: the generation ID as
// the value and no expiry. It prints the generation ID.
func commitCatalog(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("commit-catalog takes <valkey-url> <stub-base-url>, got %q", args)
	}
	builder, err := stubBuilder(args[1])
	if err != nil {
		return err
	}
	catalog, err := catalogs.NewCatalog(builder)
	if err != nil {
		return err
	}
	kv, err := storage.OpenValkey(storage.ValkeyConfig{URL: args[0], MaxRetries: 3, MinIdleConns: 1})
	if err != nil {
		return err
	}
	defer kv.Close()
	store, err := runtimecatalog.NewGenerationStore(kv)
	if err != nil {
		return err
	}
	client, err := starmap.NewContext(ctx, starmap.WithCatalogStore(store))
	if err != nil {
		return err
	}
	publication, err := client.Update(ctx, func(context.Context, *catalogs.Catalog) (*starmap.Candidate, error) {
		return starmap.NewCandidate(catalog, starmap.CandidateEvidence{})
	})
	if err != nil {
		return err
	}
	if !publication.Published || publication.GenerationID == "" {
		return errors.New("the catalog update published no generation")
	}
	if err := kv.CompareAndSwap(ctx, remoteHeadKey, nil, []byte(publication.GenerationID)); err != nil {
		return fmt.Errorf("set %s: %w", remoteHeadKey, err)
	}
	fmt.Println(publication.GenerationID)
	return nil
}
GO
fi
(cd "$source_tree" && go build -trimpath -o "$bin/fixture-tool" ./.upgrade-fixture-tool)
tool=$bin/fixture-tool

stub_base=http://$stub_host:$stub_port/deepinfra
catalog=$work/catalog.json
if [[ $source_tag != v1.2.0 ]]; then
	"$tool" catalog "$stub_base" "$catalog"
	# A fixed modification time keeps the file source's generated_at stable.
	touch -t 202601010000 "$catalog"
fi

# --- 3. Stores ---------------------------------------------------------------
step "start PostgreSQL and Valkey (compose project $project)"
cat >"$compose_file" <<YAML
services:
  postgres:
    image: ghcr.io/agentstation/fixtures/postgres@sha256:f1c3376c26f2609ab9f29f71f824103fe2fcd8ee0346485cb6122a4f93df6f94
    environment:
      POSTGRES_HOST_AUTH_METHOD: trust
      POSTGRES_DB: starport_test
    ports: ["127.0.0.1:$pg_port:5432"]
    healthcheck: {test: ["CMD", "pg_isready", "-U", "postgres", "-d", "starport_test"], interval: 2s, retries: 30}
  valkey:
    image: ghcr.io/agentstation/fixtures/valkey@sha256:9acdf6f0ae1771ea63c401e127054b2d1779227b9230dcfae37fa684610eaa4f
    ports: ["127.0.0.1:$valkey_port:6379"]
    healthcheck: {test: ["CMD", "valkey-cli", "ping"], interval: 2s, retries: 30}
YAML
compose() { docker compose -p "$project" -f "$compose_file" "$@"; }
if [[ -n $(compose ps -a -q) ]]; then
	printf 'build-upgrade-source-fixture: compose project %s already has containers\n' "$project" >&2
	exit 1
fi
compose_started=1
compose up -d --wait --quiet-pull >/dev/null
# v1.2.1 always uses Valkey database 0, so it must start empty.
keys=$(compose exec -T valkey valkey-cli -n 0 DBSIZE)
if [[ $keys != 0 ]]; then
	printf 'build-upgrade-source-fixture: Valkey database 0 of project %s holds %s keys\n' "$project" "$keys" >&2
	exit 1
fi
compose exec -T postgres psql -U postgres -qtA -v ON_ERROR_STOP=1 -c "CREATE DATABASE $database" >/dev/null

step "start MinIO"
if [[ -z $minio_bin ]]; then
	mkdir -p "$work/minio-bin"
	GOBIN=$work/minio-bin bash "$repo/scripts/build-recovery-object-store.sh" "$work/minio-evidence.txt" >/dev/null
	minio_bin=$work/minio-bin/minio
fi
mkdir -p "$work/minio-data"
MINIO_ROOT_USER=$object_access_key MINIO_ROOT_PASSWORD=$object_secret_key MINIO_BROWSER=off \
	"$minio_bin" server "$work/minio-data" --address "127.0.0.1:$minio_port" \
	--console-address "127.0.0.1:$minio_console_port" >"$work/minio.log" 2>&1 &
minio_pid=$!
wait_http "http://127.0.0.1:$minio_port/minio/health/live" "$minio_pid" 60
"$tool" bucket "http://127.0.0.1:$minio_port" "$bucket"

# --- 4. Provider stub and gateway --------------------------------------------
step "start the provider stub"
"$tool" stub "$stub_host:$stub_port" >"$work/stub.log" 2>&1 &
stub_pid=$!
wait_http "http://$stub_host:$stub_port/counts" "$stub_pid" 30

gateway_env() {
	local home=$work/home
	mkdir -p "$home"
	export HOME=$home XDG_CONFIG_HOME=$home/.config XDG_DATA_HOME=$home/.local/share \
		XDG_STATE_HOME=$home/.local/state XDG_CACHE_HOME=$home/.cache
	# Every outbound address except loopback fails, so no run reaches a network.
	export HTTPS_PROXY=http://127.0.0.1:1 HTTP_PROXY=http://127.0.0.1:1 NO_PROXY=127.0.0.1,localhost
	export STARPORT_STORAGE_MODE=valkey STARPORT_STORAGE_VALKEY_URL=redis://127.0.0.1:$valkey_port
	export STARPORT_STORAGE_SQL_MODE=postgres
	export STARPORT_STORAGE_SQL_POSTGRES_URL="postgres://postgres@127.0.0.1:$pg_port/$database?sslmode=disable"
	export STARPORT_FILES_BACKEND=objectstore STARPORT_FILES_OBJECT_STORE_BUCKET=$bucket \
		STARPORT_FILES_OBJECT_STORE_REGION=us-east-1 STARPORT_FILES_OBJECT_STORE_ENDPOINT=http://127.0.0.1:$minio_port \
		STARPORT_FILES_OBJECT_STORE_PREFIX=$object_prefix STARPORT_FILES_OBJECT_STORE_ACCESS_KEY_ID=$object_access_key \
		STARPORT_FILES_OBJECT_STORE_SECRET_ACCESS_KEY=$object_secret_key
	export STARPORT_SECURITY_MASTER_KEY=$master_key
	# v1.2.0 has no catalog source. It reads the accepted catalog from Valkey,
	# and it refreshes no catalog by default.
	if [[ $source_tag != v1.2.0 ]]; then
		export STARPORT_CATALOG_SOURCE=file STARPORT_CATALOG_SOURCE_URL=$catalog \
			STARPORT_CATALOG_ACQUISITION_ENABLED=false STARPORT_CATALOG_STARTUP_SPREAD=0s
	fi
	export STARPORT_SERVER_HOST=127.0.0.1 STARPORT_SERVER_PORT=$gateway_port
	# v1.2.1 creates teams only when an identity provider is configured. No
	# sign-in runs.
	export STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_ID=upgrade-fixture-client \
		STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_SECRET=upgrade-fixture-secret
}

step "initialize and start $source_tag"
admin_key=$(gateway_env && "$bin/starport" init --configured-storage --json 2>>"$work/init.log" | tail -n 1 | jq -er .api_key)
if [[ $source_tag == v1.2.0 ]]; then
	# The gateway reads this generation from Valkey at start.
	catalog_generation=$("$tool" commit-catalog "redis://127.0.0.1:$valkey_port" "$stub_base")
fi
(gateway_env && exec "$bin/starport" serve) >>"$work/serve.log" 2>&1 &
gateway_pid=$!
wait_http "http://127.0.0.1:$gateway_port/api/v1/models" "$gateway_pid" 60

# The gateway serves the embedded catalog until it accepts the file
# generation, and the embedded catalog names the real deepinfra address.
# v1.2.0 has no catalog status route, so the builder reads the catalog
# metadata instead.
if [[ $source_tag == v1.2.0 ]]; then
	status_path=/api/v1/catalog
	status_filter='[.. | objects | .generation_id? // empty] | first // empty'
else
	catalog_generation=sha256:$(shasum -a 256 "$catalog" | cut -d ' ' -f 1)
	status_path=/api/v1/admin/catalog/status
	status_filter='[.. | objects | .accepted?.generation_id? // empty] | first // empty'
fi
accepted=""
for _ in $(seq 1 120); do
	accepted=$(curl -s "http://127.0.0.1:$gateway_port$status_path" -H "Authorization: Bearer $admin_key" |
		jq -r "$status_filter" 2>/dev/null || true)
	[[ $accepted == "$catalog_generation" ]] && break
	sleep 1
done
if [[ $accepted != "$catalog_generation" ]]; then
	printf 'build-upgrade-source-fixture: the gateway did not accept catalog %s (accepted: %s)\n' "$catalog_generation" "${accepted:-none}" >&2
	exit 1
fi

# --- 5. Seed through the release's own API -----------------------------------
step "seed through the $source_tag API"
UPGRADE_SEED_GATEWAY=http://127.0.0.1:$gateway_port UPGRADE_SEED_ADMIN_KEY=$admin_key \
	UPGRADE_SEED_STATE=$work/seed UPGRADE_SEED_PDF=$source_tree/internal/document/testdata/pdftex.pdf \
	bash "$repo/scripts/upgrade_source_seed.sh"

# The expiring keys (rate limits, provider latency, provider health) live for
# one minute, so the dump follows the stop at once.
step "stop the gateway and dump the stores"
kill -TERM "$gateway_pid"
wait "$gateway_pid" || true
gateway_pid=""

"$tool" dump-kv "127.0.0.1:$valkey_port" "$out/kv.jsonl"

mkdir -p "$out/sql/tables"
compose exec -T postgres pg_dump -U postgres --no-owner --no-privileges "$database" >"$out/sql/dump.sql"
tables=$(compose exec -T postgres psql -U postgres -qtA -d "$database" -v ON_ERROR_STOP=1 \
	-c "SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY 1")
for table in $tables; do
	compose exec -T postgres psql -U postgres -qtA -d "$database" -v ON_ERROR_STOP=1 \
		-c "SELECT coalesce(json_agg(row_data ORDER BY row_data::text), '[]') FROM (SELECT to_jsonb(t) AS row_data FROM \"$table\" t) rows" \
		>"$out/sql/tables/$table.json"
done

"$tool" dump-objects "http://127.0.0.1:$minio_port" "$bucket" "$object_prefix" "$out/objects"

curl -sS "http://$stub_host:$stub_port/counts" | jq -S . >"$out/stub-counts.json"
kill "$stub_pid" 2>/dev/null && wait "$stub_pid" 2>/dev/null || true
stub_pid=""
# The seed sends two video submissions and at least five chats that reach
# the stub: one alpha chat (its repeat is a cache hit), one beta chat, two
# batch lines, and the final chat. The failing chat reaches it too.
jq -e '(keys | map(select(startswith("unmatched"))) | length) == 0
	and .["video submit"] == 2 and .["chat ok"] >= 5 and .["chat unavailable"] >= 1' \
	"$out/stub-counts.json" >/dev/null || {
	echo 'build-upgrade-source-fixture: the provider stub saw unexpected requests:' >&2
	cat "$out/stub-counts.json" >&2
	exit 1
}

cp "$work/seed/seed.json" "$out/seed.json"
account_key=$(<"$work/seed/account-key")
[[ -n $account_key ]] || {
	echo 'build-upgrade-source-fixture: the seed recorded no account key' >&2
	exit 1
}
# dump-kv writes one line for each record.
kv_records=$(wc -l <"$out/kv.jsonl" | tr -d ' ')
jq -n --arg tag "$source_tag" --arg commit "$source_commit" --arg toolchain "$toolchain" \
	--arg master "$master_key" --arg admin "$admin_key" --arg account "$account_key" --arg database "$database" \
	--arg bucket "$bucket" --arg prefix "$object_prefix" --arg access "$object_access_key" \
	--arg secret "$object_secret_key" --arg stub "$stub_base" --arg catalog "$catalog_generation" \
	--argjson kv_records "$kv_records" \
	--arg catalog_source "$([[ $source_tag == v1.2.0 ]] && echo store || echo file)" '{
	source: {tag: $tag, commit: $commit, go_toolchain: $toolchain},
	test_secrets: {master_key: $master, admin_key: $admin, account_key: $account,
		object_access_key_id: $access, object_secret_access_key: $secret},
	stores: {sql: {mode: "postgres", database: $database}, kv: {mode: "valkey", database: 0, records: $kv_records},
		files: {backend: "objectstore", bucket: $bucket, prefix: $prefix, region: "us-east-1"}},
	catalog: {source: $catalog_source, generation_id: $catalog, deepinfra_base_url: $stub}
}' >"$out/manifest.json"

# --- 6. Projection and digest ------------------------------------------------
digest=$("$tool" project "$out")

if ((keep)); then
	cat >"$out/keep.env" <<ENV
# The stores still hold the source data. Stop them with:
#   kill $minio_pid; docker compose -p $project -f $compose_file down -v; rm -rf $work
UPGRADE_FIXTURE_PROJECT=$project
UPGRADE_FIXTURE_COMPOSE_FILE=$compose_file
UPGRADE_FIXTURE_POSTGRES_URL=postgres://postgres@127.0.0.1:$pg_port/$database?sslmode=disable
UPGRADE_FIXTURE_VALKEY_URL=redis://127.0.0.1:$valkey_port
UPGRADE_FIXTURE_OBJECT_ENDPOINT=http://127.0.0.1:$minio_port
UPGRADE_FIXTURE_MINIO_PID=$minio_pid
UPGRADE_FIXTURE_WORK=$work
ENV
fi

printf '%s\n' "$digest"
