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
| Rate limit across a promotion | Each node enforces the limit against its own counter. Rate-limit counters have no incarnation check. After the redirect, the promoted node therefore admits again the requests that only the old primary counted. In one window, the excess is at most the admissions that only the old primary acknowledged, and the total is at most two times the limit. |
| Spend budget across a promotion | Before the redirect, the approved ledger holds one record for each dispatch, and `Consumed + Reserved` stays at or below the limit of each meter. After the redirect, each gateway refuses admission and dispatches nothing. |
| Gateway loss during a stream | The other gateway continues to serve, and a restarted gateway serves. The lost attempt stays `dispatched` with no evidence and keeps its full reservation. Each attempt record decodes. For each meter, `Reserved` equals the bounds of the unsettled attempts, `Consumed` equals the settled usage, and their sum stays at or below the limit. |

The promoted node does not hold the reservations that only the old primary acknowledged.
If an operator adopts the promoted node, the fleet can spend that amount again in the same window.
The test records this amount as the post-adoption exposure. The product does not bound it.
These bounds apply to one promotion with an endpoint redirect and to one process loss.
They do not qualify Sentinel, cluster mode, more than one promotion in one window, or a network partition.

Read the [deployment recipes](site/architecture/recipes.md) for the durable owners and recovery limits of each target.
Read the [operator guide](OPERATOR-GUIDE.md) for existing settings and initialization commands.
Read the [performance document](PERFORMANCE.md) for current measurement limits.
