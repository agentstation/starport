package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/limits/reservation"
	"github.com/agentstation/starport/internal/ratelimit"
	"github.com/agentstation/starport/internal/server"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// failoverPostgres names the PostgreSQL server of the failover qualification.
// The application shards and the shared-store jobs do not set it, so the
// qualification runs only in its own job. Each scenario also needs Docker and
// the pinned Valkey image for a private primary and replica.
const failoverPostgres = "TEST_FAILOVER_POSTGRES_URL"

const (
	failoverKeyID     = "failover-key"
	failoverAccountID = "failover-account"
	// failoverSmallUsage settles each response at 11 tokens.
	failoverSmallUsage = `{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11,"prompt_tokens_details":{"cached_tokens":0}}`
	// failoverLargeUsage settles each response at 100,000 tokens. It stays
	// inside the catalog bound of the model, so a spend budget reaches
	// exhaustion in a small number of requests.
	failoverLargeUsage = `{"prompt_tokens":99990,"completion_tokens":10,"total_tokens":100000,"prompt_tokens_details":{"cached_tokens":0}}`
)

// failoverEndpoint is the one Valkey address that every gateway uses.
// Starport has no Sentinel client. After a promotion, an operator must move
// the configured address to the promoted node. A retarget is that redirect:
// it sends each new connection to the new node and closes each open
// connection, so no gateway keeps a session with the old primary.
type failoverEndpoint struct {
	listener net.Listener
	done     sync.WaitGroup
	mu       sync.Mutex
	target   string
	open     map[net.Conn]struct{}
	closed   bool
}

func startFailoverEndpoint(t *testing.T, target string) *failoverEndpoint {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	e := &failoverEndpoint{listener: listener, target: target, open: map[net.Conn]struct{}{}}
	e.done.Add(1)
	go e.accept()
	t.Cleanup(func() {
		_ = listener.Close()
		e.mu.Lock()
		e.closed = true
		open := e.open
		e.open = map[net.Conn]struct{}{}
		e.mu.Unlock()
		for conn := range open {
			_ = conn.Close()
		}
		e.done.Wait()
	})
	return e
}

func (e *failoverEndpoint) url() string { return "redis://" + e.listener.Addr().String() }

func (e *failoverEndpoint) accept() {
	defer e.done.Done()
	for {
		client, err := e.listener.Accept()
		if err != nil {
			return
		}
		e.done.Add(1)
		go e.relay(client)
	}
}

func (e *failoverEndpoint) relay(client net.Conn) {
	defer e.done.Done()
	e.mu.Lock()
	target := e.target
	e.mu.Unlock()
	upstream, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		_ = client.Close()
		return
	}
	e.mu.Lock()
	if e.closed || e.target != target {
		// A retarget happened during the dial. This connection must not reach the old node.
		e.mu.Unlock()
		_ = client.Close()
		_ = upstream.Close()
		return
	}
	e.open[client], e.open[upstream] = struct{}{}, struct{}{}
	e.mu.Unlock()
	copied := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(upstream, client); copied <- struct{}{} }()
	go func() { _, _ = io.Copy(client, upstream); copied <- struct{}{} }()
	<-copied
	_ = client.Close()
	_ = upstream.Close()
	<-copied
	e.mu.Lock()
	delete(e.open, client)
	delete(e.open, upstream)
	e.mu.Unlock()
}

// retarget moves new connections to target and closes every open connection.
func (e *failoverEndpoint) retarget(target string) {
	e.mu.Lock()
	e.target = target
	open := e.open
	e.open = map[net.Conn]struct{}{}
	e.mu.Unlock()
	for conn := range open {
		_ = conn.Close()
	}
}

// failoverHost returns the host and port of a Valkey URL.
func failoverHost(t *testing.T, address string) string {
	t.Helper()
	parsed, err := url.Parse(address)
	require.NoError(t, err)
	return parsed.Host
}

