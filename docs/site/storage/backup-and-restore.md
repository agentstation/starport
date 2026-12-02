---
title: Back up and restore
area: storage
order: 2
summary: Capture a backup set of a stopped deployment, verify it, restore it through coordinated recovery, and adopt a closed shared deployment in place.
---

A Starport backup set is a directory that holds each storage role of one stopped deployment. Verify each set before you trust it, and keep its digest outside the set.

Select the procedure for your task:

| Task | Procedure |
| --- | --- |
| Capture the state of a deployment before a change, or on a schedule | [Back up a stopped deployment](#back-up-a-stopped-deployment) |
| Put a backup set into new, empty stores | [Restore a backup set](#restore-a-backup-set) |
| Continue a restore after `backup activate` ended without a reply | [Recover a lost activation reply](#recover-a-lost-activation-reply) |
| Open a closed shared deployment with its live stores, for example after a Valkey restart | [Adopt a populated deployment in place](#adopt-a-populated-deployment-in-place) |
| Copy the data of a local gateway | [Copy a local data directory](#copy-a-local-data-directory) |

## Recovery terms

| Term | Meaning |
| --- | --- |
| Writer fence | An external control that stops a process that writes to the stores and prevents its restart. Examples are a stopped service unit, a scaled-down deployment, or a blocked network path. Starport cannot make a fence. |
| Fencing evidence | A text reference to the proof of the fence, such as a change ticket. It is not a secret. |
| Recovery approval | A record in the stores that permits a shared gateway to start. `starport backup close` closes it. A recovery activation opens it again. |
| Recovery epoch | A number in the recovery approval record. A recovery selects a higher epoch, so an older approval cannot open the deployment again. |
| Import barrier | A marker that a restore writes into each target store. A gateway refuses a store with a barrier. The activation removes the barriers. |

A local gateway does not read the recovery approval. A closed approval does not stop a local start, so the writer fence is mandatory for each recipe.

## Contents of a backup set

A backup set holds these artifacts. Each artifact has a SHA-256 digest in the manifest.

- A portable image of the KV store.
- An image of the relational store.
- An archive of the file bytes.
- The selected local files.

The set does not hold the master key. It holds only a reference to the key. Without the key, verification and restore cannot decrypt the stored provider credentials.

## Back up a stopped deployment

**Audience:** an operator who must capture the state of a deployment before a change, or on a schedule.

**Before you start:**

- Make sure that the deployment uses persistent storage. `starport dev --ephemeral` has no backup.
- Use the same configuration as the gateway. The command reads the stores from the configuration.
- Keep the master key in a secret source. Write down its reference, such as `aws-secrets-manager:my-master-key`.
- Create a private parent directory with mode `0700`. The destination must be a new absolute directory under it.
- Select an operation ID and a fencing evidence reference.

**Steps:**

1. Stop every writer: each gateway, each background worker, and each source acquisition process. Fence the writers so that they cannot start again.
2. Set the values of this operation:

   ```bash
   export OPERATION="backup-2026-12-01"
   export FENCE_REF="change-1234"
   export KEY_REF="aws-secrets-manager:my-master-key"
   export BACKUP_DIR="/private/backups/$OPERATION"
   ```

3. Close recovery approval:

   ```bash
   starport backup close
   ```

4. Capture the stores and files:

   ```bash
   starport backup create \
     --destination "$BACKUP_DIR" \
     --operation "$OPERATION" \
     --fencing-evidence "$FENCE_REF" \
     --key-reference "$KEY_REF" \
     --json
   ```

5. Copy `manifest_sha256` and `deployment_id` from the output to a location outside the backup set.
6. Verify the set:

   ```bash
   starport backup verify \
     --directory "$BACKUP_DIR" \
     --manifest-sha256 "$BACKUP_SHA256"
   ```

   Set `BACKUP_SHA256` to the retained `manifest_sha256` value before you run the command.

**Expected result:** `backup close` prints `Recovery approval is closed for <deployment> at epoch <n>.` The verify command prints a line like this example:

```text
Verified <count> artifacts for <deployment> at recovery epoch <n>.
```

The output also shows counts of credential values, file records, accounts, users, teams, keys, and budget records. Compare the counts with the size of the deployment. Read each line about unconfirmed provider submissions, held reservations, and unknown budget histories. Keep unresolved work for reconciliation. Verification does not approve recovery or a retry.

**If it fails:**

- `backup create` refuses an open approval. Run step 3 again.
- `backup create` refuses a destination that exists. Select a new directory.
- `backup verify` refuses a missing, changed, or extra file. Do not use that set.
- `backup create` and `backup verify` need the configured master key. Supply the same key as the source deployment.

**Related settings:** `STARPORT_SECURITY_MASTER_KEY`, `STARPORT_DEPLOYMENT_ID`, `STARPORT_STORAGE_MODE`, `STARPORT_STORAGE_SQL_MODE`, and `STARPORT_FILES_BACKEND`.

The approval stays closed after a backup. A shared gateway then refuses to start. To open a closed shared deployment with its live stores, [adopt it in place](#adopt-a-populated-deployment-in-place). To put the set into other stores, [restore it](#restore-a-backup-set). A local gateway starts again without an approval change.

## Restore a backup set

A restore is a coordinated recovery. It imports the backup set into empty target stores, writes a history package, and activates the target. Keep every writer fenced until the activation is complete and a new gateway is ready.

**Audience:** an operator who must restore a deployment, or move a local deployment to the shared recipe.

**Before you start:**

- Keep the verified backup set and its retained `manifest_sha256` value.
- Write the target configuration. Use the same `STARPORT_DEPLOYMENT_ID` and the same master key as the source deployment. The target KV, SQL, and blob stores must be empty. Give each gateway a new, empty catalog state directory.
- Do not run `starport fleet init` on the target stores. The activation approves them.
- Keep the source deployment fenced. Keep every target gateway stopped.
- Select a new restore operation ID. Use it for every step of this restore and for each retry.
- Set `STARPORT_URL` to the URL of the target gateway, such as `http://127.0.0.1:7827`.
- Create the private directories. Each path must be absolute. Keep each directory separate from the backup set:

  ```bash
  install -d -m 0700 /private/recovery \
    /private/recovery/scratch \
    /private/recovery/independent-history \
    /private/recovery/history-journal \
    /private/recovery/activation \
    /private/recovery/evidence
  ```

- Put a copy of the fencing proof of the source writers into `/private/recovery/evidence/source-stop.log`. The history package records its digest.

**Steps:**

1. Set the values of this restore. Run every later command with the target configuration:

   ```bash
   export BACKUP_DIR="/private/backups/backup-2026-12-01"
   export BACKUP_SHA256="retained-manifest-sha256"
   export OPERATION="restore-2026-12-01"
   export FENCE_REF="change-1235"
   ```

2. Verify the set against the retained digest:

   ```bash
   starport backup verify --directory "$BACKUP_DIR" --manifest-sha256 "$BACKUP_SHA256"
   ```

3. Import the set into the target stores:

   ```bash
   starport backup prepare \
     --directory "$BACKUP_DIR" \
     --manifest-sha256 "$BACKUP_SHA256" \
     --scratch /private/recovery/scratch \
     --files-directory /private/recovery/prepared-files \
     --operation "$OPERATION" \
     --fencing-evidence "$FENCE_REF" \
     --json > /private/recovery/prepare.json
   jq '.prepared.boundary' /private/recovery/prepare.json
   ```

   The boundary has `DeploymentID`, `Epoch`, `Evidence`, and `BackendID`. Keep these values. The import barriers stay, so a gateway refuses to start.

4. Make the local admin token of the target. The token in the backup stays inactive, and the activation refuses a target without a current token:

   ```bash
   starport auth rotate --no-secret
   ```

5. With Valkey, record the identity of the Valkey primary. Add the TLS options of your service to `valkey-cli`. With Badger, set the value to an empty string:

   ```bash
   RUN_ID=$(valkey-cli -u "$STARPORT_STORAGE_VALKEY_URL" INFO server | tr -d '\r' | sed -n 's/^run_id://p')
   REPLID=$(valkey-cli -u "$STARPORT_STORAGE_VALKEY_URL" INFO replication | tr -d '\r' | sed -n 's/^master_replid://p')
   export VALKEY_INCARNATION="$RUN_ID:$REPLID"
   ```

6. Inspect the closed import. Supply the boundary values from step 3. A restore that has not replayed history uses sequence `0` for each store. The destination must be a new directory:

   ```bash
   starport backup inspect-import \
     --directory "$BACKUP_DIR" \
     --manifest-sha256 "$BACKUP_SHA256" \
     --scratch /private/recovery/scratch \
     --operation "$OPERATION" \
     --fencing-evidence "$FENCE_REF" \
     --destination /private/recovery/inspection \
     --expected-deployment "$(jq -r '.prepared.boundary.DeploymentID' /private/recovery/prepare.json)" \
     --expected-recovery-epoch "$(jq -r '.prepared.boundary.Epoch' /private/recovery/prepare.json)" \
     --expected-recovery-evidence "$(jq -r '.prepared.boundary.Evidence' /private/recovery/prepare.json)" \
     --expected-recovery-backend "$(jq -r '.prepared.boundary.BackendID' /private/recovery/prepare.json)" \
     --kv-replay-sequence 0 --sql-replay-sequence 0 --blob-replay-sequence 0 \
     --valkey-incarnation "$VALKEY_INCARNATION" \
     --json > /private/recovery/inspection.json
   export TARGET_SHA256="$(jq -r '.target_sha256' /private/recovery/inspection.json)"
   ```

7. Write the history package. The values of `--through`, `--highest-epoch`, and the references come from your records of the source stop. Refer to [History package](#history-package):

   ```bash
   starport backup write-history \
     --directory "$BACKUP_DIR" \
     --manifest-sha256 "$BACKUP_SHA256" \
     --scratch /private/recovery/scratch \
     --operation "$OPERATION" \
     --fencing-evidence "$FENCE_REF" \
     --history-directory /private/recovery/independent-history \
     --expected-target-sha256 "$TARGET_SHA256" \
     --valkey-incarnation "$VALKEY_INCARNATION" \
     --mode planned_migration --disposition replay_complete \
     --through 2026-12-01T18:00:00Z \
     --end-reference "change-1235/source-stopped" \
     --highest-epoch 7 --epoch-reference "change-1235/epoch-record" \
     --epoch-operator "ops-oncall" \
     --evidence-file source-stop=/private/recovery/evidence/source-stop.log=change-1235 \
     --epoch-evidence source-stop \
     --operator "ops-oncall" \
     --attestation-reference "change-1235/interval-review" \
     --writers-fenced --admitted-work-accounted --complete-interval \
     --json > /private/recovery/history.json
   export HISTORY_SHA256="$(jq -r '.history_sha256' /private/recovery/history.json)"
   ```

   Keep `history_sha256` outside the package.

8. Write the activation request file. Refer to [Activation request](#activation-request) for each field:

   ```bash
   jq -n \
     --arg dir "$BACKUP_DIR" --arg manifest "$BACKUP_SHA256" \
     --arg op "$OPERATION" --arg fence "$FENCE_REF" \
     --arg history "$HISTORY_SHA256" --arg target "$TARGET_SHA256" \
     --arg incarnation "$VALKEY_INCARNATION" \
     '{Prepare: {Directory: $dir, ManifestSHA256: $manifest, ScratchDirectory: "/private/recovery/scratch",
         Operation: {ID: $op, FencingEvidence: $fence}, FilesDirectory: "/private/recovery/prepared-files"},
       History: {Directory: $dir, ManifestSHA256: $manifest, ScratchDirectory: "/private/recovery/scratch",
         Operation: {ID: $op, FencingEvidence: $fence},
         HistoryDirectory: "/private/recovery/independent-history", HistorySHA256: $history,
         ExpectedTargetSHA256: $target, JournalDirectory: "/private/recovery/history-journal",
         ValkeyIncarnation: $incarnation,
         Attestation: {operator: "ops-oncall", reference: "change-1235/interval-review",
           writers_fenced: true, admitted_work_accounted: true, complete_interval: true}},
       ActivationDirectory: "/private/recovery/activation",
       PreserveTargetWorkspace: true, ExpectedDecisionSHA256: ""}' \
     > /private/recovery/activation-request.json
   chmod 0600 /private/recovery/activation-request.json
   ```

9. Activate the target:

   ```bash
   starport backup activate \
     --request-file /private/recovery/activation-request.json \
     --timeout 15m --json
   ```

   Keep `decision_sha256` from the reply outside the deployment. If the reply is lost, refer to [Recover a lost activation reply](#recover-a-lost-activation-reply).

10. Start one gateway with the target configuration. Check readiness before you permit traffic or remove a fence:

    ```bash
    curl -fsS "$STARPORT_URL/health/ready"
    ```

11. Send one request with a gateway API key of the source deployment. Set `STARPORT_API_KEY` to a key with the `models:read` scope:

    ```bash
    curl -sS -o /dev/null -w '%{http_code}\n' \
      -H "Authorization: Bearer $STARPORT_API_KEY" \
      "$STARPORT_URL/v1/models"
    ```

**Expected result:** `backup activate` reports `completed_phases` 3, `historically_complete` true, `current_admission_valid` true, and `restricted` false. `/health/ready` returns `200`. The request with the restored gateway API key returns `200`, which proves that the target admits the restored key.

**If it fails:**

- `backup prepare` refuses a KV store, a SQL store, or an object store that holds records. The refusal does not change those records. Use empty stores.
- `backup prepare` refuses a target with a different deployment ID or a different master key.
- `backup inspect-import` refuses a destination that exists. Select a new directory.
- `backup write-history` refuses a target with a different digest. After a failure, remove the partial history directory, create it again empty, and run the step again.
- `backup inspect-import` and `backup activate` refuse a SQL approval record that changed after preparation.
- `backup activate` refuses a target without a current local admin token. Run step 4, and then run step 9 again.
- The readiness check fails. Keep every fence. Read [Activation result](#activation-result) and run `backup activation-status`.
- The request returns `401`. The target does not hold the key. Compare the key counts of `backup verify` and `backup inspect-import`.

**Related settings:** `STARPORT_DEPLOYMENT_ID`, `STARPORT_SECURITY_MASTER_KEY`, `STARPORT_CATALOG_STATE_DIR`, and the storage settings of the target.

The activation keeps admission closed through history replay and catalog preparation. It releases the blob store first, the KV store second, and the SQL store last. It does not start a gateway or send provider requests. The `--timeout` value limits one run of the command. It is not a recovery-time objective.

### History package

The history package records the external facts of the interval between the backup and the restore. `starport backup write-history` writes it. The package holds two steps: the final KV authorization from the backup, and the final SQL authorization from the closed target. The command records the SHA-256 digest and size of each evidence file. It does not copy the files. It changes no target store and approves no admission.

| Option | Values and rules |
| --- | --- |
| `--mode` | `planned_migration` for a controlled stop, or `disaster_recovery` after a loss. |
| `--disposition` | `replay_complete` permits activation. `remain_restricted` records the interval, and activation then refuses. Use it when you cannot account for the interval. |
| `--through` | The RFC 3339 end of the interval. It cannot be before the backup finished. |
| `--highest-epoch` | The highest recovery epoch that any source used. It cannot be below the backup epoch. |
| `--evidence-file` | `id=path` or `id=path=reference`. Repeat it for each file. The path cannot contain `=`. |
| `--writers-fenced`, `--admitted-work-accounted`, `--complete-interval` | Attestations of external facts. Starport cannot prove them. Set them only after you check the complete interval and each request that the source admitted. |

The command writes no step for activity after the backup. If the source admitted work after the backup, this package cannot account for it. A missing history cannot prove zero spend, restored permission, or a safe provider retry.

`starport backup apply-history` alone does not prepare the catalog or activate stores. Do not run it before this procedure.

### Activation request

The request file is a private JSON file of 64 KiB or smaller. On POSIX systems, the file has mode `0600` in a directory with mode `0700`. On Windows, use a private directory with owner-only access control lists. Do not put the master key in the file.

| Field | Rule |
| --- | --- |
| `Prepare` | The backup directory, manifest digest, scratch directory, operation, and files directory of step 3. |
| `History` | The same backup directory, manifest digest, scratch directory, and operation as `Prepare`. It adds the history directory and digest, the target digest, the history journal directory, the Valkey identity, and the attestation. |
| `History.ExpectedTargetSHA256` | For a restore, `target_sha256` from the import inspection of step 6. For an adoption, `target_sha256` from the `write-history` result. It cannot be empty. |
| `History.Attestation.complete_interval` | Must be `true`. |
| `ActivationDirectory` | A private directory apart from the backup, file, history, and journal directories. |
| `PreserveTargetWorkspace` | Must be `true`. |
| `ExpectedDecisionSHA256` | An empty string for the first run. |

Each path must be absolute and canonical. Unknown JSON members, invalid paths, and conflicting digests fail before the command loads the configuration. Keep the request, the decision, the history, and the native receipts unchanged across retries.

### Recover a lost activation reply

**Audience:** an operator whose `backup activate` command ended without a reply, for example after a lost terminal session.

**Before you start:** Keep every fence. Keep the original request file unchanged. Do not start a new operation, and do not send a provider request again.

**Steps:**

1. Read the sealed decision of the original run. Check that it names the retained backup and history digests:

   ```bash
   jq -r '.preparation.request.Prepare.ManifestSHA256, .preparation.request.History.HistorySHA256' \
     /private/recovery/activation/decision.json
   ```

2. Calculate the decision digest. Use `sha256sum` on Linux:

   ```bash
   shasum -a 256 /private/recovery/activation/decision.json
   ```

   Keep the digest outside the deployment as `RETAINED_DECISION_SHA256`.

3. Read the status of the sealed decision:

   ```bash
   starport backup activation-status \
     --request-file /private/recovery/activation-request.json \
     --decision-sha256 "$RETAINED_DECISION_SHA256" --timeout 15m --json
   ```

4. If `completed_phases` is less than 3, run the same activation again with the retained digest:

   ```bash
   starport backup activate \
     --request-file /private/recovery/activation-request.json \
     --decision-sha256 "$RETAINED_DECISION_SHA256" --timeout 15m --json
   ```

**Expected result:** Step 1 prints the retained `BACKUP_SHA256` and `HISTORY_SHA256` values. The status and the retry report the same `decision_sha256`. After the retry, `completed_phases` is 3.

**If it fails:** If step 1 prints other digests, or if `decision.json` is missing, do not trust the file as operator approval. Keep the fences and the evidence, and inspect the activation directory before you continue. A completed history journal that does not match the request also needs inspection. Do not delete its evidence to force a new activation.

### Activation result

| Result field | Meaning |
| --- | --- |
| `completed_phases` | The recorded native release phases, from 0 through 3. |
| `historically_complete` | The retained decision completed its release phases. |
| `current_admission_valid` | The current catalog permission and the deployment approval pass inspection. |
| `restricted` | The deployment must stay restricted. |
| `next_action` | The operator action that the current inspection requires. |

Historical completion does not prove current permission. A later withdrawal can leave `historically_complete` true and `current_admission_valid` false. Status does not renew permission or change recovery state. An error prints no completion receipt. A ready gateway does not prove caller credentials, account permission, or budget. Keep uncertain provider work and held reservations for audited reconciliation.

## Adopt a populated deployment in place

Adoption opens a closed shared deployment with its live stores in place. It copies no data. Use it when the live stores hold the data that the deployment must keep, for example after a Valkey restart or a Valkey promotion. It uses the phases of activation: catalog preparation, the final authorization steps, the decision seal, ordered release, and approval.

**Audience:** an operator of a shared deployment that is closed after a Valkey restart, a Valkey promotion, or a backup.

**Before you start:**

- The deployment uses Valkey, PostgreSQL, and object storage. Badger, SQLite, and the local filesystem refuse adoption. The shared configuration refuses MySQL with Valkey.
- Before you close approval, keep a copy of the last open approval record outside the deployment. This record is the prior approval. Starport has no command that reads it. You need its deployment ID, epoch, backend identity, and evidence.
- Configure a new, empty catalog state directory in `STARPORT_CATALOG_STATE_DIR`. The live directory holds the catalog of the prior approval, and adoption refuses it. Keep the old directory with the fenced gateway.
- Keep the master key reference of the deployment, and a fencing evidence reference for this adoption.
- Set `STARPORT_URL` to the URL of the gateway that you start after the adoption, and `STARPORT_API_KEY` to an existing gateway API key with the `models:read` scope.
- Create the private directories of the adoption. Each path must be absolute. Keep the preparation directory apart from the activation, backup, file, history, journal, and scratch directories:

  ```bash
  install -d -m 0700 /private/adoption \
    /private/adoption/scratch \
    /private/adoption/independent-history \
    /private/adoption/history-journal \
    /private/adoption/activation \
    /private/adoption/evidence \
    /private/adoption/preparation
  ```

- Put a copy of the fencing proof of the writers into `/private/adoption/evidence/writers-fenced.log`. The history package records its digest.

**Steps:**

1. Fence every writer. This includes each gateway, each background worker, source acquisition, each database writer, and the old Valkey primary.
2. Set the values of this adoption. Run every later command with the configuration of the deployment. Set the four `PRIOR_` values from the retained prior approval:

   ```bash
   export CAPTURE_OPERATION="adopt-capture-2026-12-01"
   export OPERATION="adopt-2026-12-01"
   export FENCE_REF="change-1236"
   export KEY_REF="aws-secrets-manager:my-master-key"
   export BACKUP_DIR="/private/backups/$CAPTURE_OPERATION"
   export PRIOR_DEPLOYMENT="prod-gateway"
   export PRIOR_EPOCH="6"
   export PRIOR_BACKEND="prior-backend-identity"
   export PRIOR_EVIDENCE="prior-approval-evidence"
   ```

3. Close approval, capture the live deployment, and verify the capture. This capture is the backup of the adoption:

   ```bash
   starport backup close
   starport backup create \
     --destination "$BACKUP_DIR" \
     --operation "$CAPTURE_OPERATION" \
     --fencing-evidence "$FENCE_REF" \
     --key-reference "$KEY_REF" \
     --json > /private/adoption/capture.json
   export BACKUP_SHA256="$(jq -r '.manifest_sha256' /private/adoption/capture.json)"
   starport backup verify --directory "$BACKUP_DIR" --manifest-sha256 "$BACKUP_SHA256"
   ```

   Copy `BACKUP_SHA256` to a location outside the deployment.

4. Record the identity of the current Valkey primary. Add the TLS options of your service to `valkey-cli`. After a restart or a promotion, this identity differs from the identity in the prior approval:

   ```bash
   RUN_ID=$(valkey-cli -u "$STARPORT_STORAGE_VALKEY_URL" INFO server | tr -d '\r' | sed -n 's/^run_id://p')
   REPLID=$(valkey-cli -u "$STARPORT_STORAGE_VALKEY_URL" INFO replication | tr -d '\r' | sed -n 's/^master_replid://p')
   export VALKEY_INCARNATION="$RUN_ID:$REPLID"
   ```

5. Write the history package for the capture. Adoption has no import inspection, so do not supply `--expected-target-sha256`. The command reads the live stores and returns their digest in `target_sha256`. Use `disaster_recovery` after a Valkey restart or a promotion, and `planned_migration` after a planned close. The other values come from your records of the interval. Refer to [History package](#history-package):

   ```bash
   starport backup write-history \
     --directory "$BACKUP_DIR" \
     --manifest-sha256 "$BACKUP_SHA256" \
     --scratch /private/adoption/scratch \
     --operation "$OPERATION" \
     --fencing-evidence "$FENCE_REF" \
     --history-directory /private/adoption/independent-history \
     --valkey-incarnation "$VALKEY_INCARNATION" \
     --mode disaster_recovery --disposition replay_complete \
     --through 2026-12-01T19:00:00Z \
     --end-reference "change-1236/writers-fenced" \
     --highest-epoch 7 --epoch-reference "change-1236/epoch-record" \
     --epoch-operator "ops-oncall" \
     --evidence-file writers-fenced=/private/adoption/evidence/writers-fenced.log=change-1236 \
     --epoch-evidence writers-fenced \
     --operator "ops-oncall" \
     --attestation-reference "change-1236/interval-review" \
     --writers-fenced --admitted-work-accounted --complete-interval \
     --json > /private/adoption/history.json
   export HISTORY_SHA256="$(jq -r '.history_sha256' /private/adoption/history.json)"
   export TARGET_SHA256="$(jq -r '.target_sha256' /private/adoption/history.json)"
   ```

   Keep `history_sha256` and `target_sha256` outside the package.

6. Write the adoption request file. `Activation` is a complete [activation request](#activation-request) for the capture. `History.ExpectedTargetSHA256` is the `target_sha256` value of step 5. `PriorApproval` is the retained prior approval:

   ```bash
   jq -n \
     --arg dir "$BACKUP_DIR" --arg manifest "$BACKUP_SHA256" \
     --arg op "$OPERATION" --arg fence "$FENCE_REF" \
     --arg history "$HISTORY_SHA256" --arg target "$TARGET_SHA256" \
     --arg incarnation "$VALKEY_INCARNATION" \
     --arg deployment "$PRIOR_DEPLOYMENT" --argjson epoch "$PRIOR_EPOCH" \
     --arg backend "$PRIOR_BACKEND" --arg evidence "$PRIOR_EVIDENCE" \
     '{Activation: {
         Prepare: {Directory: $dir, ManifestSHA256: $manifest, ScratchDirectory: "/private/adoption/scratch",
           Operation: {ID: $op, FencingEvidence: $fence}, FilesDirectory: "/private/adoption/prepared-files"},
         History: {Directory: $dir, ManifestSHA256: $manifest, ScratchDirectory: "/private/adoption/scratch",
           Operation: {ID: $op, FencingEvidence: $fence},
           HistoryDirectory: "/private/adoption/independent-history", HistorySHA256: $history,
           ExpectedTargetSHA256: $target, JournalDirectory: "/private/adoption/history-journal",
           ValkeyIncarnation: $incarnation,
           Attestation: {operator: "ops-oncall", reference: "change-1236/interval-review",
             writers_fenced: true, admitted_work_accounted: true, complete_interval: true}},
         ActivationDirectory: "/private/adoption/activation",
         PreserveTargetWorkspace: true, ExpectedDecisionSHA256: ""},
       PriorApproval: {DeploymentID: $deployment, Epoch: $epoch, Open: true,
         BackendID: $backend, Evidence: $evidence},
       PreparationDirectory: "/private/adoption/preparation",
       ExpectedPreparedSHA256: ""}' \
     > /private/adoption/adoption-request.json
   chmod 0600 /private/adoption/adoption-request.json
   ```

7. Prepare the adoption. Preparation places no claim:

   ```bash
   starport backup adopt prepare \
     --request-file /private/adoption/adoption-request.json \
     --timeout 15m --json > /private/adoption/prepare.json
   export RETAINED_PREPARED_SHA256="$(jq -r '.prepared_sha256' /private/adoption/prepare.json)"
   ```

8. Activate the adoption:

   ```bash
   starport backup adopt activate \
     --request-file /private/adoption/adoption-request.json \
     --prepared-sha256 "$RETAINED_PREPARED_SHA256" \
     --timeout 15m --json > /private/adoption/activate.json
   export RETAINED_DECISION_SHA256="$(jq -r '.decision_sha256' /private/adoption/activate.json)"
   ```

   Keep `RETAINED_PREPARED_SHA256` and `RETAINED_DECISION_SHA256` outside the deployment.

9. Inspect the adoption before you start a gateway:

   ```bash
   starport backup adopt inspect \
     --request-file /private/adoption/adoption-request.json \
     --prepared-sha256 "$RETAINED_PREPARED_SHA256" \
     --decision-sha256 "$RETAINED_DECISION_SHA256" --timeout 15m --json
   ```

10. Start one gateway with the same configuration and the new catalog state directory. Check readiness, and send one request with an existing gateway API key that has the `models:read` scope:

    ```bash
    curl -fsS "$STARPORT_URL/health/ready"
    curl -sS -o /dev/null -w '%{http_code}\n' \
      -H "Authorization: Bearer $STARPORT_API_KEY" \
      "$STARPORT_URL/v1/models"
    ```

11. Remove the fences only after the readiness check and the request pass.

**Expected result:** Step 9 reports `historically_complete` true, `current_admission_valid` true, and `restricted` false. The gateway is ready, and the request with an existing gateway API key returns `200`.

**If it fails:**

- Keep every fence after a failure. A failure before the first claim changes no record, object, or file. A failure after the claim keeps the claim. Do not delete its evidence.
- A failed `adopt activate` does not prove that approval is closed. The command can open the SQL approval and then fail before it records the last phase and prints the receipt. Keep every fence until step 9 reports `current_admission_valid` true and `restricted` false, and the readiness check of step 10 passes.
- If the reply of step 8 is lost, get the decision digest from the sealed decision. Do steps 1 and 2 of [Recover a lost activation reply](#recover-a-lost-activation-reply) with the decision file of the adoption, `/private/adoption/activation/decision.json`. Then run the exact retry with the unchanged request and both retained digests. A retry after a lost reply places no new claim:

  ```bash
  starport backup adopt activate \
    --request-file /private/adoption/adoption-request.json \
    --prepared-sha256 "$RETAINED_PREPARED_SHA256" \
    --decision-sha256 "$RETAINED_DECISION_SHA256" \
    --timeout 15m --json > /private/adoption/activate.json
  ```

- Preparation and the first claim refuse a catalog state directory that has an owner record. The error names the directory, and the refusal changes nothing. Configure a new, empty directory.
- A history package with a step before the final authorization steps refuses. Write a new package for the capture.
- A restored SQL database can hold an approval record below the KV authority. Then `backup create` writes its manifest and refuses the capture, and `backup verify` refuses that capture. Delete the refused capture files, and inspect the SQL database.
- After the gateway starts its catalog, `adopt inspect` reports `restricted` true and `current_admission_valid` false. Run inspection and retries before the start. After the start, the readiness check is the current evidence.

**Related settings:** `STARPORT_CATALOG_STATE_DIR`, `STARPORT_STORAGE_VALKEY_URL`, and `STARPORT_DEPLOYMENT_ID`.

Starport cannot detect a write that Valkey acknowledged and then lost in a restart or a promotion. Adoption copies no record, so a lost write stays lost. The attestation must cover the complete interval, which includes each lost write. After adoption, the closed approval stops dispatch through an old primary that stays reachable. It does not stop the old primary process.

## Restore limits

This release does not qualify restore or adoption for production. To move a populated local deployment to the shared recipe, refer to [Local data to the shared recipe](migration.md#local-data-to-the-shared-recipe).

## Copy a local data directory

For the local recipe, a file copy is also a backup. Stop Starport, then copy the Badger directory, the SQLite file and its `-wal` and `-shm` files, and the files directory. Copy the configuration file and keep the master key with them. Refer to [Files and paths](../configure/paths.md) for each location.
