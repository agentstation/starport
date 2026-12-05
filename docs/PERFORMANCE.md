# Gateway overhead

The current timer measures part of chat request processing.
Its CI threshold is a component regression guard.
It does not establish complete gateway latency or a production p99 limit.

## Definition

The chat controller starts its timer after request decoding and routing-policy extraction, before routing.
Authentication, rate limits, and the preflight budget middleware precede that timer.
The router reserves budget for each selected attempt and settles it after the call.
That reservation and settlement fall inside the timer, outside the connector interval that the router subtracts.
The header samples the timer before final response encoding.

The router subtracts complete connector calls, including local work around network I/O.
Those intervals include provider delay and local connector work.
An integer-millisecond value of zero does not mean that Starport added no latency.

The timer lives in `internal/execution` (`OverheadTimer`). The header
constant and context facade live in `internal/proxy`.

## Surfaces

- Every proxied chat response carries `x-starport-overhead-ms`. On a
  streamed response the header reports the overhead at header flush.
  The usage record stores a later sample of the same partial timer.
- Usage records persist `overhead_ms` per request, and `ttft_ms` (time to
  first stream event) for streamed requests.
- The console Usage page shows overhead and TTFT columns per request.
- The console Overview shows Starport overhead p50/p99 from
  `GET /api/v1/admin/metrics` (`overhead.p50/p95/p99`, nearest-rank over
  the 24-hour sample window).
- `latency` and `overhead` in `GET /api/v1/admin/metrics` each carry
  `boundary` and `complete`. `latency.boundary` is `gateway_service`: from
  the start of the proxy service to the response or the stream end.
  `overhead.boundary` is `gateway_added`: that time minus the provider
  waits. Authentication, limits, preflight budget checks, and request
  decoding are outside both, so `complete` is `false`. The per-attempt
  budget reservation and settlement are inside both. `sample.truncated` is `true` when the
  sample holds only the newest records.
- The console labels each timing from these fields: "Gateway time, not end
  to end", "Time the gateway adds, not end to end", and " · newest requests
  only" for a truncated sample. The chat metadata line measures TTFT and
  total in the browser, from the request to the last byte, and labels them
  "Browser round trip, end to end".

## Benchmark harness

`scripts/benchmark-overhead.sh` runs `TestGatewayOverheadBenchmark`
(`internal/server/controllers/overhead_benchmark_test.go`): 200 sequential
requests through a controller test harness against
a mock upstream connector that sleeps 20 ms per call. The test reads
`x-starport-overhead-ms` from every response, computes nearest-rank p50
and p99, prints both, and fails when p99 exceeds 50 ms.

CI runs the script on every push.
A regression that exceeds this component threshold fails the build.

The measurement excludes authentication, rate limits, budgets, request decoding, final encoding, network transport to the gateway, and TLS.
The harness also has no response cache. The router subtracts complete connector intervals.
A contract test in `internal/router`
(`TestRouteWithFallbackOverheadExcludesUpstreamDelay`) separately proves a
500 ms upstream sleep leaves measured overhead under 50 ms.

## Reproduce locally

```bash
bash scripts/benchmark-overhead.sh
```

## Complete HTTP baseline

`internal/app/performance_test.go` composes the real application with persistent Badger, SQLite, and local file storage.
It enables authentication, rate limits, a key budget, usage capture, and Prometheus metrics.
The catalog and provider adapters use their production implementations.
Only the provider service uses a controlled loopback fixture.
The fixture checks the destination, credential, model, message, and output limit.

The harness compares equivalent direct and proxied requests in alternating order.
Each sample retains elapsed nanoseconds, handler completion, first byte, first content event, and per-event forwarding delay.
It subtracts only measured upstream sleep time.
It computes each paired difference before it computes percentiles.
The result still includes client and loopback transport costs.

Run the measurement with an absolute output path:

```bash
STARPORT_FULL_PATH_SAMPLES=100 \
STARPORT_FULL_PATH_REPORT=/tmp/starport-full-path.json \
  go test -count=1 -run '^TestFullPathMeasurementBaseline$' ./internal/app
```

Run the allocation benchmark:

```bash
go test -run '^$' -bench '^BenchmarkFullPathHTTP$' -benchmem ./internal/app
```

Benchmark allocations include the client and controlled provider.
Use profiles to attribute gateway allocations before making a gateway resource claim.
The normal test suite also checks authentication refusal before any provider request.