func TestFailoverEndpointRetargetClosesConnections(t *testing.T) {
	echo := func(prefix string) string {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = listener.Close() })
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				go func() {
					defer conn.Close()
					reader := bufio.NewReader(conn)
					for {
						line, err := reader.ReadString('\n')
						if err != nil {
							return
						}
						if _, err := io.WriteString(conn, prefix+line); err != nil {
							return
						}
					}
				}()
			}
		}()
		return listener.Addr().String()
	}
	first, second := echo("first:"), echo("second:")
	endpoint := startFailoverEndpoint(t, first)
	address := failoverHost(t, endpoint.url())
	exchange := func(conn net.Conn) (string, error) {
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return "", err
		}
		if _, err := io.WriteString(conn, "ping\n"); err != nil {
			return "", err
		}
		return bufio.NewReader(conn).ReadString('\n')
	}
	old, err := net.Dial("tcp", address)
	require.NoError(t, err)
	defer old.Close()
	reply, err := exchange(old)
	require.NoError(t, err)
	require.Equal(t, "first:ping\n", reply)

	endpoint.retarget(second)
	_, err = exchange(old)
	require.Error(t, err, "a retarget closes each connection to the old node")
	current, err := net.Dial("tcp", address)
	require.NoError(t, err)
	defer current.Close()
	reply, err = exchange(current)
	require.NoError(t, err)
	require.Equal(t, "second:ping\n", reply)
}

// failoverFleet is two gateway processes behind one Valkey endpoint, with a
// private Valkey primary, an optional synchronized replica, a per-test
// PostgreSQL schema, and a fake OpenAI upstream that counts each dispatch.
type failoverFleet struct {
	valkey     *adoptValkey
	replica    string
	replicaURL string
	endpoint   *failoverEndpoint
	input      budgetFleetInput
	cfg        *config.Config
	calls      atomic.Int64
	client     *http.Client
	gateways   [2]*budgetFleetProcess
}

func startFailoverFleet(t *testing.T, postgres string, withReplica bool, keyLimits *limits.Limits, usage string) *failoverFleet {
	t.Helper()
	fleet := &failoverFleet{client: &http.Client{Timeout: 20 * time.Second}}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-test-key" {
			t.Error("unexpected provider path or authentication")
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		var request struct {
			Stream bool `json:"stream"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		fleet.calls.Add(1)
		if request.Stream {
			// One chunk reaches the caller, then the response stays open until
			// the gateway that holds it goes away.
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"id\":\"failover-stream\",\"object\":\"chat.completion.chunk\",\"model\":\"gpt-4o-mini\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n")
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"failover-usage","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":`+usage+`}`)
	}))
	t.Cleanup(upstream.Close)

	fleet.valkey = startAdoptValkey(t)
	if withReplica {
		// The first replica attachment changes the primary's replication ID.
		// The replica therefore attaches before the fleet approves the primary.
		fleet.replica, fleet.replicaURL = fleet.valkey.replica(t)
	}
	fleet.endpoint = startFailoverEndpoint(t, failoverHost(t, fleet.valkey.url))
	fleet.input = budgetFleetInput{Valkey: fleet.endpoint.url(), Postgres: failoverSchema(t, postgres), Deployment: "failover-" + rand.Text(), Upstream: upstream.URL}
	fleet.cfg = budgetFleetConfig(t, fleet.input)
	seed, err := openStorage(fleet.cfg.RuntimeStorage())
	require.NoError(t, err)
	approveTestFleet(t, fleet.cfg, seed)
	bootstrap, err := apikey.Open(seed)
	require.NoError(t, err)
	_, err = bootstrap.Create(t.Context(), testAPIKey())
	require.NoError(t, err)
	require.NoError(t, seed.Close())
	seedFailoverFleet(t, fleet.cfg, keyLimits)
	fleet.gateways = [2]*budgetFleetProcess{startBudgetFleetProcess(t, fleet.input), startBudgetFleetProcess(t, fleet.input)}
	return fleet
}

// failoverSchema creates a private PostgreSQL schema and returns its URL.
func failoverSchema(t *testing.T, postgres string) string {
	t.Helper()
	admin, err := sqlstore.Open(config.StorageConfig{SQL: config.SQLConfig{Mode: sqlstore.TypePostgres, Postgres: config.SQLPostgresConfig{URL: postgres}}}.RuntimeSQL())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, admin.Close()) })
	name := "failover_" + strings.ToLower(rand.Text())
	schema := pgx.Identifier{name}.Sanitize()
	_, err = admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		require.NoError(t, err)
	})
	parsed, err := url.Parse(postgres)
	require.NoError(t, err)
	query := parsed.Query()
	query.Set("search_path", name)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// seedFailoverFleet creates one account without limits and one gateway key with keyLimits.
