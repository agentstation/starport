---
title: Video jobs
area: api-compatibility
order: 9
summary: Submit a video generation job, poll it, download the stored video, and reconcile a job whose provider answer is unknown.
---

A video takes longer to make than one request can wait. Starport gives a job ID, and the caller polls the job and then downloads the video from Starport. Both families serve video jobs.

The submit call returns at one of two times:

- For most models, the provider runs the job. The submit call returns after the provider accepts the job.
- For a model that returns the video in one response, Starport runs the provider call in the background. The submit call returns after Starport records the job, before the provider answers. A disconnected caller does not stop the job.

## Turn on video jobs

Video jobs need the job store. If the gateway has no job store, each video route returns `503` with `Video jobs are not configured`. The key needs the `videos:write` scope for each video route, including list and content.

Select a model whose offering has the `videos-generations` operation in `GET /api/v1/models`. This route needs the `models:read` scope:

```bash
curl --fail-with-body -o models.json \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  "$STARPORT_URL/api/v1/models" \
  && jq -r '.data[] | select(any(.offerings[]?.operations[]?; . == "videos-generations")) | .id' models.json
```

An account can have no more than 8 open jobs by default. The `outstanding_jobs` limit of the account or of the gateway API key changes this number, and the smaller limit applies. Open video jobs and open [batches](batches.md) share the limit. The spend budget is checked when you submit a job.

## Video routes

