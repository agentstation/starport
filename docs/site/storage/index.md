---
title: Storage
area: storage
order: 0
summary: Select the storage backends, back up and restore a stopped deployment, move between storage modes, and set the optional caches.
---

This area is for an operator who selects, protects, or changes the storage of a gateway. Starport keeps its durable state in three roles: a KV store, a SQL store, and a blob store for file bytes.

## Pages in this area

| Page | Use it to |
| --- | --- |
| [Storage backends](backends.md) | Learn the backend for each role, the file settings, the qualified service releases, and the local files of a shared deployment. |
| [Back up and restore](backup-and-restore.md) | Capture and verify a backup set, restore it, and adopt a closed shared deployment in place. |
| [Move between storage modes](migration.md) | Move the catalog runtime directory, move local data to the shared recipe, and upgrade a shared deployment. |
| [Optional caches](caches.md) | Turn the response, discovery, extraction, and semantic caches on or off, and check provider prompt caching. |

## Two recipes

The local recipe uses Badger, SQLite, and the file system. The shared recipe uses Valkey, PostgreSQL, and object storage. With Valkey, Starport refuses other SQL and file backends. Refer to [Select storage](../architecture/storage-selection.md) to select a recipe for a target.

## Back up before a change

A change of a storage setting does not copy data. Make and verify a backup before each storage change. Refer to [Back up a stopped deployment](backup-and-restore.md#back-up-a-stopped-deployment).
