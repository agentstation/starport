# Starport deployment topologies

[Catalog source topologies](site/architecture/topologies.md) selects a
topology from four network questions and gives the settings for each one. This
page keeps the reference that the site page does not hold. It gives the
freshness arithmetic, the sizing notes for GitHub and for a central server, the
file source checks, and the state directory rules.

Every setting name below carries the `STARPORT_CATALOG_` prefix. The
[operator guide](OPERATOR-GUIDE.md#catalog-configuration) and the
[settings reference](site/generated/settings.md) give each default.

Each catalog setting that a topology sets has deployment scope. Under shared
management, `starport config apply` writes the complete explicit local
deployment configuration as the next shared revision. Supply every intended
value. Refer to
[Change shared catalog settings](site/configure/precedence.md#change-shared-catalog-settings).

## Freshness arithmetic

Starmap publishes to the `catalog/v2` channel every four hours, at minute 17 of
the hour. With the default `SOURCE_POLL_INTERVAL` of `1h`, a gateway asks its source for
a newer publication each hour. The freshness objective is six hours. A polling
hop adds one poll interval to the age. A push hop adds no interval.

The runtime grades the served catalog `warn` above `SOURCE_MAX_AGE` and
`critical` above five thirds of it. The default of six hours gives `warn` above
six hours and `critical` above ten hours. For an air-gapped mirror, set
`SOURCE_MAX_AGE` to the transfer cadence, so that a late transfer, not a broken
gateway, moves the grade.

## Pollers and the GitHub budget

Count pollers by deployment, not by replica. In a shared fleet, the replica
that holds the refresh lease reads the source. Each separate deployment behind
one egress address adds one poller. Any replica can take the lease, so each
replica needs `SOURCE_TOKEN`. Refer to
[Starport fleet with direct GitHub](site/architecture/topologies.md#starport-fleet-with-direct-github).

GitHub limits unauthenticated requests to 60 an hour for each originating IP
address. A request with a personal access token counts against the limit of
the token's user, 5,000 requests an hour. That limit also counts the requests
that apps make for the same user. The source sends conditional requests. An
authenticated request that gets `304 Not Modified` does not count against that
primary limit. GitHub also applies secondary limits, which count points for
each minute and for each endpoint. No header reports their state.

Do not size a fleet from the published limits alone. Read the
`x-ratelimit-limit`, `x-ratelimit-used`, `x-ratelimit-remaining`, and
`x-ratelimit-reset` headers of GitHub responses to the same address or token.
Keep a reserve for the extra requests that each new publication causes. The
gateway logs `Catalog source request budget is nearly spent` when `used`
reaches 80 percent of `limit`.

## Central server load

[Central Starmap server with replica acquisition](site/architecture/topologies.md#central-starmap-server-with-replica-acquisition)
gives the settings. Size the server for these connections:

- With automatic source reads, the lease holder of a deployment opens a
  subscription. Automatic reads need no generation pin, the `automatic` source
  refresh mode, and a network mode that permits the source. The subscription
  outlives the refresh run, and a lease transfer does not close it. Plan for up
  to one open subscription for each replica of each deployment. In the
  `manual` mode, a replica opens no subscription.
- Under the `require_authority` startup policy, each replica reads its
  permission from the server every minute, except in the `offline` network
  mode. A replica without the lease reads it too.
- Each new publication causes a burst of reads.

The bandwidth for a given deployment count is not yet measured. A server
outage leaves each replica on its accepted head. Read the freshness grade to
find a long outage.

## File source checks

The `file` source reads at most 64 MiB. Starport keeps the accepted head in
these cases:

- The file is larger than 64 MiB.
- The file does not decode.
- Route validation rejects the new generation.

Starport has no trusted digest for a `file` source. Verify the artifact and its bundle outside the boundary. After
the transfer, compare the SHA-256 digest of the file with the verified digest. The Starmap
[catalog distribution trust model](https://github.com/agentstation/starmap/blob/main/docs/CATALOG_DISTRIBUTION_TRUST.md#how-an-operator-refreshes-the-root)
gives the bundle verification. Refer to
[Set up an air-gapped mirror](site/operate-starmap/imports-and-mirrors.md#set-up-an-air-gapped-mirror).

## Replicated central servers

An active-active pair of Starmap servers needs two properties from its store:
the refresh lease, and a conditional compare-and-swap on the generation record.
The lease has a 90-second lifetime and a 30-second renewal interval, and it
carries an epoch. The epoch fences a durable commit, so a holder that lost the
lease cannot advance the head. A holder that loses the lease cancels its run
inside one renewal interval, drops the results, reports `lease_lost`, and
retries at the next phase.

A plain shared filesystem volume gives the compare-and-swap: a commit takes a
file lock and checks the expected generation ID. It gives no distributed
refresh lease, so nothing fences a second server, and both servers run each
refresh. A file lock on a network filesystem can also fail to exclude another
host. Thus the volume supports one writer. Run one active server and one
standby, and start the standby only after the active server stops.

Each subscribing replica connects through the load balancer. A failover ends
the stream, and the replica connects again through the load balancer. The
accepted head of each replica does not move during the failover.

## Private state directory

Each Starport instance keeps its own `STARPORT_CATALOG_STATE_DIR`. Do not share
it between instances. The instance identity is a hash of the seed in that
directory with the owner tuple: the product, deployment, and instance names.
An explicit identity in `STARPORT_SCHEDULER_IDENTITY` replaces the hash. Startup holds
an exclusive lock on the directory and checks the recorded owner under that
lock:

- A second process that opens the directory while the first holds it fails
  with `another process owns this directory`.
- A process with a different owner tuple fails with a runtime directory owner
  conflict.

These checks do not stop a copy. A cloned volume or a disk image can give a
replica a copy of the directory of another replica. That replica has the same
seed and the same owner tuple. When it also has the same deployment and
instance names, or the same `STARPORT_SCHEDULER_IDENTITY`, it derives the same
identity. The fleet lease refuses a second process that asks for the lease
under the identity of the live holder, with `another process uses this
instance ID`. That check runs only while a holder has the lease. Give each
replica a new empty state directory, its own `STARPORT_INSTANCE_ID`, and its
own `STARPORT_SCHEDULER_IDENTITY` when you set one.

## Related documents

- [Catalog source topologies](site/architecture/topologies.md): the decision
  questions, the topology table, and the settings for each topology.
- [Catalog updates](site/operate-starport/catalog-updates.md): the intervals
  and the update policy.
- [Operator guide](OPERATOR-GUIDE.md): the catalog configuration reference.
- [Configuration example](../.env.example): common settings to copy.
- [Architecture](ARCHITECTURE.md): the concept boundaries between Starport and
  Starmap.