| OpenAI family | OpenRouter family | Effect |
| --- | --- | --- |
| `POST /v1/videos` | `POST /api/v1/videos` | Submit a job. |
| `GET /v1/videos` | `GET /api/v1/videos` | List the jobs of the account, no more than 100. |
| `GET /v1/videos/{video_id}` | `GET /api/v1/videos/{video_id}` | Read a job. While the job can change, the read asks the provider. Refer to [Polling](#polling). |
| `GET /v1/videos/{video_id}/content` | `GET /api/v1/videos/{video_id}/content` | Download the stored video. |
| `POST /v1/videos/{video_id}/cancel` | `POST /api/v1/videos/{video_id}/cancel` | Stop a job that has not ended. |
| `POST /v1/videos/{video_id}/reconcile` | `POST /api/v1/videos/{video_id}/reconcile` | Ask the provider one more time after automatic polling stops. |

The submit body has `model` and `prompt` (required), and `negative_prompt`, `size`, `seconds`, and `seed` (optional). The `seconds` value is a string, for example `"8"`. The `seed` value is a whole number. Starport refuses a field that is not in this list.

## The job object

```json
{
  "id": "job-<id>",
  "object": "video",
  "model": "<provider>/<video-model>",
  "status": "completed",
  "created_at": 1764547200,
  "completed_at": 1764547290,
  "expires_at": 1764633690,
  "asset_status": "stored"
}
```

The OpenRouter family has no `object` field and adds `provider`. The OpenAI list is `{"object":"list","data":[...]}`. The OpenRouter list is `{"data":[...]}`.

| OpenAI `status` | OpenRouter `status` | Meaning |
| --- | --- | --- |
| `queued` | `pending` | The job waits for the provider. |
| `in_progress` | `in_progress` | The provider makes the video. |
| `completed` | `completed` | The video is ready. |
| `failed` | `failed` | The job stopped with an error. `error.message` tells why. |
| `cancelled` | `cancelled` | A caller cancelled the job. |

A job object can also have these fields:

| Field | Value |
| --- | --- |
| `asset_status` | For example `stored` when Starport has the video, or `pending` while it gets the video. |
| `expires_at` | The time when Starport deletes the stored video. It is there only while the video is stored. |
| `polling_status` | `paused` when automatic polling stopped. Refer to [Polling](#polling). |
| `submission_status` | `unconfirmed` when Starport does not know if the provider accepted the job. |
| `owner_deadline_at` | With `submission_status` only. The Unix time after which the Starport worker that sent the job to the provider cannot record a provider answer. Refer to [Polling](#polling). |
| `owner_deadline_status` | With `submission_status` only. `not_reached` before `owner_deadline_at`, and `passed` at or after it. |
| `reconciliation_status` | The state of an administrator reconciliation. Refer to [Reconcile an unconfirmed job](#reconcile-an-unconfirmed-job). |

## Polling

Starport has no background poll. It asks the provider about a job only when a caller reads, cancels, or reconciles it. A `GET /{video_id}` of a job that has not ended sends one status request to the provider. For a model that returns the video in one response, a `GET` does not ask the provider. It reads the provider answer that Starport kept. A `GET` of a job that has ended does not ask the provider for the status. But if a completed job has no stored video, the `GET` tries to download the video again. It stops trying `STARPORT_JOBS_ASSET_RETENTION` after the job completed, and the job then shows `"asset_status": "expired"`. `GET /videos` reads only the stored jobs and does not call a provider. Wait some seconds between two reads.

One hour after `created_at`, a `GET` stops asking the provider. A job that has not ended then shows `"polling_status": "paused"`. Send `POST /{video_id}/reconcile` to ask the provider one more time. This call waits no more than 30 seconds.

When Starport does not know if the provider accepted a job, the submit call returns `503` with a `Location` header that names the job, and the message `Provider acceptance is unconfirmed for job <id>. Check this job before submitting again.` Do not submit again. A second submit can make a second video and a second charge. A `GET`, a `cancel`, or a `reconcile` of that job returns the same `503` and `Location` while the acceptance stays unconfirmed. Such a job counts toward the `outstanding_jobs` limit. Tell the operator the job ID. In the `GET /videos` list, such a job also shows `owner_deadline_at` and `owner_deadline_status`. They give the latest time at which the Starport worker for the job can record an answer. They do not change the action.

A model that returns the video in one response works differently. Its submit call returns the job, and a `GET` returns the job object. Until Starport has the provider response, the job shows `"submission_status": "unconfirmed"` and `"reconciliation_status": "evidence_required"`. Use `owner_deadline_status` to know which case applies:

- `not_reached`: the worker that sent the job can still record the provider answer. This is usual while the provider call runs. Read the job again later. The worker can also be gone already, for example after a restart. Starport cannot know that before `owner_deadline_at`.
- `passed`: no worker can record the provider answer. If a `GET` of this job still shows these values, Starport has no stored provider answer. The `GET /videos` list does not look for a stored answer. The provider can still have made the video and charged for it. Tell an administrator the job ID.

`owner_deadline_at` is `STARPORT_JOBS_EXECUTION_TIMEOUT` plus 30 seconds after the submit call started. The job record keeps it, so each Starport replica gives the same answer. Neither value tells if the provider accepted the job, made the video, or charged for it. A job that an earlier Starport version submitted has neither field.

For a `passed` job, the administrator gets the facts from the provider and closes the job. Refer to [Reconcile an unconfirmed job](#reconcile-an-unconfirmed-job).

## Download the video

`GET /{video_id}/content` returns the video bytes from Starport with the content type of the provider. Starport does not redirect to the provider. Starport keeps a finished video for `STARPORT_JOBS_ASSET_RETENTION` (24 hours by default). After this time, the route returns `410` with `The content for video <id> expired`.

### Make a video

**Audience:** a developer who adds video generation to a client.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. Refer to [Connect an SDK](sdks.md#set-the-gateway-address-and-key). The key needs the `videos:write` scope, and `models:read` for the model lookup in [Turn on video jobs](#turn-on-video-jobs). Find a model ID with the `videos-generations` operation.

**Steps:**

1. Submit the job one time. Keep the status, the headers, and the body. Get the job ID from the body, or from the `Location` header when the status is `503`:

   ```bash
   VIDEO_ID=
   rm -f submit.headers submit.json
   STATUS=$(curl -sS -D submit.headers -o submit.json -w '%{http_code}' \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"<provider>/<video-model>","prompt":"A paper boat on a calm lake","seconds":"4"}' \
     "$STARPORT_URL/v1/videos")
   if [ "$STATUS" = "200" ]; then
     VIDEO_ID=$(jq -er '.id | select(startswith("job-"))' submit.json)
   elif [ "$STATUS" = "503" ]; then
     LOCATION=$(tr -d '\r' < submit.headers | awk 'tolower($1) == "location:" {print $2}')
     if [ -n "$LOCATION" ]; then
       VIDEO_ID="${LOCATION##*/}"
       echo "Acceptance is unconfirmed. Do not submit again."
     fi
   fi
   if [ -n "$VIDEO_ID" ]; then
     echo "Video ID: $VIDEO_ID"
   else
     echo "FAIL: submit returned status $STATUS and no job ID"
     cat submit.json 2>/dev/null
     false
   fi
   ```

2. Read the job. Wait some seconds between two reads:

   ```bash
   test -n "$VIDEO_ID" &&
     curl --fail-with-body -sS -o job.json \
       -H "Authorization: Bearer $STARPORT_API_KEY" \
       "$STARPORT_URL/v1/videos/$VIDEO_ID" &&
     jq '{status, asset_status, polling_status, submission_status, owner_deadline_status, error}' job.json
   ```

   Find the first line that agrees with the job, and do its action:

   1. `"submission_status": "unconfirmed"`: refer to [Polling](#polling). Do not submit again. With `"owner_deadline_status": "not_reached"`, read the job again later. With `"passed"`, tell an administrator the job ID.
   2. `"polling_status": "paused"`: a read no longer asks the provider. Send `POST /v1/videos/$VIDEO_ID/reconcile`, and use this list with the job that it returns. While the job stays paused, send it again after some minutes.
   3. `failed` or `cancelled`: stop. `error.message` tells why.
   4. `completed` and `"asset_status": "stored"`: go to step 3.
   5. `"asset_status": "expired"`: stop. The retention time of the video ended.
   6. `"asset_status": "blocked"`: stop. The operator did not approve the origin of the video in `STARPORT_JOBS_ASSET_DOWNLOAD_ORIGINS`.
   7. `"asset_status": "invalid"`: stop. The provider gave no usable video, or the video is larger than `STARPORT_JOBS_MAX_ASSET_BYTES`.
   8. `completed` with no `asset_status`: each read tries the download again until the retention time ends. After 10 reads with no change, tell the operator the job ID.
   9. `queued` or `in_progress`, or `asset_status` `pending` or `retry`: read the job again.

3. When the job shows `"status": "completed"` and `"asset_status": "stored"`, check the job again and download the video. The block prints `true` and a `PASS` line. It prints `false`, or an error, and returns a nonzero status when the job has no stored video or the download fails:

   ```bash
   rm -f job.json video.mp4
   test -n "$VIDEO_ID" &&
     curl --fail-with-body -sS -o job.json \
       -H "Authorization: Bearer $STARPORT_API_KEY" \
       "$STARPORT_URL/v1/videos/$VIDEO_ID" &&
     jq -e '.status == "completed" and .asset_status == "stored"' job.json &&
     curl --fail-with-body -sS -o video.mp4 \
       -H "Authorization: Bearer $STARPORT_API_KEY" \
       "$STARPORT_URL/v1/videos/$VIDEO_ID/content" &&
     test -s video.mp4 &&
     echo "PASS: video.mp4 has $(wc -c < video.mp4) bytes"
   ```

**Expected result:** Step 1 prints an ID that starts with `job-`. Step 2 shows `"status": "completed"` and `"asset_status": "stored"`. Step 3 prints `true` and writes the video to `video.mp4`.

**If it fails:**

- `404` with `No such video job` means that the ID is unknown or belongs to another account.
- `404` with `No stored content for video` means that the job has no stored video. Do step 2 again, and do the action of the first line that agrees with the job. If the job shows `"asset_status": "stored"` and the download still returns `404`, the gateway does not have the stored bytes of the video. Tell the operator the job ID.
- `409` from `cancel` means that the job ended, or that the model cannot stop a job.
- `410` with `expired` means that the retention time of the video ended.
- `429` with `outstanding job limit exceeded` means that the account has too many open jobs and batches. Wait for one to end.
- `503` with `Provider acceptance is unconfirmed` means that Starport does not know if the job started. Step 1 then takes the job ID from the `Location` header. A read of the job returns the same `503` while the acceptance stays unconfirmed. Do not submit again. Tell the operator the job ID.
- `503` with no `Location` header, such as `Video jobs are not configured`, means that Starport did not make a job. Correct the cause before you submit again.

**Related settings:**

| Setting | Default | Effect |
| --- | --- | --- |
| `STARPORT_JOBS_MAX_WORKERS` | `2` | The video submissions that one gateway process runs at the same time. |
| `STARPORT_JOBS_EXECUTION_TIMEOUT` | `10m` | The longest time for a model that returns the video in one response, including the download. |
| `STARPORT_JOBS_ASSET_RETENTION` | `24h` | How long Starport keeps a finished video. |
| `STARPORT_JOBS_MAX_ASSET_BYTES` | `268435456` (256 MiB) | The largest video that Starport stores. |
| `STARPORT_JOBS_ASSET_DOWNLOAD_ORIGINS` | None | The exact origins from which Starport can download a provider video. |
| `STARPORT_JOBS_SWEEP_INTERVAL` | `1h` | How often Starport removes expired videos. |

## Reconcile an unconfirmed job

Some models return the video in one provider response. If Starport has no stored response, it does not know if the provider made the video and charged for it. The job then still shows `"submission_status": "unconfirmed"` and `"reconciliation_status": "evidence_required"`, and `"owner_deadline_status": "passed"`. The budget reservation of the job stays open, and the job counts toward the `outstanding_jobs` limit. The administrator decision applies only to a job of such a model. For a job of another model, a decision gets `409` with `Retained evidence requires administrator review.`

An administrator closes the job. The administrator gets the facts from the provider, for example from its billing records, and records a decision in Starport. These routes are under `/api/v1/admin/accounts/{account_id}/videos/{video_id}` and need the `admin` scope:

| Route | Effect |
| --- | --- |
| `GET .../reconciliation` | Read the job, its `binding`, its `valuation`, its `status`, and the decision. An unconfirmed job also has `owner_deadline_at` (an RFC 3339 time) and `owner_deadline_status`. |
| `POST .../reconciliation` | Record the first decision. |
| `POST .../reconciliation/corrections` | Record a new decision that replaces the last one. Send the `correction_binding` of the `GET` response as `binding`. |
| `GET .../reconciliation/corrections/{decision_id}` | Read one correction and its result. |

After a correction, the reconciliation response also has `correction`, the audit of the newest correction. The `applied_correction_id` field names the newest correction that Starport applied. The `reported_correction_id` field names the newest correction in the usage record. The `intent` of each correction has `previous_id`, the correction before it, and `previous_applied_id`, the applied decision before it. To follow the history, read each earlier correction with the `corrections/{decision_id}` route.

The decision body has these fields. Starport refuses another field, and a body larger than 16 KiB.

| Field | Value |
| --- | --- |
| `decision_id` | Required. Your ID for the decision, no more than 128 characters. |
| `binding` | Required. The `binding` value of the `GET` response. It makes sure that the job did not change after you read it. |
| `evidence_reference` | Required. Where the provider evidence is, for example a billing record ID. |
| `reason` | Required. Why you made this decision. |
| `disposition` | Required. `no_charge` when the provider did not charge, or `usage` when it did. |
| `quantities` | With `usage` only. The billed quantities, with the names of the `valuation` of the `GET` response. |
| `tokens` | With `usage` only. The billed tokens. Must be `0` with `no_charge`. |

After the decision, the job has the status `failed`, and `reconciliation_status` moves to one of these values:

| `reconciliation_status` | Meaning |
| --- | --- |
| `evidence_required` | No decision yet. |
| `administrator_recorded` | Starport has the decision. It has not finished the usage record. |
| `administrator_resolved` | Starport has the decision and the usage record. |
| `correction_pending` | Starport applies a correction. |
| `correction_review_required` | The evidence changed after the correction was made. Read the job and make a new correction. |
| `correction_reporting_pending` | Starport applied a correction. It has not finished the usage record. |
| `provider_evidence_review_required` | A late provider answer does not agree with the decision. Read the job and make a correction. |

A correction is possible for 90 days. For a job with a budget reservation, the 90 days start when the original charge settles. For other jobs, they start at the decision. After that, the `GET` response has `"correction_unavailable_reason": "correction_horizon_expired"`.

### Record a no-charge decision

**Audience:** an administrator who closes a video job that shows `"submission_status": "unconfirmed"` and `"owner_deadline_status": "passed"`.

**Before you start:** Set `STARPORT_URL` and `STARPORT_ADMIN_KEY`. Refer to [Use an admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key). Get the account ID and the job ID. Get evidence from the provider that it did not charge for the job.

**Steps:**

1. Read the job and keep its binding:

   ```bash
   BINDING=
   curl --fail-with-body -o reconciliation.json \
     -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
     "$STARPORT_URL/api/v1/admin/accounts/<account-id>/videos/<job-id>/reconciliation" \
     && BINDING=$(jq -er '.binding // empty' reconciliation.json)
   ```

2. Record the decision:

   ```bash
   test -n "$BINDING" && jq -n --arg binding "$BINDING" '{
     decision_id: "<decision-id>",
     binding: $binding,
     evidence_reference: "<provider-billing-record>",
     reason: "The provider billing record shows no charge for this job.",
     disposition: "no_charge",
     tokens: 0
   }' | curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
     -H "Content-Type: application/json" \
     -d @- \
     -o decision.json \
     "$STARPORT_URL/api/v1/admin/accounts/<account-id>/videos/<job-id>/reconciliation" \
     && jq '{status, accounted, decision: .decision.disposition}' decision.json \
     && jq -e '(.status | IN("administrator_recorded", "administrator_resolved")) and .decision.disposition == "no_charge"' decision.json
   ```

**Expected result:** Step 2 shows `"status": "administrator_recorded"` or `"administrator_resolved"`, and `"decision": "no_charge"`, and then prints `true`. It prints `false` and returns a nonzero status for another result. The job shows `"status": "failed"` and no longer counts toward the `outstanding_jobs` limit. These results are derived from the code.

**If it fails:** Each error from the reconciliation routes has the `{"error":{"message":"...","type":"..."}}` shape. A refusal of the authentication check comes before the route and uses the OpenRouter error object. Refer to [Errors and limits](errors-and-limits.md#error-bodies).

- `400` with `Provide the current binding and complete usage or no-charge evidence` means that the binding is old, a field is missing, or `quantities` do not match the `valuation`. Read the job again.
- `401` with `Missing API key` and the type `authentication_error` means that the gateway requires authentication, and the request has no gateway API key and no console session.
- `401` with `Authenticate an administrator before accessing video reconciliation.` and the type `invalid_request_error` means that authentication is `disabled` on the gateway. Then each request runs as the anonymous caller, also a request with a gateway API key. The anonymous caller cannot use these routes, also when its scopes include `admin`. Refer to [Authentication modes](../operate-starport/authentication.md#authentication-modes).
- `404` with `Video job not found` means that the account ID or the job ID is incorrect.
- `409` with `Retained evidence requires administrator review` means that the job has another decision or a provider answer. Read the job again.
- `409` with `The 90-day correction deadline passed` means that a correction is no longer possible.
- `503` with `Reconciliation is pending` means that Starport did not finish the decision. Read the job before you send it again.

**Related settings:** None. The `outstanding_jobs` limit is an account or key limit.
