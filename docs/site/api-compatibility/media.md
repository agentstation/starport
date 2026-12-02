---
title: Images and audio
area: api-compatibility
order: 5
summary: Generate and edit images, make and transcribe speech, and send or receive image, audio, file, and video parts in a chat request.
---

Starport serves media in two ways. The dedicated media routes generate an image or process audio. A chat request can also carry image, audio, file, and video parts, and it can ask for an image or audio reply.

## Select a media model

`/v1/models` does not show what a model reads or writes. Use `GET /api/v1/models`. This route needs a gateway API key with the `models:read` scope:

- `architecture.input_modalities` lists what a chat model reads, for example `text`, `image`, `audio`, `pdf`, or `video`. A file part needs `pdf`.
- `architecture.output_modalities` lists what a model writes.
- `offerings[].operations` lists the routes that an offering serves: `images-generations`, `images-edits`, `audio-speech`, `audio-transcriptions`, `audio-translations`, and `chat-completions`.

```bash
curl --fail-with-body -o models.json \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  "$STARPORT_URL/api/v1/models" \
  && jq -r '.data[] | select(any(.offerings[]?.operations[]?; . == "images-generations")) | .id' models.json
```

A model without the operation of the route gets `400` with `param` set to `model`. A chat model that does not read a modality of the request gets `400` with `param` set to `messages` and a message that ends with `model does not read <modality> input`.

## Media routes

| Route | Body | Scope |
| --- | --- | --- |
| `POST /v1/images/generations`, `POST /api/v1/images` | JSON | `images:write` |
| `POST /v1/images/edits` | Multipart form | `images:write` |
| `POST /v1/audio/speech`, `POST /api/v1/audio/speech` | JSON | `audio:write` |
| `POST /v1/audio/transcriptions`, `POST /api/v1/audio/transcriptions` | Multipart form | `audio:write` |
| `POST /v1/audio/translations` | Multipart form | `audio:write` |

The OpenRouter family has no image edit route and no audio translation route. Two body limits apply to each media request, including a multipart upload. The smaller limit applies first:

- The request size limit, `STARPORT_SERVER_MAX_REQUEST_SIZE` (32 MiB by default). Refer to [Request limits](errors-and-limits.md#request-limits).
- The media limit of 64 MiB (67,108,864 bytes). No setting changes it. A larger body gets `413` with `Request body is above the 67108864 byte limit`.

With the default request size limit, a media body can be 32 MiB at most. To accept a larger body, increase `STARPORT_SERVER_MAX_REQUEST_SIZE`. The media limit stays at 64 MiB.

### Image fields

| Field | Value |
| --- | --- |
| `model`, `prompt` | Required |
| `n`, `size`, `quality`, `style`, `response_format`, `user` | Optional. Starport sends them to the provider. It does not check `response_format`. |
| `image` | Edit only. The source image, as a form file. Without an `image` part, Starport handles the form as a generation. |
| `mask` | Edit only. Optional. A form file. |

The image response has `created`, `data`, and an optional `usage` object. Each `data` item has `b64_json` or `url`, and can have `revised_prompt`. The OpenRouter response also has `model` and `provider`.

### Speech fields

The speech request has `model` and `input` (required), and `voice`, `response_format`, and `speed` (optional). The `speed` value must be more than 0. The response body is the audio bytes. The `Content-Type` header comes from the provider. If the provider gives no type, it is `application/octet-stream`.

### Transcription fields

The transcription form has the `file` and `model` parts (required), and `language`, `prompt`, `response_format`, and `temperature` (optional). The response is `{"text": "...", "language": "...", "duration": 1.5}`. The `language` and `duration` fields are optional. The OpenRouter response also has `model` and `provider`. A translation uses the same form and gives English text.

### Generate an image and transcribe audio

**Audience:** a developer who adds image or audio features to a client.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. Refer to [Connect an SDK](sdks.md#set-the-gateway-address-and-key). The key needs the `images:write` and `audio:write` scopes, and `models:read` for the model lookup in [Select a media model](#select-a-media-model). Find a model with the `images-generations` operation and a model with the `audio-transcriptions` operation. Have a short audio file, for example `sample.wav`.

**Steps:**

1. Generate an image:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"<provider>/<image-model>","prompt":"A red bicycle on a white wall","size":"1024x1024"}' \
     -o image.json "$STARPORT_URL/v1/images/generations" \
     && jq '{created, count: (.data | length), keys: (.data[0] | keys)}' image.json
   ```

2. Transcribe the audio file:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -F "model=<provider>/<transcription-model>" \
     -F "file=@sample.wav" \
     "$STARPORT_URL/v1/audio/transcriptions"
   ```

**Expected result:** Step 1 shows `count` of 1 and a `keys` list with `b64_json` or `url`. Step 2 returns `{"text": "..."}` with the words of the audio. These results are derived from the code.

**If it fails:** `400` with `param` set to `model` means that the model has no operation for the route. `413` means that the body is larger than the request size limit or the 64 MiB media limit. The smaller limit applies.

**Related settings:** `STARPORT_SERVER_MAX_REQUEST_SIZE`. The 64 MiB media limit has no setting.

## Media in a chat request

Both chat routes accept these content parts in a user message:

| Part | Shape |
| --- | --- |
| Image | `{"type":"image_url","image_url":{"url":"https://... or data:image/png;base64,...","detail":"auto"}}` |
| Audio | `{"type":"input_audio","input_audio":{"data":"<base64>","format":"wav"}}`. The `data` value is base64 with no `data:` prefix. |
| File | `{"type":"file","file":{"filename":"report.pdf","file_data":"data:application/pdf;base64,..."}}`, or `{"type":"file","file":{"file_id":"file-..."}}` for a [stored file](files.md) |
| Video | `{"type":"video_url","video_url":{"url":"https://..."}}` |

To ask for an image or audio reply, add `modalities` to the request:

- `"modalities": ["text", "image"]` returns images in `choices[].message.images`, as `[{"type":"image_url","image_url":{"url":"data:..."},"index":0}]`.
- `"modalities": ["text", "audio"]` with `"audio": {"voice": "<voice>", "format": "wav"}` returns `choices[].message.audio`, with `data`, `transcript`, and `format`.

In a stream, the same values arrive in `delta.images` and `delta.audio`.

### Send an image to a chat model

**Audience:** a developer who sends images to a chat model.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. The key needs the `chat:write` scope, and `models:read` to read `architecture.input_modalities` from `GET /api/v1/models`. Find a chat model whose `architecture.input_modalities` has `image`.

**Steps:**

1. Send a chat request with an image part:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"<provider>/<vision-model>","messages":[{"role":"user","content":[{"type":"text","text":"Describe this image in one sentence."},{"type":"image_url","image_url":{"url":"https://<image-host>/<image>.png"}}]}]}' \
     -o reply.json "$STARPORT_URL/v1/chat/completions" \
     && jq -r '.choices[0].message.content' reply.json
   ```

**Expected result:** The reply describes the image.

**If it fails:** `400` with `model does not read image input` means that the model does not read images. Select a model with `image` in `architecture.input_modalities`.

**Related settings:** `STARPORT_SERVER_MAX_REQUEST_SIZE`. An inline `data:` image counts toward this limit.
