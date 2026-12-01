# Production status

The current storage adapters do not establish a complete production qualification.
Review these limits before using multiple replicas or enforcing strict spend budgets.

| Deployment | Current storage roles | Qualification limit |
| --- | --- | --- |
| `starport dev --ephemeral` | In-memory Badger and SQLite. Scratch catalog and upload files that the process removes at exit. | No data survives a shutdown. Persistent storage settings stop startup. |
| One persistent process (`starport dev` or `starport serve`) | Badger for KV records, SQLite for relational records, and local catalog and upload files. | Back up each required store. A KV backup alone does not restore the deployment. |
| Multiple replicas | Shared Valkey for KV records, shared PostgreSQL for relational records, and shared object storage for uploads. The fleet refuses MySQL. | Valkey alone does not share relational identity, audit records, or file bytes. A Valkey promotion can lose writes that only the old primary acknowledged. |

The fleet qualification covers Valkey 7.2.14 with PostgreSQL 16.15 as the replicated recipe.
Redis and MySQL support claims require their own compatibility evidence.
Do not infer strict budget enforcement across store loss or failover from adapter availability.
The production work must also qualify catalog authority, replica configuration, recovery, and complete request latency.

## Failover qualification

`TestFleetFailoverQualification` in `internal/app/failover_qualification_test.go` measures budgets and rate limits across one Valkey promotion and one gateway process loss.
The `Failover Qualification` job in `.github/workflows/ci.yml` runs it on each push to `main`, on the daily schedule, and on manual dispatch.
The job does not run on pull requests, and Build does not require it.
Run it locally with `make test-failover-qualification`, which needs Docker.
Each scenario writes one `FAILOVER-BOUND` line with its measured values. The job summary lists these lines.

The test starts two gateway processes, a private PostgreSQL schema, and a private Valkey primary with one synchronized replica.
Starport has no Sentinel client. The test moves the gateways to the promoted node with an endpoint redirect that closes each open connection.
The test asserts these bounds:

| Scenario | Asserted bound |
| --- | --- |
| Rate limit across a promotion | Each counter write goes through the budget recovery authority. The write checks the approved backend incarnation and the recovery epoch in the same server script. Before the redirect, the old primary enforces the limit exactly. After the redirect, the promoted node refuses each counter write, and each gateway admits nothing. The window admits exactly the limit. The promoted count does not change. Each refused request gets 503. The first command on each closed connection can get 500 from the transient store-error path, at most once for each gateway. |
| Spend budget across a promotion | Before the redirect, the approved ledger holds one record for each dispatch, and `Consumed + Reserved` stays at or below the limit of each meter. After the redirect, each gateway refuses admission and dispatches nothing. |
| Gateway loss during a stream | The other gateway continues to serve, and a restarted gateway serves. The lost attempt stays `dispatched` with no evidence and keeps its full reservation. Each attempt record decodes. For each meter, `Reserved` equals the bounds of the unsettled attempts, `Consumed` equals the settled usage, and their sum stays at or below the limit. |

The promoted node does not hold the reservations that only the old primary acknowledged.
If an operator adopts the promoted node, the fleet can spend that amount again in the same window.
The test records this amount as the post-adoption exposure. The product does not bound it.

The same exposure applies to rate-limit counters.
The promoted node does not hold the increments that only the old primary counted.
In the measured run, the limit was 20 and the promoted node held a count of 12 for the window.
After an adoption in the same window, the fleet can admit 8 more requests.
This value comes from the promoted count and the limit. The test does not adopt the promoted node, so it does not measure this value.

Rate limits and budgets share one recovery authority in a fleet.
Each rate-limit write reads the PostgreSQL recovery approval before and after the Valkey write, for each rule and each retry after a write conflict.
If the authority cannot read PostgreSQL, the gateway refuses rate-limited requests, as it refuses budget writes.
After a promotion, the first refused counter write withdraws admission for the gateway, so the gateway refuses all requests, also when no budget applies.
An operator must reconcile and approve the promoted node before the fleet admits requests again.
The latency that these reads add is not measured.

The values below come from local runs of `make test-failover-qualification` on 2026-12-01, with Docker Desktop 29.9.3 and a warm Go build cache.
The rate-limit scenario passed in a run of the full target. That run stopped at the spend-budget scenario after 494 seconds.
The other two scenarios passed in runs with `FAILOVER_SCENARIOS` set to a subset.
A CI run has not yet given a value for a cold cache.

Other work on the host kept the load average between 21 and 42 during these runs.
In six runs at that load, a gateway process did not become ready in the 90-second bound, before the first request.
The base commit passed the spend-budget scenario in one run at the same time, with the same values.

| Scenario | Measured values |
| --- | --- |
| Rate limit across a promotion | Limit 20 in a one-hour window. Before the promotion, the fleet admitted 12. Between the promotion and the redirect, the old primary admitted 8 and refused 12, so its count was 32. The promoted node kept a count of 12. After the redirect, the gateways admitted 0 of 40 requests. The fence answered 503 to 38 requests. The store-error path answered 500 to two requests. In a diagnostic run, the gateway logged `get rate-limit record: EOF` for that answer on a connection that the redirect closed. The promoted count stayed at 12. The window admitted 20, which is 0 above the limit. Before the fence, the window admitted 28, which is 8 above the limit. |
| Spend budget across a promotion | Limit 150,000,000 nano-USD. The fleet dispatched 8 requests: 3 before the promotion and 5 after it. The approved ledger held 120,036,000 nano-USD consumed and 0 reserved, so the overspend on that ledger was 0. The promoted node held 3 records and 45,013,500 nano-USD. After the redirect, all 4 requests got 503, and the upstream got no call. The post-adoption exposure was 75,022,500 nano-USD from 5 lost records. |
| Gateway loss during a stream | The other gateway served 5 requests, and the restarted gateway served 1. The lost attempt stayed `dispatched` and kept a reservation of 144,384 tokens. The token meter held 66 consumed and 144,384 reserved against a limit of 1,000,000. |

These bounds apply to one promotion with an endpoint redirect and to one process loss.
They do not qualify Sentinel, cluster mode, more than one promotion in one window, or a network partition.

Read the [deployment recipes](site/architecture/recipes.md) for the durable owners and recovery limits of each target.
Read the [operator guide](OPERATOR-GUIDE.md) for existing settings and initialization commands.
Read the [performance document](PERFORMANCE.md) for current measurement limits.
