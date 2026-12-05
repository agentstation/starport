#!/usr/bin/env bash
# Seed a running v1.2.1 gateway through its own admin and public API.
#
# scripts/build-upgrade-source-fixture.sh calls this script. Every write goes
# through an HTTP route of the source release, so the stores hold the bytes
# that release writes. The provider upstream is the fixture stub, which the
# fixture catalog names as the deepinfra base URL.
#
# Environment:
#   UPGRADE_SEED_GATEWAY    gateway base URL, for example http://127.0.0.1:59004
#   UPGRADE_SEED_ADMIN_KEY  the key that `starport init` printed
#   UPGRADE_SEED_STATE      directory for the seed summary (seed.json) and
#                           the account key value (account-key)
#   UPGRADE_SEED_PDF        a PDF with a text layer, for the extraction cache
#
# seed.json holds IDs only. account-key holds the value of the acct-alpha
# gateway API key alpha-key, which the release generated. The builder moves it
# into the test secrets of the manifest, next to the admin key.
#
# The script ends with the requests that write expiring keys (rate limits,
# provider latency, provider health), so the caller must stop the gateway and
# dump the stores within one minute.

set -euo pipefail

gateway=${UPGRADE_SEED_GATEWAY:?set UPGRADE_SEED_GATEWAY}
admin=${UPGRADE_SEED_ADMIN_KEY:?set UPGRADE_SEED_ADMIN_KEY}
state=${UPGRADE_SEED_STATE:?set UPGRADE_SEED_STATE}
pdf=${UPGRADE_SEED_PDF:?set UPGRADE_SEED_PDF}
mkdir -p "$state"

# call METHOD PATH TOKEN EXPECTED-STATUS [JSON-BODY | @FILE]
# Prints the response body. Exits when the status differs.
call() {
	local method=$1 path=$2 token=$3 expected=$4 body=${5-}
	local response status
	response=$(mktemp "$state/response.XXXXXX")
	local args=(-sS -o "$response" -w '%{http_code}' -X "$method" "$gateway$path" -H "Authorization: Bearer $token")
	if [[ -n $body ]]; then
		args+=(-H 'Content-Type: application/json' --data-binary "$body")
	fi
	status=$(curl "${args[@]}")
	if [[ $status != "$expected" ]]; then
		printf 'seed: %s %s returned HTTP %s, want %s\n' "$method" "$path" "$status" "$expected" >&2
		cat "$response" >&2
		rm -f "$response"
		exit 1
	fi
	cat "$response"
	rm -f "$response"
}

# upload TOKEN PURPOSE FILE prints the file ID.
upload() {
	local response status
	response=$(mktemp "$state/response.XXXXXX")
	status=$(curl -sS -o "$response" -w '%{http_code}' "$gateway/v1/files" -H "Authorization: Bearer $1" \
		--form-string "purpose=$2" -F "file=@$3")
	if [[ $status != 200 ]]; then
		printf 'seed: upload %s returned HTTP %s\n' "$3" "$status" >&2
		cat "$response" >&2
		exit 1
	fi
	jq -er .id "$response"
	rm -f "$response"
}

# wait_for TOKEN PATH JQ-FILTER EXPECTED prints nothing; it polls for up to
# 300 seconds until the filter prints the expected value.
wait_for() {
	local token=$1 path=$2 filter=$3 expected=$4 value=""
	for _ in $(seq 1 300); do
		value=$(call GET "$path" "$token" 200 | jq -r "$filter")
		[[ $value == "$expected" ]] && return 0
		sleep 1
	done
	printf 'seed: %s stayed at %s, want %s\n' "$path" "$value" "$expected" >&2
	exit 1
}

chat_body() { # chat_body TEXT
	jq -cn --arg text "$1" '{model: "qwen/qwen3-14b", provider: {only: ["deepinfra"]}, messages: [{role: "user", content: $text}]}'
}

# --- Accounts, a template, and the people plane -------------------------------
call POST /api/v1/admin/accounts "$admin" 201 '{"id":"acct-alpha","name":"Alpha","limits":{"spend":{"limit":5000000000,"interval":"month"},"tokens":{"limit":1000000,"interval":"day"},"stored_bytes":10485760,"outstanding_jobs":3}}' >/dev/null
call POST /api/v1/admin/accounts "$admin" 201 '{"id":"acct-beta","name":"Beta","limits":{"spend":{"limit":1000000000,"interval":"week"}}}' >/dev/null
call POST /api/v1/admin/account-templates "$admin" 201 '{"id":"tmpl-standard","name":"Standard","limits":{"spend":{"limit":2000000000,"interval":"month"}}}' >/dev/null
team_id=$(call POST /api/v1/admin/teams "$admin" 201 '{"name":"Team Alpha","budget":{"limit":2000000000,"interval":"month"}}' | jq -er '.id // .team.id')
call POST /api/v1/admin/account-grants "$admin" 201 "$(jq -cn --arg team "$team_id" '{account_id: "acct-alpha", team_id: $team}')" >/dev/null

# --- Gateway API keys ---------------------------------------------------------
alpha_key=$(call POST /api/v1/admin/keys "$admin" 201 '{"name":"alpha-key","account_id":"acct-alpha","scopes":["chat:write","files:write","files:read","models:read","videos:write","batches:write"],"limits":{"spend":{"limit":1000000000,"interval":"day"}}}' | jq -er .key.key)
beta_key=$(call POST /api/v1/admin/keys "$admin" 201 '{"name":"beta-key","account_id":"acct-beta","scopes":["chat:write"]}' | jq -er .key.key)
# The upgrade test sends a request with this account-scoped key.
(umask 077 && printf '%s' "$alpha_key" >"$state/account-key")

