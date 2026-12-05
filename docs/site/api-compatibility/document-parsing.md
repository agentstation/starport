---
title: Document parsing
area: api-compatibility
order: 7
summary: Turn an attached PDF into text in the gateway with the file-parser plugin, before the chat model reads it.
---

The `file-parser` plugin reads an attached PDF in the gateway and puts its text into the request. The chat model then gets text, not a file. The plugin does not change the route. Starport routes the request only to a chat model that reads documents: its `architecture.input_modalities` in `GET /api/v1/models` has `pdf`. Starport plans the chat route before the parser reads the document. If no route accepts the request, Starport refuses it before recognition, and recognition does not charge for it.

## Turn on the parser

Add a `plugins` list to a request on `POST /api/v1/chat/completions`. Only the OpenRouter family has `plugins`. No setting turns the plugin on or off.

```json
{
  "model": "<provider>/<model>",
  "messages": [
    {
      "role": "user",
      "content": [
        { "type": "text", "text": "Summarize this document." },
        { "type": "file", "file": { "filename": "report.pdf", "file_data": "data:application/pdf;base64,<base64>" } }
      ]
    }
  ],
  "plugins": [{ "id": "file-parser", "pdf": { "engine": "native" } }]
}
```

The file part can also name a [stored file](files.md) with `"file_id": "file-<id>"`. A request without `plugins` sends the file to the model as a file.

## Engines

| Engine | What it does | Cost |
| --- | --- | --- |
| `native` | The default. Starport reads the text layer of the PDF in the gateway. No provider gets the file. | None |
| `recognition` | Starport reads the text layer first. If one page or more has no text layer, for example a scanned page, Starport sends the full document to a model with the `documents-recognition` operation. The catalog selects the model and its price. | The price of the recognition model, for each page or token |

The key needs only the `chat:write` scope. A recognition call uses the provider credentials of the request account.

## Limits

- PDF only. The media type of the data URL must match the bytes.
- No more than 200 pages in one document.
- No more than 15 seconds to read one document.
- The file must be in the request as a `data:` URL or a stored file. Starport does not download a remote URL.
- The request size limit of the chat request applies to an inline `data:` URL. A stored file does not count toward this limit.

Starport can keep each reading in a gateway memory cache for one hour. The cache key is the account, the bytes, the engine, and the catalog generation. The cache writes a reading in the background, and it can delay or drop the write. A repeated document skips the recognition charge only when its activity record shows `"extraction_cached": true`. Otherwise, Starport reads the document again, and recognition can charge again. The response has no cache header for the reading. The extraction cache works only when `STARPORT_CACHE_ENABLED` and `STARPORT_CACHE_EXTRACTIONS_ENABLED` are both `true`, which are the defaults. Each gateway process has its own extraction cache. On a fleet, a repeated document that goes to another replica is read again, and recognition can charge again. Refer to [Optional caches](../storage/caches.md).

## Reading usage

The chat response does not show the parser result. The activity record of the request has these fields:

| Field | Value |
| --- | --- |
| `parser_engine` | `native` or `recognition` |
| `document_pages` | The pages in the attached documents |
| `native_pages` | The pages that Starport read in the gateway |
| `recognized_pages` | The pages that Starport sent to a recognition model |
| `extraction_cached` | `true` when each document came from the cache |
| `extraction_millis` | The time to read the documents |
| `extraction_cost` | The recognition cost, as `{"nano_usd": ..., "currency": "USD"}` |

### Ask a model about a PDF

**Audience:** a developer who sends PDF files to a chat model.

**Before you start:**

