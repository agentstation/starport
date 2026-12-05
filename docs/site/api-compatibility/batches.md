---
title: Batches
area: api-compatibility
order: 8
summary: Run a JSONL file of chat, embeddings, or responses requests in the background, and read the results from stored files.
---

A batch runs many requests from one stored file. The gateway starts the batch at once and runs it in the background. Each request gets the same routing and budget checks as an online request. Only the OpenAI family has batches.

## Turn on batches

Batches need the file store. Refer to [Files](files.md). The key needs the `batches:write` scope for each batch route, and `files:write` and `files:read` for the files. If the gateway has no batch runner or no file store, each batch route returns `503` with `Batch jobs are not configured`.

An account can have no more than 8 open jobs by default. An operator can change this number with the `outstanding_jobs` limit of the account or of the gateway API key. The smaller limit applies. A batch that has not ended counts toward this limit, together with each open [video job](video-jobs.md).

## Write the input file

Each line of the input file is one JSON object:

```json
{"custom_id": "request-1", "method": "POST", "url": "/v1/chat/completions", "body": {"model": "<provider>/<model>", "messages": [{"role": "user", "content": "Say hello"}]}}
```

| Field | Value |
| --- | --- |
| `custom_id` | Required. Your ID for the line. The result line has the same value. |
| `method` | Must be `POST`. |
| `url` | Must be the `endpoint` of the batch: `/v1/chat/completions`, `/v1/embeddings`, or `/v1/responses`. |
| `body` | Required. The request body of the online route. |

Starport ignores an empty line. A line can be no longer than 4 MiB. A longer line stops the full batch with the status `failed`. Upload the file with the purpose `batch`.

## Batch routes

| Route | Body | Result |
| --- | --- | --- |
| `POST /v1/batches` | `input_file_id`, `endpoint`, `completion_window` (only `24h`, the default), and an optional `metadata` that Starport does not keep | A batch object |
| `GET /v1/batches` | None | `{"object":"list","data":[...],"has_more":false}`, no more than 100 batches |
| `GET /v1/batches/{batch_id}` | None | A batch object |
| `POST /v1/batches/{batch_id}/cancel` | None | A batch object with the status `cancelled` |

The batch object has `id`, `object` (`batch`), `endpoint`, `input_file_id`, `completion_window`, `status`, `created_at`, and `request_counts` (`total`, `completed`, `failed`). When the batch ends, it has one of `completed_at`, `failed_at`, or `cancelled_at`. It has `output_file_id` only when at least one line succeeded, and `error_file_id` only when at least one line failed. A batch that stopped before any line had a result has neither ID. A failed batch has `errors.data[].message`.

| Status | Meaning |
| --- | --- |
| `validating` | The batch is in the queue. |
| `in_progress` | The gateway runs the lines. It runs no more than 4 lines of one batch at the same time. |
| `completed` | Each line has a result. Some lines can have failed. |
| `failed` | The batch stopped before each line had a result. |
| `cancelled` | A caller cancelled the batch. The lines that were running finish, and their results go into the result files. |

## Read the results

The output file has the lines that succeeded. The error file has the lines that failed. Both files have the purpose `batch_output`. Read them with `GET /v1/files/{file_id}/content`. Each result line has this shape:

```json
{"id": "batch_req_<request-id>", "custom_id": "request-1", "response": {"status_code": 200, "request_id": "<request-id>", "body": {"id": "...", "choices": [...]}}, "error": null}
```

A failed line has the same shape. Its `status_code` is the error status, and its `body` is the error object of the online route. For example, a line that the spend budget cannot pay for has `status_code` `402`.

### Run a batch of two chat requests