# --- Provider credentials: two shared, one BYOK -------------------------------
call POST /api/v1/providers/deepinfra/credentials "$admin" 201 '{"credentials":{"api-key":"fixture-shared-open"},"label":"shared-open","access":"open"}' >/dev/null
call POST /api/v1/providers/deepinfra/credentials "$admin" 201 '{"credentials":{"api-key":"fixture-shared-granted"},"label":"shared-granted","access":"granted","grants":["acct-alpha"]}' >/dev/null
call PUT /api/v1/accounts/acct-beta/byok/deepinfra "$admin" 200 '{"credentials":{"api-key":"fixture-byok-beta"}}' >/dev/null

# --- Presets with a second revision -------------------------------------------
call POST /api/v1/presets "$admin" 201 '{"name":"su1-preset","description":"Fixture preset","config":{"model":"qwen/qwen3-14b","system":"Reply briefly."}}' >/dev/null
call PUT /api/v1/presets/su1-preset "$admin" 200 '{"description":"Fixture preset, revision 2","config":{"model":"qwen/qwen3-14b","system":"Reply briefly.","temperature":0.2},"revision":1}' >/dev/null

# --- Authentication mode ------------------------------------------------------
call PUT /api/v1/admin/auth/mode "$admin" 200 '{"mode":"required"}' >/dev/null

# --- Files --------------------------------------------------------------------
printf 'upgrade fixture user data\n' >"$state/notes.txt"
notes_file=$(upload "$alpha_key" user_data "$state/notes.txt")

# --- Chats: usage, response cache, BYOK ---------------------------------------
call POST /api/v1/chat/completions "$alpha_key" 200 "$(chat_body 'hello su1')" >/dev/null
call POST /api/v1/chat/completions "$alpha_key" 200 "$(chat_body 'hello su1')" >/dev/null
call POST /api/v1/chat/completions "$beta_key" 200 "$(chat_body 'hello beta')" >/dev/null

# --- Extraction cache ---------------------------------------------------------
# v1.2.1 reads the document and caches the text before it plans the route.
# No deepinfra model reads document input, so the route refusal (400) comes
# after the extraction record exists.
jq -cn --arg data "data:application/pdf;base64,$(base64 <"$pdf" | tr -d '\n')" \
	'{model: "qwen/qwen3-14b", provider: {only: ["deepinfra"]}, plugins: [{id: "file-parser", pdf: {engine: "native"}}],
	  messages: [{role: "user", content: [{type: "text", text: "summarize the fixture"}, {type: "file", file: {filename: "fixture.pdf", file_data: $data}}]}]}' \
	>"$state/document-chat.json"
call POST /api/v1/chat/completions "$alpha_key" 400 "@$state/document-chat.json" >/dev/null

# --- Video jobs: one that completes, one that stays outstanding ---------------
pending_job=$(call POST /v1/videos "$alpha_key" 200 '{"model":"alibaba/wan2.2-t2v-a14b","prompt":"fixture pending clip"}' | jq -er .id)
finished_job=$(call POST /v1/videos "$alpha_key" 200 '{"model":"alibaba/wan2.2-t2v-a14b","prompt":"fixture finish clip"}' | jq -er .id)

# --- Batch --------------------------------------------------------------------
for line in a b; do
	jq -cn --arg id "fixture-$line" --arg text "batch $line" \
		'{custom_id: $id, method: "POST", url: "/v1/chat/completions", body: {model: "qwen/qwen3-14b", messages: [{role: "user", content: $text}]}}'
done >"$state/batch.jsonl"
batch_input=$(upload "$alpha_key" batch "$state/batch.jsonl")
batch_id=$(call POST /v1/batches "$alpha_key" 200 "$(jq -cn --arg file "$batch_input" '{input_file_id: $file, endpoint: "/v1/chat/completions", completion_window: "24h"}')" | jq -er .id)

wait_for "$alpha_key" "/v1/batches/$batch_id" .status completed
wait_for "$alpha_key" "/v1/videos/$finished_job" .status completed
wait_for "$alpha_key" "/v1/videos/$pending_job" .status in_progress

# --- Expiring keys last -------------------------------------------------------
# A new key opens a fresh rate-limit window, so its record outlives the dump.
final_key=$(call POST /api/v1/admin/keys "$admin" 201 '{"name":"final-key","account_id":"acct-alpha","scopes":["chat:write"]}' | jq -er .key.key)
call POST /api/v1/chat/completions "$final_key" 200 "$(chat_body 'final latency sample')" >/dev/null
# The stub answers 503 to this text, so the gateway writes a health record.
status=$(curl -sS -o /dev/null -w '%{http_code}' "$gateway/api/v1/chat/completions" -H "Authorization: Bearer $final_key" \
	-H 'Content-Type: application/json' --data-binary "$(chat_body 'su1-fail health sample')")
if [[ $status != 5* ]]; then
	printf 'seed: the failing chat returned HTTP %s, want 5xx\n' "$status" >&2
	exit 1
fi

jq -n --arg team "$team_id" --arg notes "$notes_file" --arg batch "$batch_id" --arg input "$batch_input" \
	--arg pending "$pending_job" --arg finished "$finished_job" --arg failing "$status" \
	'{team_id: $team, notes_file: $notes, batch_id: $batch, batch_input_file: $input, pending_job: $pending, finished_job: $finished, failing_chat_status: ($failing | tonumber)}' \
	>"$state/seed.json"