func seedFailoverFleet(t *testing.T, cfg *config.Config, keyLimits *limits.Limits) {
	t.Helper()
	var deps server.Dependencies
	application, err := New(cfg, func(options *buildOptions) {
		original := options.factories.newServer
		options.factories.newServer = func(settings *server.Config, dependencies server.Dependencies) (httpRuntime, error) {
			deps = dependencies
			return original(settings, dependencies)
		}
	})
	require.NoError(t, err)
	defer func() { require.NoError(t, application.Close(context.Background())) }()
	_, err = deps.Accounts.Create(t.Context(), account.Account{ID: failoverAccountID, Name: "Failover account", Active: true, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)
	digest := sha256.Sum256([]byte(performanceGatewayKey))
	key := testAPIKey()
	key.ID = failoverKeyID
	key.Hash = hex.EncodeToString(digest[:])
	key.AccountID = failoverAccountID
	key.Limits = keyLimits
	_, err = deps.APIKeys.Create(t.Context(), key)
	require.NoError(t, err)
}

func (f *failoverFleet) request(t *testing.T, base string) int {
	t.Helper()
	status, body, err := budgetRequest(t.Context(), &performanceFixture{gateway: &httptest.Server{URL: base}, client: f.client})
	require.NoError(t, err)
	if status != http.StatusOK {
		t.Logf("gateway %s answered %d: %s", base, status, body)
	}
	return status
}

// node opens a direct connection to one Valkey process, outside the endpoint.
func (f *failoverFleet) node(t *testing.T, address string) storage.KVStore {
	t.Helper()
	selected := f.cfg.RuntimeStorage().Valkey
	selected.URL = address
	store, err := storage.OpenValkey(selected)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	return store
}

// failoverLedger reads the budget ledger of one Valkey process with that process's own identity.
func failoverLedger(t *testing.T, store storage.KVStore) (*reservation.Repository, string) {
	t.Helper()
	provider, ok := store.(storage.IncarnationProvider)
	require.True(t, ok)
	identity, err := provider.ObserveIncarnation(t.Context())
	require.NoError(t, err)
	bound, err := provider.BindIncarnation(t.Context(), identity)
	require.NoError(t, err)
	timeBound, ok := bound.(storage.TimeBoundStore)
	require.True(t, ok)
	ledger, err := reservation.Open(timeBound)
	require.NoError(t, err)
	return ledger, identity
}

// failoverRateCount reads the stored request count of one rate-limit subject.
func failoverRateCount(t *testing.T, store storage.KVStore, subject string) int64 {
	t.Helper()
	data, err := store.Get(t.Context(), ratelimit.StoragePrefix+base64.RawURLEncoding.EncodeToString([]byte(subject)))
	if errors.Is(err, storage.ErrNotFound) {
		return 0
	}
	require.NoError(t, err)
	var record struct {
		Count int64 `json:"count"`
	}
	require.NoError(t, json.Unmarshal(data, &record))
	return record.Count
}

type failoverWindow struct {
	meter reservation.Meter
	start time.Time
}

// auditFailoverLedger decodes every attempt record on one node. It requires
// that each meter window equals the sum of its attempts: Reserved holds the
// bound of each unsettled attempt, Consumed holds the settled usage, and
// Consumed plus Reserved stays inside the limit.
func auditFailoverLedger(t *testing.T, store storage.KVStore, ledger *reservation.Repository) ([]reservation.Record, map[failoverWindow]*reservation.WindowState) {
	t.Helper()
	keys, err := store.ScanWithPrefix(t.Context(), "budget:v1:attempt:", 0)
	require.NoError(t, err)
	records := make([]reservation.Record, 0, len(keys))
	reserved, consumed, bounds := map[failoverWindow]int64{}, map[failoverWindow]int64{}, map[failoverWindow]int64{}
	for _, key := range keys {
		raw, err := store.Get(t.Context(), key)
		require.NoError(t, err)
		var record reservation.Record
		require.NoError(t, json.Unmarshal(raw, &record), "attempt record %s must decode", key)
		require.NotEmpty(t, record.Attempt.ID, "attempt record %s has no identity", key)
		require.NotEmpty(t, record.Bindings, "attempt record %s has no meter binding", key)
		for _, binding := range record.Bindings {
			window := failoverWindow{meter: binding.Rule.Meter, start: binding.Window.Start}
			bounds[window] = binding.Rule.Limit
			switch record.State {
			case reservation.Settled:
				require.NotNil(t, record.Evidence, "settled attempt %s has no evidence", record.Attempt.ID)
				if binding.Rule.Meter.Dimension == limits.DimensionTokens {
					consumed[window] += record.Evidence.Tokens
				} else {
					require.NotNil(t, record.NanoUSD, "settled attempt %s has no monetary charge", record.Attempt.ID)
					consumed[window] += *record.NanoUSD
				}
			case reservation.Canceled:
			default:
				reserved[window] += binding.Amount
			}
		}
		records = append(records, record)
	}
	windows := make(map[failoverWindow]*reservation.WindowState, len(bounds))
	for window, limit := range bounds {
		state, err := ledger.Window(t.Context(), window.meter, window.start)
		require.NoError(t, err)
		require.False(t, state.Overflow, "%v", window.meter)
		require.Equal(t, reserved[window], state.Reserved, "%v reserved capacity must equal its unsettled attempts", window.meter)
		require.Equal(t, consumed[window], state.Consumed-state.SeedConsumed, "%v consumption must equal its settled attempts", window.meter)
		require.LessOrEqual(t, state.Consumed+state.Reserved, limit, "%v must stay inside its limit", window.meter)
		windows[window] = state
	}
	return records, windows
}

// TestFleetFailoverQualification measures budget and rate-limit bounds across a
// Valkey promotion and a gateway process loss. Each scenario logs one
// FAILOVER-BOUND line with the measured values.
func TestFleetFailoverQualification(t *testing.T) {
	postgres := os.Getenv(failoverPostgres)
	if postgres == "" {
		t.Skip("UNVERIFIED: " + failoverPostgres + " is required")
	}
	// A requested qualification fails without its private Valkey processes.
	// A skip would report a pass that measured nothing.
	docker, err := exec.LookPath("docker")
	require.NoError(t, err, "the failover qualification needs Docker")
	inspect, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(inspect, docker, "image", "inspect", adoptValkeyImage).CombinedOutput() // #nosec G204 -- The test selects a fixed image.
	require.NoError(t, err, "the failover qualification needs the pinned Valkey image: %s", bytes.TrimSpace(output))

	t.Run("rate-limit", func(t *testing.T) {
		const (
			limit   = 20
			control = 12
		)
		fleet := startFailoverFleet(t, postgres, true, &limits.Limits{Requests: &limits.RequestLimit{Limit: limit, WindowSeconds: 3600}}, failoverSmallUsage)
		started := time.Now()
		subject := "api_key:" + failoverKeyID
		for i := range control {
			require.Equal(t, http.StatusOK, fleet.request(t, fleet.gateways[i%2].base))
		}
		require.EqualValues(t, control, fleet.calls.Load())

		// Promotion: the replica holds every write so far and becomes a primary.
		// The endpoint still reaches the old primary, which stays writable.
		fleet.valkey.promote(t, fleet.replica)
		splitAdmitted := 0
		for i := range limit {
			if fleet.request(t, fleet.gateways[i%2].base) == http.StatusOK {
				splitAdmitted++
			}
		}
		require.Equal(t, limit-control, splitAdmitted, "the old primary enforces the limit exactly")
		old, promoted := fleet.node(t, fleet.valkey.url), fleet.node(t, fleet.replicaURL)
		oldCount, promotedCount := failoverRateCount(t, old, subject), failoverRateCount(t, promoted, subject)
		require.EqualValues(t, control+limit, oldCount)
		require.EqualValues(t, control, promotedCount, "the fixture must reproduce writes that only the old primary acknowledged")
		beforeRedirect := fleet.calls.Load()

		fleet.endpoint.retarget(failoverHost(t, fleet.replicaURL))
		statuses := map[int]int{}
		for i := range 2 * limit {
			statuses[fleet.request(t, fleet.gateways[i%2].base)]++
		}
		afterRedirect := fleet.calls.Load() - beforeRedirect
		total := fleet.calls.Load()
		overAdmitted := max(0, total-limit)
		t.Logf("FAILOVER-BOUND scenario=rate-limit limit=%d control_admitted=%d split_admitted=%d old_primary_count=%d promoted_count=%d after_redirect_admitted=%d after_redirect_statuses=%v total_dispatched=%d over_admitted=%d",
			limit, control, splitAdmitted, oldCount, promotedCount, afterRedirect, statuses, total, overAdmitted)

		require.Less(t, time.Since(started), time.Hour, "the scenario must stay inside one rate-limit window")
		// Each counter write checks the approved incarnation in the same script.
		// The promoted node has another identity, so it refuses each write.
		require.Zero(t, afterRedirect, "a gateway bound to the old identity admits nothing on the promoted node")
		// The redirect closes each pooled connection. The first command on a closed
		// connection can fail as a transient store error before it reaches the fence.
		require.Equal(t, 2*limit, statuses[http.StatusServiceUnavailable]+statuses[http.StatusInternalServerError], "each request gets a fence refusal or a transient store error")
		require.LessOrEqual(t, statuses[http.StatusInternalServerError], len(fleet.gateways), "at most one transient store error for each gateway connection")
		require.EqualValues(t, control, failoverRateCount(t, promoted, subject), "refused requests leave no increment on the promoted node")
		require.Zero(t, overAdmitted, "the window admits no request above the limit")
		require.EqualValues(t, limit, total, "the fleet admits exactly the limit in one window")
	})

	t.Run("spend-budget", func(t *testing.T) {
		const control = 3
		keyLimits := &limits.Limits{
			Spend:  &limits.Budget{Limit: 150_000_000, Interval: limits.IntervalDay},
			Tokens: &limits.Budget{Limit: 100_000_000, Interval: limits.IntervalDay},
		}
		fleet := startFailoverFleet(t, postgres, true, keyLimits, failoverLargeUsage)
		for i := range control {
			require.Equal(t, http.StatusOK, fleet.request(t, fleet.gateways[i%2].base), "the spend budget must admit the control requests")
		}

		fleet.valkey.promote(t, fleet.replica)
		splitAdmitted, refusal := 0, 0
		for i := 0; refusal == 0; i++ {
			require.Less(t, i, 200, "the spend budget must refuse a request")
			switch status := fleet.request(t, fleet.gateways[i%2].base); status {
			case http.StatusOK:
				splitAdmitted++
			default:
				refusal = status
			}
		}
		require.Equal(t, http.StatusPaymentRequired, refusal, "the old primary refuses with an exhausted budget")
		require.Positive(t, splitAdmitted, "the fixture must admit requests that only the old primary acknowledges")
		dispatched := fleet.calls.Load()
		require.EqualValues(t, control+splitAdmitted, dispatched)

		old, promoted := fleet.node(t, fleet.valkey.url), fleet.node(t, fleet.replicaURL)
		oldLedger, oldID := failoverLedger(t, old)
		promotedLedger, promotedID := failoverLedger(t, promoted)
		require.NotEqual(t, oldID, promotedID, "promotion changes the native identity")
		oldRecords, oldWindows := auditFailoverLedger(t, old, oldLedger)
		require.Len(t, oldRecords, int(dispatched), "each dispatch holds one record on the approved ledger")
		for _, record := range oldRecords {
			require.Equal(t, reservation.Settled, record.State)
		}
		promotedRecords, promotedWindows := auditFailoverLedger(t, promoted, promotedLedger)
		require.Len(t, promotedRecords, control, "the fixture must reproduce writes that only the old primary acknowledged")

		fleet.endpoint.retarget(failoverHost(t, fleet.replicaURL))
		statuses := map[int]int{}
		for i := range 4 {
			status := fleet.request(t, fleet.gateways[i%2].base)
			require.NotEqual(t, http.StatusOK, status, "a gateway bound to the old identity must refuse admission")
			statuses[status]++
		}
		require.Equal(t, dispatched, fleet.calls.Load(), "no dispatch after the redirect to the promoted node")
		afterRecords, _ := auditFailoverLedger(t, promoted, promotedLedger)
		require.Len(t, afterRecords, control, "refused requests leave no reservation on the promoted node")

		var spend reservation.Meter
		var oldSpend, promotedSpend *reservation.WindowState
		for window, state := range oldWindows {
			if window.meter.Dimension == limits.DimensionSpend {
				spend, oldSpend, promotedSpend = window.meter, state, promotedWindows[window]
			}
		}
		require.NotNil(t, oldSpend)
		require.NotNil(t, promotedSpend)
		require.LessOrEqual(t, promotedSpend.Consumed, oldSpend.Consumed)
		t.Logf("FAILOVER-BOUND scenario=spend-budget meter=%s/%s spend_limit_nano_usd=%d control_admitted=%d split_admitted=%d dispatched=%d old_ledger_consumed=%d old_ledger_reserved=%d promoted_ledger_consumed=%d after_redirect_statuses=%v overspend_on_approved_ledger=%d post_adoption_exposure_nano_usd=%d lost_records=%d",
			spend.Scope, spend.Holder, keyLimits.Spend.Limit, control, splitAdmitted, dispatched, oldSpend.Consumed, oldSpend.Reserved, promotedSpend.Consumed, statuses,
			max(0, oldSpend.Consumed-keyLimits.Spend.Limit), oldSpend.Consumed-promotedSpend.Consumed, len(oldRecords)-len(promotedRecords))
	})

	t.Run("replica-loss", func(t *testing.T) {
		keyLimits := &limits.Limits{
			Spend:  &limits.Budget{Limit: 1_000_000_000, Interval: limits.IntervalDay},
			Tokens: &limits.Budget{Limit: 1_000_000, Interval: limits.IntervalDay},
		}
		fleet := startFailoverFleet(t, postgres, false, keyLimits, failoverSmallUsage)
		first, second := fleet.gateways[0], fleet.gateways[1]
		store := fleet.node(t, fleet.valkey.url)
		ledger, _ := failoverLedger(t, store)

		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, first.base+"/v1/chat/completions",
			strings.NewReader(`{"model":"openai/gpt-4o-mini","stream":true,"max_tokens":32,"messages":[{"role":"user","content":"Hello"}]}`))
		require.NoError(t, err)
		request.Header.Set("Authorization", "Bearer "+performanceGatewayKey)
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		require.Equal(t, http.StatusOK, response.StatusCode)
		line, err := bufio.NewReader(response.Body).ReadString('\n')
		require.NoError(t, err, "the first stream chunk must reach the caller")
		require.True(t, strings.HasPrefix(line, "data:"), line)
		records, _ := auditFailoverLedger(t, store, ledger)
		require.Len(t, records, 1)
		require.Equal(t, reservation.Dispatched, records[0].State)
		killed := records[0].Attempt.ID

		first.stop()
		_, _ = io.Copy(io.Discard, response.Body)
		const served = 5
		for range served {
			require.Equal(t, http.StatusOK, fleet.request(t, second.base), "the surviving gateway keeps serving")
		}
		replacement := startBudgetFleetProcess(t, fleet.input)
		require.Equal(t, http.StatusOK, fleet.request(t, replacement.base), "a restarted gateway serves")
		require.EqualValues(t, served+2, fleet.calls.Load())

		records, windows := auditFailoverLedger(t, store, ledger)
		require.Len(t, records, served+2)
		var retained int64
		for _, record := range records {
			if record.Attempt.ID == killed {
				require.Equal(t, reservation.Dispatched, record.State, "process loss cannot settle or refund a dispatched attempt")
				require.Nil(t, record.Evidence)
				for _, binding := range record.Bindings {
					if binding.Rule.Meter.Dimension == limits.DimensionTokens {
						retained = binding.Amount
					}
				}
				continue
			}
			require.Equal(t, reservation.Settled, record.State)
			require.EqualValues(t, 11, record.Evidence.Tokens)
		}
		require.Positive(t, retained)
		var tokens *reservation.WindowState
		for window, state := range windows {
			if window.meter.Dimension == limits.DimensionTokens {
				tokens = state
			}
		}
		require.NotNil(t, tokens)
		t.Logf("FAILOVER-BOUND scenario=replica-loss served_after_loss=%d restarted_served=1 killed_attempt_state=%s retained_token_reservation=%d token_consumed=%d token_reserved=%d token_limit=%d",
			served, reservation.Dispatched, retained, tokens.Consumed, tokens.Reserved, keyLimits.Tokens.Limit)
	})
}