**Audience:** a developer who sends many requests that do not need an immediate answer.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. Refer to [Connect an SDK](sdks.md#set-the-gateway-address-and-key). The key needs the `batches:write`, `files:write`, and `files:read` scopes. Find a chat model ID.

**Steps:**

1. Write the input file and upload it with the purpose `batch`:

   ```bash
   cat > batch.jsonl <<'EOF'
   {"custom_id":"request-1","method":"POST","url":"/v1/chat/completions","body":{"model":"<provider>/<model>","messages":[{"role":"user","content":"Say hello"}]}}
   {"custom_id":"request-2","method":"POST","url":"/v1/chat/completions","body":{"model":"<provider>/<model>","messages":[{"role":"user","content":"Say goodbye"}]}}
   EOF
   INPUT_ID=
   curl --fail-with-body -o input-file.json \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -F "purpose=batch" \
     -F "file=@batch.jsonl" \
     "$STARPORT_URL/v1/files" && INPUT_ID=$(jq -er '.id' input-file.json) \
     && echo "Input file ID: $INPUT_ID"
   ```

2. Create the batch:

   ```bash
   BATCH_ID=
   test -n "$INPUT_ID" && curl --fail-with-body -o batch.json \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d "{\"input_file_id\":\"$INPUT_ID\",\"endpoint\":\"/v1/chat/completions\",\"completion_window\":\"24h\"}" \
     "$STARPORT_URL/v1/batches" && BATCH_ID=$(jq -er '.id' batch.json) \
     && echo "Batch ID: $BATCH_ID"
   ```

3. Read the batch. Run this step again until the status is `completed`, `failed`, or `cancelled`:

   ```bash
   rm -f batch.json
   test -n "$BATCH_ID" && curl --fail-with-body -sS -o batch.json \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     "$STARPORT_URL/v1/batches/$BATCH_ID" \
     && jq '{status, request_counts, output_file_id, error_file_id}' batch.json
   ```

4. Check the batch and its output file. The block prints `true` two times when the batch completed with no failed line and the output file has status `200` for each request. It prints `false`, or an error, and returns a nonzero status for each other result:

   ```bash
   rm -f batch.json output.jsonl
   test -n "$BATCH_ID" && curl --fail-with-body -sS -o batch.json \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     "$STARPORT_URL/v1/batches/$BATCH_ID" \
     && jq -e '.status == "completed" and .request_counts == {"total": 2, "completed": 2, "failed": 0} and (has("error_file_id") | not)' batch.json \
     && OUTPUT_ID=$(jq -er '.output_file_id' batch.json) \
     && curl --fail-with-body -sS -o output.jsonl \
       -H "Authorization: Bearer $STARPORT_API_KEY" \
       "$STARPORT_URL/v1/files/$OUTPUT_ID/content" \
     && jq -se 'map({key: .custom_id, value: .response.status_code}) | from_entries == {"request-1": 200, "request-2": 200}' output.jsonl
   ```

**Expected result:** Step 2 returns an ID that starts with `batch-`. Step 3 shows `"status": "completed"`. Step 4 prints `true` two times. A batch with no failed line has no `error_file_id`, and a batch with no successful line has no `output_file_id`. The results are derived from the code.

**If it fails:**

- When step 4 prints `false` and step 3 shows an `error_file_id`, read the error file. Each line has the error status and the error body of the online route:

  ```bash
  ERROR_ID=$(jq -er '.error_file_id' batch.json) \
    && curl --fail-with-body -sS -o errors.jsonl \
      -H "Authorization: Bearer $STARPORT_API_KEY" \
      "$STARPORT_URL/v1/files/$ERROR_ID/content" \
    && jq -c '{custom_id, status: .response.status_code, error: .response.body.error.message}' errors.jsonl
  ```

- `400` with `endpoint must be one of` means that the `endpoint` is not a batch route.
- `400` with `completion_window must be "24h"` means that the window is not `24h`.
- `400` with `A batch reads a file uploaded with purpose "batch"` means that the input file has another purpose.
- `404` with `No stored file matches input_file_id` means that the file ID is unknown or belongs to another account.
- `409` with `the batch already ended` means that you cancelled a batch that had ended.
- `429` with `outstanding job limit exceeded` means that the account has too many open batches and video jobs. Wait for one to end.
- A batch with the status `failed` and `an input line is longer than the 4194304 byte bound` has a line above 4 MiB.
- A line in the error file with `custom_id is required`, `method must be POST`, or `url must match the batch endpoint` has an incorrect field.

**Related settings:** The `outstanding_jobs` limit. The [file settings](files.md#turn-on-and-limit-file-storage) apply to the input and result files.
