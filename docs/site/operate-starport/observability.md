---
title: Diagnostics and observability
area: operate-starport
order: 7
summary: Inspect a gateway before it starts, read its metrics, traces, usage export, audit log, and webhook state, and prove that each signal arrives.
---

Starport gives operators read-only startup checks and five runtime signals. No signal carries a credential value, an account in a metric label, or prompt content.

Each `curl` command on this page that reads an admin route needs an admin gateway API key in `$STARPORT_ADMIN_KEY`. Refer to [Keys and roles](../start/keys-and-roles.md#use-an-admin-gateway-api-key). `$STARPORT_URL` is the gateway address, for example `http://127.0.0.1:7827`.

## Startup inspection commands

Run these commands before you start the server. They change no state.

| Command | Reports |
| --- | --- |
| `starport doctor --probe --json` | Each failed startup check. It opens configured storage in read-only mode. |
| `starport config validate` | Configuration errors |
| `starport config show` | The environment and file configuration of this process, with secrets redacted. Refer to [Inspect the configuration](../configure/index.md#inspect-the-configuration). |
| `starport config paths --files --inspect --json` | Each managed file and its recovery policy |
| `starport config effective` | Each catalog setting with its authority, origin, and revision |

The doctor output keeps secret values redacted. Common messages and corrections are in [Resource failures](../troubleshoot/resource-failures.md).

## Metrics

`GET /metrics` serves a Prometheus scrape. `STARPORT_TELEMETRY_METRICS` controls access.

| Value | Effect |
| --- | --- |
| `on` | The default. The scrape needs no credential. |
| `admin` | The scrape needs a gateway API key with the `admin` scope. |
| `off` | The route does not exist. |

Each metric name starts with `starport_`. Labels name the protocol, operation, provider, model, and outcome. Labels never carry an account or a key. These counters show lost signals and cost faults.

| Counter | Counts |
| --- | --- |
| `starport_budget_refusals_total` | Refusals of a budget that is used up. The label `scope` is `account`, `key`, or `team`. The label `dimension` is `spend` or `token`. |
| `starport_usage_export_dropped_total` | Usage records that the export sink dropped |
| `starport_webhook_dead_letters_total` | Webhook events that Starport did not deliver |
| `starport_provider_cost_mismatches_total` | Calls where the provider-reported cost differs from the Starport cost by more than 1%. The labels are `provider` and `model`. Refer to [Provider-reported cost](#provider-reported-cost). |

## Traces

Starport exports OpenTelemetry traces over OTLP HTTP. Tracing is off until you set `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` or `OTEL_EXPORTER_OTLP_ENDPOINT`. Each variable alone turns on the export. `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` wins when you set both. You can set either variable in the process environment or in the configuration file. Starport sends spans to the `/v1/traces` path below the `OTEL_EXPORTER_OTLP_ENDPOINT` URL, and it uses the `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` URL as is. The service name is always `starport`. Starport samples each trace that has no parent, and it follows the sampling decision of an inbound parent.

One chat request makes the spans `starport.request`, `starport.route_plan`, `starport.attempt`, and `starport.provider_call`. An inbound W3C `traceparent` header continues the trace of the caller.

## Usage export

`STARPORT_TELEMETRY_USAGE_EXPORT` streams each finished usage record. An `http://` or `https://` value posts NDJSON batches. Another value is a file path. Starport appends NDJSON lines to the file and makes it with mode `0600`. The sink never stops a request.

The sink writes its buffer each 5 seconds and holds at most 10,000 records. Each batch gets three post attempts in total. After the third failure, the batch drops, and `starport_usage_export_dropped_total` increases. The durable store keeps each record.

`GET /api/v1/activity/export` streams the records of the caller key with the `activity:read` scope. `GET /api/v1/admin/activity/export` streams the records of each key with the `admin` or `admin:read` scope. The default format is NDJSON. Add `format=csv` for CSV. Both routes accept the filters `since` and `until` (RFC 3339 times), `model`, `provider`, `status`, `request_id`, and `guardrail`. The admin route also accepts `key_id`.

### Provider-reported cost

Some providers state their own cost of a call in the `estimated_cost` field of the usage object. Starport keeps that figure in the usage record as `provider_reported_cost`, with `nano_usd` and `currency`. The figure is audit data. The `cost` field stays the bill, and the provider figure changes no budget or spend limit. A caller never sees the figure in a response body or a header.

A record has no `provider_reported_cost` when the provider stated no cost, when the value is not a non-negative decimal, and on a cache hit. The CSV export writes the figure in the columns `provider_reported_cost_nano_usd` and `provider_reported_cost_currency`, and leaves them empty when the record has no figure. The request detail in the console shows it as **Provider-reported cost**.

Starport compares the figure with its own cost of the same provider call. The cost of a document read is not part of that call. A difference of more than 1% of the Starport cost is a mismatch. When the Starport cost is 0, each provider figure above 0 is a mismatch. A record without a Starport cost is not compared. Each mismatch increases `starport_provider_cost_mismatches_total` and writes one warning log line. The line holds `request_id`, `provider`, `model`, `starport_cost_nano_usd`, and `provider_reported_cost_nano_usd`. A mismatch usually shows a wrong catalog price or a wrong billing rule for the model.

## Audit log

Each admin change makes one durable record. The record has the actor, the target, the outcome, the `request_id`, the source address, and the User-Agent. It never holds a credential value. Read the log with `GET /api/v1/admin/audit`. `STARPORT_AUDIT_RETENTION` sets the retention window. The default is `9600h`, which is 400 days.

The log is tamper-evident, not tamper-proof. Each record holds a `seq`, the hash of the record before it, and its own SHA-256 hash. `starport audit verify` and `GET /api/v1/admin/audit/verify` report the first broken `seq`. `GET /api/v1/admin/audit/export` streams the records with their hashes as NDJSON. A database owner can rewrite the whole chain, so store the `audit.recorded` webhook events outside the database host.

## Webhooks

Webhooks are off until `STARPORT_EVENTS_WEBHOOK_URLS` names one or more receivers, separated by commas. `STARPORT_EVENTS_WEBHOOK_SECRET` signs each delivery. Set the secret with each receiver, because an empty secret authenticates nothing. `GET /api/v1/admin/webhooks` shows the receivers, the event types, the queue depth, and the dead letter count.

The event types are `budget.exhausted`, `job.completed`, `job.failed`, `job.cancelled`, `provider.health.changed`, `key.created`, `key.deleted`, and `audit.recorded`. Each delivery is one JSON envelope:

```json
{
  "id": "evt-<32-hex-digits>",
  "type": "key.created",
  "time": "2026-12-01T00:00:00Z",
  "data": {"key_id": "<key-id>", "name": "<key-name>"}
}
```

For most event types, the `data` object holds identifiers, scopes, and states only. The `data` object of `audit.recorded` is a copy of one audit record. Each value is a string:

| Field | Value |
| --- | --- |
| `id`, `seq` | The record ID and its position in the audit chain |
| `time` | The time of the change, in RFC 3339 format |
| `actor`, `action`, `subject`, `outcome` | Who made the change, the action, its target, and `ok` or `error` |
| `request_id` | The request ID of the change |
| `source_ip`, `user_agent` | The client address and the `User-Agent` header of the request |
| `prev_hash`, `hash`, `chain_version` | The hash of the record before it, the hash of this record, and the chain format version |

The client address and the `User-Agent` value identify a person or a device. Protect the receiver of `audit.recorded` events as you protect the audit log. No `data` object holds a provider credential, a gateway API key, or prompt or response content.

Each delivery has the header `X-Starport-Signature: sha256=<hex>`. The value is the lowercase hex HMAC-SHA256 of the raw request body, with the secret as the key. The signature has no timestamp. Compute it over the bytes that you received, before you parse the JSON, and compare it with a constant-time comparison.

Delivery is asynchronous and never blocks a request. Each event gets three attempts for each receiver, with a backoff that starts at 250 ms and doubles. Each attempt has a 10-second timeout. The queue holds at most 1,000 events. An event that uses all of its attempts, or that arrives at a full queue, drops and increases `starport_webhook_dead_letters_total`. Starport has no test event and does not send a dropped event again.

## Check the signals of a running gateway

**Audience:** An operator who connects a gateway to a monitoring system.

**Before you start:**

- Set `STARPORT_TELEMETRY_USAGE_EXPORT` to a file path, for example `/var/lib/starport/usage.ndjson`. This procedure uses the file in `$USAGE_FILE`.
- Set `OTEL_EXPORTER_OTLP_ENDPOINT` to the address of your OpenTelemetry collector.
- Set `STARPORT_EVENTS_WEBHOOK_URLS` and `STARPORT_EVENTS_WEBHOOK_SECRET`. Use a receiver that keeps the raw body and the `X-Starport-Signature` header of each delivery.
- Get a gateway API key with the `chat:write` scope in `$STARPORT_API_KEY`.
- Choose a model that a provider credential can serve, in `$MODEL`.

**Steps:**

1. Run `starport doctor --probe --json` on the gateway host, and then start the gateway.
2. Read the scrape and the webhook state.
3. Send one chat request with your own request ID and your own W3C `traceparent` header. The trace ID has 32 hex digits, and the parent span ID has 16 hex digits. The prompt includes the request ID, so the response cache cannot answer it.
4. Create a gateway API key with one narrow scope to make a `key.created` event. Make sure that the response has a key ID, and then delete the key.

Each check prints a `FAIL` line and returns a nonzero status when its outcome is wrong:

```bash
rm -f webhooks.json chat.json chat-headers.txt key.json
[ "$(curl -fsS "$STARPORT_URL/metrics" | grep -c '^starport_')" -gt 0 ] \
  || { echo "FAIL: the scrape has no starport_ metric"; false; }
curl --fail-with-body -sS -o webhooks.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/webhooks" \
  && jq '{configured, queue, dead_letters}' webhooks.json \
  && jq -e '.configured == true and .dead_letters == 0' webhooks.json \
  || { echo "FAIL: no webhook receiver is configured, or a delivery is a dead letter"; false; }

REQUEST_ID="signals-$(date +%s)-$RANDOM"
TRACE_ID=$(openssl rand -hex 16)
PARENT_ID=$(openssl rand -hex 8)
curl --fail-with-body -sS -D chat-headers.txt -o chat.json "$STARPORT_URL/v1/chat/completions" \
  -H "Authorization: Bearer $STARPORT_API_KEY" -H "Content-Type: application/json" \
  -H "X-Request-Id: $REQUEST_ID" \
  -H "traceparent: 00-$TRACE_ID-$PARENT_ID-01" \
  -d "{\"model\":\"$MODEL\",\"messages\":[{\"role\":\"user\",\"content\":\"Reply with one word. Check $REQUEST_ID.\"}]}" \
  && jq -e '.model' chat.json \
  && ! grep -qi '^x-cache: *hit' chat-headers.txt \
  && echo "request $REQUEST_ID trace $TRACE_ID" \
  || { echo "FAIL: the chat request failed, or the cache answered it"; false; }

KEY_ID=$(curl --fail-with-body -sS -o key.json -X POST "$STARPORT_URL/api/v1/admin/keys" \
    -H "Authorization: Bearer $STARPORT_ADMIN_KEY" -H "Content-Type: application/json" \
    -d '{"name":"webhook-check","scopes":["models:read"]}' \
  && jq -er '.key.id | select(length > 0)' key.json) \
  && echo "created $KEY_ID" \
  && curl --fail-with-body -sS -o /dev/null -X DELETE "$STARPORT_URL/api/v1/admin/keys/$KEY_ID" \
    -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  && echo "deleted $KEY_ID" \
  || { echo "FAIL: the key step failed; read key.json"; false; }
```

**Expected result:** The scrape count is more than zero. The webhook state shows `"configured": true` and `"dead_letters": 0`. The chat request returns a model, and its headers have no `X-Cache: HIT`. The key step shows `created` and `deleted` with a key ID. No line starts with `FAIL`. A key with no scope is not valid, and its request gets `400` and makes no `key.created` event.

**Verification:**

1. Find the sink line and the activity export row of your request ID. Starport writes the durable record in the background, so the loop reads the export up to 10 times, with 1 second between reads:

   ```bash
   sleep 6
   jq -ce --arg id "$REQUEST_ID" 'select(.request_id == $id) | {request_id, model_used, provider, status}' "$USAGE_FILE" \
     || { echo "FAIL: the sink file has no line for $REQUEST_ID"; false; }
   rm -f export.ndjson
   for attempt in 1 2 3 4 5 6 7 8 9 10; do
     curl --fail-with-body -sS -o export.ndjson -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
       "$STARPORT_URL/api/v1/admin/activity/export?request_id=$REQUEST_ID" \
       && [ -s export.ndjson ] && break
     sleep 1
   done
   jq -se --arg id "$REQUEST_ID" 'length > 0 and all(.[]; .request_id == $id)' export.ndjson > /dev/null \
     && jq -c '{request_id, model_used, provider, status}' export.ndjson \
     || { echo "FAIL: the activity export has no row for $REQUEST_ID; read export.ndjson"; false; }
   ```

   Each command prints one line with your request ID. The two lines are the same. A `FAIL` line names the check that did not pass.

2. In your trace backend, find the trace with the ID `$TRACE_ID`. It has the span `starport.request` of the service `starport`, with the parent span `$PARENT_ID`. The spans `starport.route_plan`, `starport.attempt`, and `starport.provider_call` are below `starport.request`. An exact cache hit sends no request to a chat provider. A moderation guardrail and a semantic cache lookup send their own requests. Thus the trace of a cache hit can have these spans.

3. At the receiver, find the `key.created` delivery. Its `data.key_id` is `$KEY_ID`. Save its raw body in `body.json` and its header value in `$SIGNATURE`. Then compute the signature:

   ```bash
   EXPECTED="sha256=$(openssl dgst -sha256 -hmac "$STARPORT_EVENTS_WEBHOOK_SECRET" -hex < body.json | sed 's/^.*= //')"
   echo "computed: $EXPECTED"
   echo "received: $SIGNATURE"
   [ "$EXPECTED" = "$SIGNATURE" ] && echo "PASS: the signature matches" ||
     echo "FAIL: the signature does not match the body and the secret"
   ```

   The two values are the same, and the last line starts with `PASS`. To test your receiver code, use this known pair. With the secret `whsec_demo_secret` and the body `{"id":"evt-sample","type":"budget.exhausted","time":"2026-08-30T00:00:00Z","data":{"scope":"account"}}`, the header value is `sha256=45f5f4544c3390994afa396a4fe0415d0c9574a32a3e1973bd9342b3e02a5b1d`.

4. Read the audit records of the test key. The `action` filter selects one action, and the `subject` of each record is the key ID:

   ```bash
   for ACTION in key.create key.delete; do
     rm -f audit.json
     curl --fail-with-body -sS -o audit.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
       "$STARPORT_URL/api/v1/admin/audit?action=$ACTION&limit=1000" \
       && jq -ce --arg id "$KEY_ID" '.data[] | select(.subject == $id and .outcome == "ok") | {action, subject, outcome}' audit.json \
       || echo "FAIL: no $ACTION record with outcome ok for $KEY_ID"
   done
   ```

   The command prints two lines, one for `key.create` and one for `key.delete`. Each line has your key ID and `"outcome": "ok"`. A `FAIL` line names the action that has no such record.

**If it fails:**

- A `401` from `/metrics` means that the mode is `admin`. Add the admin gateway API key as a bearer credential. A `404` means that the mode is `off`.
- The key step shows `FAIL`: read the error body in `key.json`. A `401` or `403` means that `$STARPORT_ADMIN_KEY` is not an admin gateway API key.
- The sink file has no line with your request ID: read `starport_usage_export_dropped_total`, and make sure that the gateway account can write the file.
- The export has no row after 10 reads: the gateway did not write the durable record. Look in the gateway log for a usage record message with your request ID.
- The audit step prints a `FAIL` line for an action: the list starts with the newest records, and more than 1,000 newer records have that action. Read the `next_cursor` value of the response, and send the request again with the `cursor` parameter set to that value.
- No trace with your trace ID arrives: make sure that the collector accepts OTLP HTTP at the endpoint, and that you set the endpoint before the gateway started.
- No delivery arrives, and `dead_letters` increased: the receiver did not answer with success in three attempts. Starport does not send the event again.
- The signatures differ: the receiver changed the body before the check, or the secrets differ.

**Related settings:**

- `STARPORT_TELEMETRY_METRICS` sets scrape access.
- Refer to [Catalog updates](catalog-updates.md) for catalog freshness alerts.
