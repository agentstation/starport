---
title: Select storage for a target
area: architecture
order: 3
summary: Match each architecture target to a storage recipe, and learn the limits and the triggers that require a move.
---

Starport stores three kinds of data in three separate roles. The process count of the target decides the backend for each role.

## Storage roles

The three roles are KV records, relational records, and file bytes. Each role has a local backend and a shared backend: Badger or Valkey for KV records, SQLite or PostgreSQL for relational records, and a local directory or an S3-compatible object store for file bytes. [Storage backends](../storage/backends.md#the-three-roles) gives the records that each role holds and the setting of each role. A cache is not a storage role. Refer to [Optional caches](../storage/caches.md).

## Recipe for each target

| Target | KV | Relational | File bytes |
| --- | --- | --- | --- |
| T7 development | In-memory Badger | In-memory SQLite | Scratch directory |
| T2 persistent local | Badger | SQLite | Local directory |
| T3 one production server | Badger on a durable volume | SQLite on a durable volume | Local directory on a durable volume |
| T4 replicated | Valkey | PostgreSQL | Object store |

T5 and T6 use the recipe of T2, T3, or T4. Select it from the gateway process count.

## Shared storage rules

Starport checks the shared recipe at startup. When `STARPORT_STORAGE_MODE=valkey`, these rules apply:

- `STARPORT_STORAGE_SQL_MODE` must be `postgres`.
- `STARPORT_FILES_BACKEND` must be `objectstore`.
- `STARPORT_STORAGE_VALKEY_CLUSTER_MODE` must be `false`.

A configuration that breaks a rule stops startup with a fixed message. For example: "shared storage requires PostgreSQL for relational state and recovery approval".

Set `STARPORT_DEPLOYMENT_ID` to the same value on every replica of one deployment. A changed value selects different storage. It does not move the existing records.

## Availability limits

- One Badger directory serves one process. Do not share it between processes.
- One SQLite file serves one host. It does not synchronize between replicas.
- A local file directory serves one node. Another replica cannot read its files.
- Fleet qualification covers Valkey 7.2.14 and PostgreSQL 16.15 with failover limits. The [T4 recipe](recipes.md#t4-replicated-starport) lists the limits.
- Valkey with PostgreSQL is the qualified replicated recipe. Redis and MySQL need their own compatibility evidence.

## Durable write settings

Badger writes with `STARPORT_STORAGE_BADGER_SYNC_WRITES=true` by default for persistent configuration. A value of `false` causes a startup warning. Acknowledged writes can then disappear after a host failure.

## Triggers to move to shared storage

Move from a local recipe to the shared recipe when one of these conditions occurs:

- You need a second gateway process for capacity or for failover.
- Two hosts must serve the same keys, budgets, or uploaded files.
- You need a rolling upgrade without a full stop.

Move from T7 to T2 when you want to keep keys or records after a restart.

## Before you move

A change of `STARPORT_STORAGE_MODE` alone opens different storage. It does not copy data. Plan the move with [Move between storage modes](../storage/migration.md). To move a local deployment to the shared recipe, refer to [Local data to the shared recipe](../storage/migration.md#local-data-to-the-shared-recipe). Back up first with [Back up a stopped deployment](../storage/backup-and-restore.md#back-up-a-stopped-deployment). To open a closed shared deployment again with its stores in place, refer to [Adopt a populated deployment in place](../storage/backup-and-restore.md#adopt-a-populated-deployment-in-place).