This baseline uses one tenant, one model, pooled HTTP/1.1 connections, and disabled response caching.
It excludes TLS, DNS, active maintenance loops, retries, and shared backends.
It does not establish production percentiles, cold-start performance, or performance under saturation.
The production qualification must exercise those conditions separately.

## Catalog selection

Starport builds static route candidates and definition/offering indexes before snapshot publication.
Exact-model selection copies matching candidates and applies current provider availability, latency, and caller policy.
Discovery checks disclosure policy before it copies each definition or offering.
Neither path fetches provider inventories or external secrets.

The registry reserves capacity before durable catalog acceptance.
At most four current, retained, or prepared runtime generations can occupy that capacity.
Starport refuses an update at capacity without terminating admitted requests.
Current authority permission still controls new attempts.

Run the synthetic and embedded catalog benchmarks:

```bash
go test -run '^$' -bench 'Benchmark(CatalogExactModel|EmbeddedCatalogSelection)$' -benchmem ./internal/router
```

These component benchmarks measure selection allocations and duration.
They do not qualify complete HTTP request overhead.

## Production engineering targets

The versioned [performance profile](performance-targets-v1.json) defines targets for the planned production release.
Current results do not qualify these limits.
These targets are not yet measured on dedicated runners.

| Warm request limit | Local Badger and SQLite | Three-replica Valkey and PostgreSQL |
|---|---:|---:|
| Paired added latency p50 | 0.5 ms | 1.5 ms |
| Paired added latency p95 | 1 ms | 2.5 ms |
| Paired added latency p99 | 2 ms | 4 ms |
| Paired added latency p99.9 | 5 ms | 8 ms |
| First-byte and first-token added latency p99 | 2 ms | 4 ms |
| Per-event forwarding p99 | 0.25 ms | 0.25 ms |

These limits apply to valid, warm policy and credentials, pooled connections, and disabled or missed response caches.
Fleet qualification requires store round-trip p99 at or below 0.5 ms.
Cache hits, cold loads, failure recovery, and paid auxiliary operations require separate results.
Required budget admission remains in the measured request path.
An unknown required budget still causes a retryable refusal.

The standard workload uses an 8 KiB request, 10,000 catalog routes, and 1,000 tenants.
It offers 200 ordinary requests or 50 streams per second per replica.
Each replica permits 32 concurrent requests in this workload.
Ordinary response content is 2 KiB.
Each stream contains 256 events with 64 content bytes per event.

Controlled usage fields specify 1,024 prompt tokens and 256 completion tokens.
These fields do not assert a tokenizer result for the fixture text.

Gateway allocation targets are 256 KiB and 1,500 allocations per request, plus 4 KiB and 32 allocations per content event.
Profiles must separate gateway work from the client and controlled provider.
The profile also bounds retained stream memory, heap, RSS, CPU, GC, queues, caches, generations, and cancellation.
These resource limits never permit expired credentials, stale authority, or skipped admission checks.

Qualification requires three runs per variant and at least 100,000 samples and 600 seconds per run.
At 50 streams per second, the sample floor requires at least 2,000 seconds per run.
Use open-loop load and retain raw samples, negative differences, and exact artifact identities.
Calculate differences per pair before percentiles.
Report 95% confidence intervals and require each upper bound to meet its target.
Investigate repeatable regressions above 10%, even when an absolute target passes.

The profile names the required credential, authority, cache, and connection variants.
It also names large-input, long-stream, retry, refresh, outage, saturation, slow-client, cancellation, and rotation exercises.
Native functional archive checks cover all five published archive targets.
Initial numeric qualification covers Linux x64 and ARM64, macOS ARM64, and Windows x64.
Other latency claims require a profile revision and evidence.

## Advisory fleet exchange

Shared health and latency use one background worker each. App.Run starts them.
App.Close cancels and joins them before it closes storage.
Inference callbacks update or read process memory without shared-storage calls.
Periodic publication coalesces observations without a per-request queue.

By default, each worker exchanges state every five seconds and gives an exchange two seconds.
Peer scans select at most 1,024 replica keys.
A document can contain at most 4,096 records and one MiB of encoded data.
A refresh decodes at most four MiB of accepted documents.
These bounds apply after the storage adapter returns a value.
The workers retain at most 4,096 peer records each.

