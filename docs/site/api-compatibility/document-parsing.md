---
title: Document parsing
area: api-compatibility
order: 7
summary: Turn an attached PDF into text in the gateway with the file-parser plugin, before the chat model reads it.
---

The `file-parser` plugin reads an attached PDF in the gateway and puts its text into the request. The chat model then gets text, not a file. A model that reads only text can then answer about a PDF.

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

The file part can also name a [stored file](files.md) with `"file_id": "file-<id>"`. A request without `plugins` sends the file to the model as a file. The model must then read `file` input.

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

Starport keeps each reading in a gateway memory cache for one hour. The cache key is the account, the bytes, the engine, and the catalog generation. A repeated document does not pay for recognition again. The response has no cache header for the reading.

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

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. Refer to [Connect an SDK](sdks.md#set-the-gateway-address-and-key). The key needs the `chat:write` and `activity:read` scopes. Have a PDF with a text layer, for example `report.pdf`.

**Steps:**

1. Encode the PDF and make the request body:

   ```bash
   base64 < report.pdf | tr -d '\n' > report.b64
   jq -n --rawfile data report.b64 '{
     model: "<provider>/<model>",
     messages: [{role: "user", content: [
       {type: "text", text: "Give the title of this document."},
       {type: "file", file: {filename: "report.pdf", file_data: ("data:application/pdf;base64," + $data)}}
     ]}],
     plugins: [{id: "file-parser", pdf: {engine: "native"}}]
   }' > request.json
   ```

2. Send the request:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d @request.json \
     "$STARPORT_URL/api/v1/chat/completions" | jq -r '.choices[0].message.content'
   ```

3. Read the parser fields of the newest activity record:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     "$STARPORT_URL/api/v1/activity?limit=1" \
     | jq '.data[0] | {parser_engine, document_pages, native_pages, recognized_pages, extraction_cached}'
   ```

**Expected result:** Step 2 gives the title of the document. Step 3 shows `"parser_engine": "native"`, `document_pages` equal to the page count of the PDF, `native_pages` equal to `document_pages`, and no `recognized_pages`. If you send the same request again, step 3 shows `"extraction_cached": true`. These results are derived from the code.

**If it fails:**

- `400` with `plugin is not enforced by this gateway` means that the `id` is not `file-parser`. Starport refuses each other plugin.
- `400` with `file-parser engine is not served by this gateway` means that the engine is not `native` or `recognition`.
- `400` with `document exceeds the page budget` means that the PDF has more than 200 pages.
- `400` with `names a remote reference` means that the file part has a URL, not a `data:` URL or a `file_id`.
- `402` with `would pass this account's spend budget` means that the spend budget cannot pay for recognition.
- `503` with `The recognition engine did not read` means that no recognition model read the full document.

**Related settings:** None. The recognition models and their prices come from the catalog.
