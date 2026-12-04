---
title: Catalog source topologies
area: architecture
order: 2
summary: Select one of five catalog source topologies or the replicated central variant from four network questions.
---

A catalog source topology decides where each gateway gets its catalog. It sets the catalog egress, the freshness threshold, and the GitHub request budget of the deployment. The freshness threshold is the catalog age at which the freshness grade changes to `warn`.

## Decision questions

Answer four questions:

1. How many gateway instances leave one egress address?
2. Do the replicas reach GitHub?
3. Do the replicas reach the provider APIs?
4. Does any host inside the boundary reach the internet?

Read the table from the top. Use the first row that matches the deployment. If the answer to question 4 is no, use the air-gapped mirror. If only the answer to question 2 is no, use a central Starmap server.

## Topology table

| Topology | Catalog egress | Inference egress | `SOURCE` | `ACQUISITION_ENABLED` | Freshness threshold |
| --- | --- | --- | --- | --- | --- |
| Single Starport with direct GitHub | GitHub and providers | Providers | `public` | `true` | 6 hours |
| Starport fleet with direct GitHub | GitHub and providers | Providers | `public` | `true` | 6 hours |
| Central Starmap server with replica acquisition | Central server and providers | Providers | `starmap` | `true` | 6 hours |
| Restricted replica egress | Central server only | Providers | `starmap` | `false` | 6 hours |
| Air-gapped mirror | None | Providers inside the boundary | `file` | `false` | Transfer cadence |

Each setting name in the table has the prefix `STARPORT_CATALOG_`. Each catalog setting on this page has deployment scope. In a fleet under shared management, write the values as the next shared revision with `starport config apply`, and then restart each replica. Refer to [Change shared catalog settings](../configure/precedence.md#change-shared-catalog-settings). Under local management, set the values on every replica.

Catalog egress carries the source reads and the provider observations. Inference egress carries the client requests that the gateway sends to a provider. A topology sets the catalog egress only.

The topology does not decide when the catalog changes. Select that separately in the [update policy selector](../operate-starport/catalog-updates.md#update-policy-selector).

## Single Starport with direct GitHub

One gateway follows the public channel `catalog/v2`. The shipped defaults apply, so this topology needs no catalog setting. The gateway polls the source each hour. An unauthenticated poll counts against the GitHub budget of the egress address.

## Starport fleet with direct GitHub

Several gateways share one egress address and follow the public channel. In a shared fleet, one replica at a time holds the refresh lease. That replica reads the source and observes the providers. The other replicas follow the shared accepted head and send no GitHub request.

A shared fleet therefore counts as one poller. Each separate deployment behind the same address counts as one more poller. Every replica still needs a route to GitHub and to the providers, because any replica can take the lease.

Set `STARPORT_CATALOG_SOURCE_TOKEN` to one GitHub token for the fleet. Without a token, GitHub allows 60 requests each hour for each address. With a token, GitHub allows 5,000 requests each hour for each user. All tokens of that user share the 5,000 requests. The source sends conditional requests, and an authenticated request that gets `304 Not Modified` does not count against that primary limit. GitHub also applies secondary limits, which count points for each minute and for each endpoint. Refer to the page "Rate limits for the REST API" in the GitHub REST API documentation.

Size the fleet from the `x-ratelimit-*` response headers that GitHub returns, not from a fixed number of pollers. A changed channel adds requests, so keep capacity for publication bursts and a reserve. Starmap logs a warning when the used requests reach 80 percent of the limit. Move to a central Starmap server before the observed use comes near the limit.

## Central Starmap server with replica acquisition

One Starmap server follows GitHub and pushes each publication to the fleet. Set these values for the fleet:

```dotenv
STARPORT_CATALOG_SOURCE=starmap
STARPORT_CATALOG_SOURCE_URL=https://starmap.internal.example/api/v1
```

Supply `STARPORT_CATALOG_SOURCE_API_KEY` from a secret source. The URL must use HTTPS unless the server is on a loopback address. Refer to [Run a central Starmap server](../operate-starmap/central-server.md). The source API key is a catalog credential. It never pays a provider.

In a shared fleet, the replica that holds the refresh lease observes the providers. A separate deployment observes the providers on its own schedule. With the `require_authority` startup policy, each replica reads the authority permission from the central server each minute.

## Restricted replica egress

The central server reaches GitHub and the providers. Each replica sends catalog requests to the central server only. Each replica still sends inference requests to the providers. Set these values for the fleet:

```dotenv
STARPORT_CATALOG_ACQUISITION_ENABLED=false
STARPORT_CATALOG_ACQUISITION_SOURCES=
```

`STARPORT_CATALOG_ACQUISITION_ENABLED=false` stops scheduled acquisition only. An explicit refresh still observes the providers. The explicit empty value of `STARPORT_CATALOG_ACQUISITION_SOURCES` turns off all acquisition inputs, so no refresh observes a provider. This topology is not air-gapped, because the central server has a route to the internet.

## Air-gapped mirror

No host inside the boundary reaches the internet. A process outside the boundary reads the artifact and its verification bundle. An operator moves both files across the boundary on a schedule.

```dotenv
STARPORT_CATALOG_SOURCE=file
STARPORT_CATALOG_SOURCE_URL=/absolute/path/to/catalog-file
STARPORT_CATALOG_ACQUISITION_ENABLED=false
STARPORT_CATALOG_ACQUISITION_SOURCES=
```

The explicit empty `STARPORT_CATALOG_ACQUISITION_SOURCES=` stops the provider observations of an explicit refresh too. Refer to [Set up an air-gapped mirror](../operate-starmap/imports-and-mirrors.md#set-up-an-air-gapped-mirror).

Set the freshness threshold `STARPORT_CATALOG_SOURCE_MAX_AGE` to the transfer cadence. A late transfer changes the freshness grade to `warn` and then `critical`. The accepted head keeps every route at each grade.

## Replicated central Starmap servers

This variant applies to the three topologies with a central server. Two or more Starmap servers run behind one load balancer. Active-active operation needs a store with a refresh lease and a conditional write on the generation record.

A plain shared volume has neither property. With such a volume, run one active server and one standby. Start the standby only after the active server stops.

Each Starport keeps its own state directory. Never share `STARPORT_CATALOG_STATE_DIR` between two instances. Two instances that share it get one identity. The fleet lease refuses the second one only while the first holds the lease.

## Failure behavior

A source failure leaves the accepted head in place in every topology, and the gateway continues to route. With the `require_authority` startup policy, the gateway keeps the accepted head but refuses new requests after the authority permission expires. Refer to [Authority](../catalog-lifecycle/observations-and-authority.md#authority).

The default startup policy `prefer_source` starts on the embedded baseline. Then it adopts the source at the first successful read. The policy `require_source` stops startup when the first source read fails.

Refer to [Catalog updates](../operate-starport/catalog-updates.md) for the intervals. Refer to [Architecture targets](targets.md) for the diagram of each target.