The default peer lifetime is one minute. Fresh source publications renew unchanged health hints.
Expired latency hints return no measurement.
Expired health hints restore local evidence or remove the peer restriction.
Cold replicas use local state while their worker reads peers.

Local breaker transitions remain immediate during shared-storage failure.
Health publications contain local observations, so replicas do not renew each other's stale evidence.

These hints do not grant catalog permission or replace required budget and credential checks.
The callback tests establish storage isolation. They do not qualify production HTTP percentiles.


## Optional cache component measurements

Run cache read and fill measurements separately from the full HTTP benchmark:

```bash
go test -run '^$' -bench '^BenchmarkOptionalCacheWork$' -benchmem -benchtime=100ms -count=3 ./internal/app
```

The benchmark reports local hit and miss cost, model and extraction fill cost, and drops per call.
Fill measurements include caller serialization, admission, and test assertions. Allocation counts can include concurrent worker activity.
The payload sizes are 1 KiB, 256 KiB, and 4 MiB. Oversized extraction records skip serialization and report a drop.

These measurements exclude HTTP, permission checks, providers, and shared transport. They report averages, not production latency percentiles.
High fill rates can cause optional drops. This load does not estimate a deployment's cache hit ratio.


The typed discovery benchmark compares direct decoding with the removed map round trip:

```bash
go test -run '^$' -bench '^BenchmarkModelCacheDecode$' -benchmem -benchtime=100ms -count=3 ./internal/app
```

Both variants read the same production local cache. The control decodes a map, encodes it, then decodes the response type.
The direct path decodes the response type once. Neither variant qualifies HTTP latency or shared-service behavior.

## Optional cache capacity

Local cache accounting charges the retained byte-buffer capacity.
Ristretto adds its per-entry cost. These charges do not include all process
heap, cache metadata, caller encoding, or concurrent request state.

Run the concurrent component exercise:

```bash
go test -race -count=3 -run '^TestConcurrentOptionalCacheCapacity$' -v ./internal/cache
```

The exercise uses 32 callers and 4,096 keys per response, model, and extraction
cache. Each local cache has a two MiB cost limit. It checks both fill queues
during load, verifies store costs after draining, and verifies shutdown.
It reports retained heap after collection and total allocation volume.
Those measurements cover this synthetic workload, not default-size or full
gateway capacity. Production heap and RSS are not yet measured on dedicated runners.

## Stream completion

Completed stream caching reconstructs text, reasoning, and tool arguments with
per-choice string builders. The retained event and byte limits still apply
before reconstruction. EOF reconstruction and record encoding run on the caller.
Storage fill admission uses the bounded cache queue.

```bash
go test -run '^$' -bench '^BenchmarkBoundedStreamCompletion$' -benchmem -count=3 ./internal/response/cache
```

This component benchmark uses 64 events that fit the production retention limit.
It measures reconstruction alone. It excludes record encoding, cache admission,
HTTP delivery, and shared storage.

## Shared cache outage check

The real-service fault test pauses all Valkey commands for one second.
Use a disposable instance because this pause affects every client of that service:

```bash
TEST_SHARED_CACHE_FAULT_URL=valkey://127.0.0.1:6379 \
  go test -race -run '^TestSharedCachePausedServiceDeadlineAndRecovery$' -v ./internal/cache
```

The test warms an entry, issues 32 concurrent reads and optional fills during the
pause, and verifies recovery of the original entry. Cache reads must finish
before the caller's independent deadline. The test reports read-plus-fill
timings under race detection. These samples do not qualify production
percentiles, provider delivery, or a network partition.

## Default cache memory qualification

The full-size component test fills and churns the default 256 MiB response,
16 MiB model, and 16 MiB extraction budgets. It records heap after collection
and after shutdown, including metadata that cache cost counters omit.

```bash
TEST_DEFAULT_CACHE_CAPACITY=1 go test -race -run '^TestDefaultCacheMemoryBudget$' -v ./internal/cache
```

Normal runs skip this allocation-heavy check unless the operator sets that environment flag.
The acceptance verifier reports that skip as unverified. This test measures
cache memory alone. Full gateway heap, RSS, concurrent streams, and encoding
remain part of production resource qualification.

The performance profile uses the accepted 60-second authorization lifetime
and two-second revocation propagation target. Gateway authorization uses
elapsed time that includes suspend. Catalog receipts retain their own clock
contract. A clock failure blocks only operations that require that clock.
