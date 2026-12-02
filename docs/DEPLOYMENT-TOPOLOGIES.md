# Starport deployment topologies

[Catalog source topologies](site/architecture/topologies.md) selects a
topology from four network questions and gives the settings for each one. This
page keeps the reference that the site page does not hold: the freshness
arithmetic, the GitHub request budget, the central server load, the file
source checks, and the state directory rules.

Every setting name below carries the `STARPORT_CATALOG_` prefix. The
[operator guide](OPERATOR-GUIDE.md#catalog-configuration) and the
[settings reference](site/generated/settings.md) give each default.

Each catalog setting that a topology sets has deployment scope. Under shared
management, `starport config apply` writes the complete explicit local
deployment configuration as the next shared revision, so supply every intended
value. Refer to
[Change shared catalog settings](site/configure/precedence.md#change-shared-catalog-settings).

## Freshness arithmetic

Starmap publishes to the `catalog/v2` channel every four hours at minute 17.
With the default `SOURCE_POLL_INTERVAL` of `1h`, a gateway asks its source for
a newer publication each hour. The freshness objective is six hours. A polling
hop adds one poll interval to the age. A push hop adds no interval.

The runtime grades the served catalog `warn` above `SOURCE_MAX_AGE` and
`critical` above five thirds of it. The default of six hours gives `warn` above
six hours and `critical` above ten hours. For an air-gapped mirror, set
`SOURCE_MAX_AGE` to the transfer cadence, so that a late transfer, not a broken
gateway, moves the grade.

## Pollers and the GitHub budget

Count pollers by deployment, not by replica. In a shared fleet, the replica
that holds the refresh lease reads the source and observes the providers. The
other replicas read the shared accepted head every 30 seconds and send no
source request. Each separate deployment behind one egress address adds one
poller.

GitHub allows 60 unauthenticated requests an hour for each egress address, and
a `304` answer counts against that limit. `SOURCE_TOKEN` raises the limit to
5,000 requests an hour for each token. Any replica can take the lease, so each
replica needs the token. Keep `STARTUP_SPREAD` at `15m`, so that many pollers
do not start at one moment.

The runtime reads the GitHub headers `x-ratelimit-limit`, `x-ratelimit-used`,
`x-ratelimit-remaining`, and `x-ratelimit-reset`. The status warns when `used`
passes 80 percent of `limit`.

| Pollers | 15-minute startup spread | 1-hour poll interval | 4-hour acquisition |
| --- | --- | --- | --- |
| 100 | 0.111 requests a second | 0.028 requests a second | 0.007 requests a second |
| 10,000 | 11.11 requests a second | 2.78 requests a second | 0.69 requests a second |

A published limit is not a safe threshold. The site page lists three points at
which to move to a central Starmap server. These are the reasons:

- Above 60 pollers behind one address with no token, the hourly polls pass the
  limit of 60.
- Above about 5,000 pollers that share one token, the hourly polls pass the
  token limit of 5,000.
- Above 10,000 pollers, the 15-minute spread puts 11 requests a second against
  a secondary limit of 15 requests a second. No headroom remains.

## Central server load

The central server holds one subscription for each deployment. In a shared
fleet, the replica that holds the refresh lease subscribes, and the other
replicas follow the shared head. Size the server on the deployment count and on
the burst after a new publication. The bandwidth for a given deployment count
is not yet measured.

A stream that fails three times in a row changes to a poll of the upstream
manifest, and that hop then adds one poll interval to the age. A server outage
leaves each replica on its accepted head. Read the freshness grade to find a
long outage. A `401` or a `403` answer stops the subscription until the
credential changes.

## File source checks

The `file` source reads at most 64 MiB. Starport keeps the accepted head when
the file is larger than 64 MiB, when the file does not decode, or when route
validation rejects the new generation. Starport has no trusted digest for a
`file` source. Verify the artifact and its bundle outside the boundary, and
after the transfer compare the SHA-256 digest of the file with the verified
digest. Refer to
[Set up an air-gapped mirror](site/operate-starmap/imports-and-mirrors.md#set-up-an-air-gapped-mirror).

## Replicated central servers

An active-active pair of Starmap servers needs two properties from its store:
the refresh lease, and a conditional compare-and-swap on the generation record.
The lease has a 90-second lifetime and a 30-second renewal interval, and it
carries an epoch. The epoch fences a durable commit, so a holder that lost the
lease cannot advance the head. A holder that loses the lease cancels its run
inside one renewal interval, drops the results, reports `lease_lost`, and
retries at the next phase.

A plain shared filesystem volume gives neither property, so it supports one
writer. Run one active server and one standby, and start the standby only after
the active server stops. Two servers that write one volume at the same time
corrupt the generation record.

The subscribing replica of each deployment connects through the load balancer.
A failover ends the stream, and the replica reconnects to the server that holds
the lease. The accepted head of each replica does not move during the failover.

## Private state directory

Each Starport instance keeps its own `STARPORT_CATALOG_STATE_DIR`. Do not share
it between instances. The instance identity is a hash of the seed in that
directory with the owner tuple: the product, deployment, and instance names.
`STARPORT_SCHEDULER_IDENTITY` sets an explicit identity instead. Startup holds
an exclusive lock on the directory and checks the recorded owner under that
lock:

- A second process that opens the directory while the first holds it fails
  with `another process owns this directory`.
- A process with a different owner tuple fails with a runtime directory owner
  conflict.

These checks do not stop a copy. A replica that starts from a copy of another
replica's directory, for example from a cloned volume or a disk image, has the
same seed and the same owner tuple. When it also has the same deployment and
instance names, it derives the same identity, and the lease then fences
nothing. Give each replica a new empty state directory and its own
`STARPORT_INSTANCE_ID`.

## Related documents

- [Catalog source topologies](site/architecture/topologies.md): the decision
  questions, the topology table, and the settings for each topology.
- [Catalog updates](site/operate-starport/catalog-updates.md): the intervals
  and the update policy.
- [Operator guide](OPERATOR-GUIDE.md): the catalog configuration reference.
- [Configuration example](../.env.example): common settings to copy.
- [Architecture](ARCHITECTURE.md): the concept boundaries between Starport and
  Starmap.
