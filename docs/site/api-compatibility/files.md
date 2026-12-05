---
title: Files
area: api-compatibility
order: 6
summary: Upload a file once, read it back, attach it to a chat or responses request by its ID, and delete it.
---

The files routes store a file in the gateway. A chat request can then name the file by its ID, and a batch reads its input from a stored file. Only the OpenAI family has these routes.

## Turn on and limit file storage

File storage is on by default. The gateway keeps the bytes in the `filesystem` backend unless the operator selects an object store. Refer to [Blob settings](../storage/backends.md#blob-settings). If the gateway has no file store, each file route returns `503` with `File storage is not configured`.

| Setting | Default | Effect |
| --- | --- | --- |
| `STARPORT_FILES_MAX_UPLOAD_BYTES` | `536870912` (512 MiB) | The largest upload body. This limit replaces the request size limit on `POST /v1/files`. |
| `STARPORT_FILES_RETENTION` | `720h` (30 days) | How long a file stays readable. An upload can ask for a shorter time, not a longer one. |
| `STARPORT_FILES_SWEEP_INTERVAL` | `1h` | How often the gateway removes the bytes of expired and deleted files. An expired file reads as not found at once. |

An operator can also set a `stored_bytes` limit on an account or on a gateway API key. Starport counts the stored bytes for each account, not for each key. An upload must fit in the tightest limit that applies: the account limit, and the key limit of the uploading key. Thus a key limit caps the total size of all the files of the account when that key uploads.

## Scopes and access

| Route | Scope |
| --- | --- |
| `POST /v1/files` | `files:write` |
| `DELETE /v1/files/{file_id}` | `files:write` |
| `GET /v1/files`, `GET /v1/files/{file_id}`, `GET /v1/files/{file_id}/content` | `files:read` |

A file belongs to the account that uploaded it. Another account gets `404` with `No such File object`, the same answer as for an unknown ID.

## Upload a file

`POST /v1/files` takes a multipart form:

| Field | Value |
| --- | --- |
| `file` | Required. The file. |
| `purpose` | Required. `user_data`, `vision`, or `batch`. |
| `expires_after[anchor]` | Optional. Only `created_at`. |
| `expires_after[seconds]` | Optional. A whole number of seconds, from 3600 to the `STARPORT_FILES_RETENTION` value. |

The response is a file object:

```json
{
  "id": "file-<id>",
  "object": "file",
  "bytes": 18,
  "created_at": 1764547200,
  "filename": "notes.txt",
  "purpose": "user_data",
  "expires_at": 1767139200,
  "status": "processed"
}
```

Each file object that a caller can read has the `status` value `processed`. The upload returns after Starport stores the bytes and the file is readable. A read or a list does not show a file that is not ready.

## Read, list, and delete files

- `GET /v1/files/{file_id}` returns the file object.
- `GET /v1/files/{file_id}/content` returns the bytes with `Content-Type: application/octet-stream` and a `Content-Disposition` header that has the file name.
- `GET /v1/files` returns `{"object":"list","data":[...],"first_id":"...","last_id":"...","has_more":false}`. The query parameters are `purpose`, `order` (`desc` by default, or `asc`), `after` (a file ID), and `limit` (1 to 1000, 100 by default). To get the next page, send the `last_id` value as `after`. The list reads at most 1,000 readable files of the account. It then filters them by `purpose`, sorts them by creation time, applies `after`, and cuts the page at `limit`. An account with more than 1,000 files can get `has_more: false` before the list shows each file. Starport ignores an `after` ID that is not in those 1,000 files.
- `DELETE /v1/files/{file_id}` returns `{"id":"file-<id>","object":"file","deleted":true}`.

## Attach a stored file to a request

Name the file ID in a content part. Starport reads the bytes and sends them to the provider as an inline file. The chat request body stays small, so a stored file is not counted in the request size limit of the chat request.

- Chat completions, in both families: `{"type":"file","file":{"file_id":"file-<id>"}}`
- `POST /v1/responses`: `{"type":"input_file","file_id":"file-<id>"}`

A `filename` field in the part replaces the stored file name. An unknown file ID, or a file of another account, gets `404` with the type `not_found_error`. To read a PDF in the gateway before the model gets it, refer to [Document parsing](document-parsing.md).

### Upload, read, and delete a file

**Audience:** a developer who sends the same file in more than one request.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. Refer to [Connect an SDK](sdks.md#set-the-gateway-address-and-key). The key needs the `files:write` and `files:read` scopes.

**Steps:**

1. Make a small file and upload it. Keep the file ID:

   ```bash
   printf 'Starport file test\n' > notes.txt
   FILE_ID=
   curl --fail-with-body -o upload.json \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -F "purpose=user_data" \
     -F "file=@notes.txt" \
     "$STARPORT_URL/v1/files" && FILE_ID=$(jq -er '.id' upload.json) \
     && echo "$FILE_ID"
   ```

2. Download the bytes and compare them with the original file:

   ```bash
   rm -f notes.out
   test -n "$FILE_ID" && curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     --output notes.out \
     "$STARPORT_URL/v1/files/$FILE_ID/content" \
     && cmp notes.txt notes.out && echo "same bytes"
   ```

3. Delete the file, then read it again. The block prints `true` two times when the delete succeeded and the read returns `404` with `not_found_error`. It prints `false` or an error, and returns a nonzero status, for each other result:

   ```bash
   rm -f deleted.json missing.json
   test -n "$FILE_ID" && curl --fail-with-body -sS -o deleted.json -X DELETE \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     "$STARPORT_URL/v1/files/$FILE_ID" \
     && jq -e '.deleted == true' deleted.json \
     && STATUS=$(curl -sS -o missing.json -w '%{http_code}' \
       -H "Authorization: Bearer $STARPORT_API_KEY" \
       "$STARPORT_URL/v1/files/$FILE_ID") \
     && echo "HTTP $STATUS" && [ "$STATUS" = 404 ] \
     && jq -e '.error.type == "not_found_error"' missing.json
   ```

**Expected result:** Step 1 shows an ID that starts with `file-`. Step 2 shows `same bytes`. Step 3 prints `true`, `HTTP 404`, and `true`. The read returns `{"error":{"message":"No such File object","type":"not_found_error"}}`. These steps do not call a provider.

**If it fails:**

- `400` with `The purpose is not one this gateway serves` lists the purposes that an upload can use.
- `400` with `The request carries no file part` means that the form has no `file` field.
- `413` with `upload exceeds the configured byte bound` means that the complete multipart body is larger than `STARPORT_FILES_MAX_UPLOAD_BYTES`. The form fields and part headers count against the limit, not only the file.
- `413` with `The stored file limit for this account is full` means that the `stored_bytes` limit is full. Delete a file. Refer to [Resource failures](../troubleshoot/resource-failures.md).
- `503` with `File storage is not configured` means that the gateway has no file store.

**Related settings:** `STARPORT_FILES_MAX_UPLOAD_BYTES`, `STARPORT_FILES_RETENTION`, `STARPORT_FILES_SWEEP_INTERVAL`, `STARPORT_FILES_BACKEND`.