- Set `STARPORT_URL` and `STARPORT_API_KEY`. Refer to [Connect an SDK](sdks.md#set-the-gateway-address-and-key). The key needs the `chat:write`, `activity:read`, and `models:read` scopes.
- Select a chat model that reads documents. The model must have `pdf` in its input modalities and an offering with the `chat-completions` operation. A recognition model, such as one with only the `documents-recognition` operation, does not answer a chat request:

  ```bash
  curl --fail-with-body -sS -o models.json \
    -H "Authorization: Bearer $STARPORT_API_KEY" \
    "$STARPORT_URL/api/v1/models" &&
    jq -er '.data[] | select(any(.architecture.input_modalities[]?; . == "pdf")) | select(any(.offerings[]?.operations[]?; . == "chat-completions")) | .id' models.json
  ```
- For the `native` engine, have a PDF with a text layer, for example `report.pdf`.
- For the `recognition` engine, have a scanned PDF with no text layer, for example `scan.pdf`. The catalog must have a model with the `documents-recognition` operation, and a provider credential of the account must pay for it. A PDF in which each page has a text layer gets no recognition, also with the `recognition` engine.
- To check reuse, keep the extraction cache on and send each request to the same gateway process.
- Use PDF bytes that the gateway process did not read before for this account in the current catalog generation. Otherwise the first request can get a cached reading. That reading shows no read pages and no recognition charge, and the check in step 2 or step 4 fails.

**Steps:**

1. Set the inputs. Define a function that sends one question with its own request ID, reads the activity record of that request ID, and checks it. The second argument is `read` when the gateway must read the PDF, or `cached` when the reading must come from the extraction cache. The question holds the request ID, so the response cache does not answer it. The extraction cache key does not include the question:

   ```bash
   MODEL="<provider>/<model>"
   PDF=report.pdf
   ENGINE=native
   ask_pdf() {
     REQUEST_ID="pdf-$(date +%s)-$RANDOM"
     rm -f reply.json activity.json
     base64 < "$PDF" | tr -d '\n' > document.b64
     jq -n --rawfile data document.b64 --arg model "$MODEL" --arg engine "$ENGINE" --arg question "$1 Check $REQUEST_ID." '{
       model: $model,
       messages: [{role: "user", content: [
         {type: "text", text: $question},
         {type: "file", file: {filename: "document.pdf", file_data: ("data:application/pdf;base64," + $data)}}
       ]}],
       plugins: [{id: "file-parser", pdf: {engine: $engine}}]
     }' > request.json
     curl --fail-with-body -sS -o reply.json \
       -H "Authorization: Bearer $STARPORT_API_KEY" \
       -H "Content-Type: application/json" \
       -H "X-Request-Id: $REQUEST_ID" \
       -d @request.json \
       "$STARPORT_URL/api/v1/chat/completions" || { cat reply.json; echo; return 1; }
     jq -er '.choices[0].message.content' reply.json || return 1
     for attempt in 1 2 3 4 5 6 7 8 9 10; do
       curl --fail-with-body -sS -o activity.json \
         -H "Authorization: Bearer $STARPORT_API_KEY" \
         "$STARPORT_URL/api/v1/activity?request_id=$REQUEST_ID" || { cat activity.json; echo; return 1; }
       jq -e '.data | length > 0' activity.json > /dev/null && break
       sleep 1
     done
     jq -e '.data | length > 0' activity.json > /dev/null || { echo "FAIL: no activity record for $REQUEST_ID"; return 1; }
     jq '.data[0] | {request_id, parser_engine, document_pages, native_pages, recognized_pages, extraction_cached, extraction_cost, cost_unavailable_reason}' activity.json
     jq -e --arg engine "$ENGINE" --arg expect "$2" '.data[0] | .parser_engine == $engine and .document_pages > 0 and
       if $expect == "cached" then .extraction_cached == true and .native_pages == null and .recognized_pages == null and .extraction_cost == null
       elif $engine == "native" then .extraction_cached != true and .native_pages == .document_pages and .recognized_pages == null
       else .extraction_cached != true and .recognized_pages == .document_pages end' activity.json
   }
   ```

   The function stops when the chat request does not return a chat completion. The usage record of a failed request can still have parser fields, so these fields prove nothing without a reply. Starport writes a usage record in the background after the response. The function reads the activity up to 10 times, with 1 second between reads, until the record is there. The last line prints `true` when the record agrees with the second argument. It prints `false` and returns a nonzero status when it does not.

2. Ask about the PDF with the `native` engine:

   ```bash
   ask_pdf "Give the title of this document." read
   ```

3. Ask a different question about the same PDF:

   ```bash
   ask_pdf "How many pages does this document have?" cached
   ```

4. Do steps 2 and 3 again with the scanned PDF and the `recognition` engine:

   ```bash
   PDF=scan.pdf
   ENGINE=recognition
   ask_pdf "Give the title of this document." read &&
     ask_pdf "How many pages does this document have?" cached
   ```

**Expected result:** Each command prints the reply, one activity record with the request ID of that command, and `true`.

- Step 2: `"parser_engine": "native"`, `document_pages` equal to the page count of the PDF, `native_pages` equal to `document_pages`, and `null` for `recognized_pages` and `extraction_cost`.
- Step 3: `"extraction_cached": true` and the same `document_pages`. `native_pages` and `recognized_pages` are `null`, because a cached reading adds no read pages.
- Step 4, first request: `"parser_engine": "recognition"` and `recognized_pages` equal to `document_pages`, because Starport sends the full document to the recognition model. `extraction_cost` shows the recognition cost when the catalog has a price for the recognition offering and the provider reported the billed pages or tokens. Otherwise `extraction_cost` is `null`, and `cost_unavailable_reason` gives the cause.
- Step 4, second request: `"extraction_cached": true`, and `null` for `recognized_pages` and `extraction_cost`. Only this value proves that the second request did not pay for recognition.

**If it fails:**

- `400` with `model does not read document input` means that the chat model does not have `pdf` in `architecture.input_modalities`. Select another chat model.
- `400` with `plugin is not enforced by this gateway` means that the `id` is not `file-parser`. Starport refuses each other plugin.
- `400` with `file-parser engine is not served by this gateway` means that the engine is not `native` or `recognition`.
- `400` with `document exceeds the page budget` means that the PDF has more than 200 pages.
- `400` with `names a remote reference` means that the file part has a URL, not a `data:` URL or a `file_id`.
- `402` with `would pass this account's spend budget` means that the spend budget cannot pay for recognition.
- `503` with `The recognition engine did not read` means that no recognition model read the full document.
- The function prints `FAIL: no activity record`: the gateway did not write the record. Look in the gateway log for a usage record message with your request ID.
- The repeat shows no `"extraction_cached": true`: the extraction cache is off, the request went to another gateway process, the gateway restarted, the catalog generation changed, or the cache did not keep the reading. An extraction cache hit skips recognition. A miss can incur another recognition charge. An operator can read `extraction_cache.dropped_fills` and `extraction_cache.failed_fills` in `GET /api/v1/admin/info`. A value that increases shows that the cache dropped or failed a write.
- Step 4 shows `"parser_engine": "recognition"` but `native_pages` in place of `recognized_pages`: each page of the PDF has a text layer. Use a scanned PDF.

**Related settings:** `STARPORT_CACHE_ENABLED`, `STARPORT_CACHE_EXTRACTIONS_ENABLED`. The recognition models and their prices come from the catalog.
