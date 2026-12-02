---
title: Operate Starport
area: operate-starport
order: 0
summary: Run a Starport gateway or fleet day to day, from authentication, identity, and accounts to catalog updates, signals, and upgrades.
---

This area is for operators who keep a Starport gateway or fleet in service. It starts after the first installation and the storage selection.

## Topics in this area

1. [Authentication and the local admin token](authentication.md): the authentication mode, gateway API keys, the local admin token, and how to open the console.
2. [Identity providers and account selection](identity.md): sign-in with an identity provider, roles, cross-origin clients, and SCIM provisioning.
3. [Accounts, teams, and budgets](accounts-and-teams.md): accounts, templates, provider and model access, teams, grants, and budgets.
4. [Use the console](console.md): the console pages, the command palette, and model comparison.
5. [Catalog updates](catalog-updates.md): update controls, refresh runs, the generation pin, baseline promotion, and freshness alerts.
6. [Initialize and run a fleet](fleet.md): fleet initialization, replicas, catalog retention, and recovery after a Valkey restart or promotion.
7. [Diagnostics and observability](observability.md): startup checks, metrics, traces, usage export, the audit log, and webhooks.
8. [Upgrade and shut down](upgrades.md): graceful shutdown, the single-gateway upgrade, and the audit chain.

## Before you use the procedures

Each procedure has a verification step that you can run from a shell. The commands use two shell variables:

- `$STARPORT_URL` is the gateway address, for example `http://127.0.0.1:7827`.
- `$STARPORT_ADMIN_KEY` is a gateway API key with the `admin` scope. Refer to [Keys and roles](../start/keys-and-roles.md#use-an-admin-gateway-api-key).

A local admin token opens the console only from the gateway host or through a launch link. It is not a gateway API key.

Starport requires a gateway API key by default. Keep that default on each address that the network can reach.
