---
title: Identity providers and account selection
area: operate-starport
order: 2
summary: Let people open the console through Google, GitHub, WorkOS SSO, or an OpenID Connect issuer, select the account that an identity session uses, and provision users and groups with SCIM.
---

An identity provider lets a person open a console session with an external sign-in. This topic tells you how to configure the providers, register the redirect address, select an account, give roles, and connect a directory with SCIM.

## Identity paths

Starport has three identity paths. You can configure one path or more.

| Path | Provider name | Settings |
| --- | --- | --- |
| OAuth application | `google` | `STARPORT_IDENTITY_OAUTH_GOOGLE_CLIENT_ID`, `STARPORT_IDENTITY_OAUTH_GOOGLE_CLIENT_SECRET` |
| OAuth application | `github` | `STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_ID`, `STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_SECRET` |
| Enterprise SSO | `workos` | `STARPORT_IDENTITY_WORKOS_API_KEY`, `STARPORT_IDENTITY_WORKOS_CLIENT_ID`, and an organization or a connection |
| OpenID Connect | `oidc` | `STARPORT_IDENTITY_OIDC_ISSUER_URL`, `STARPORT_IDENTITY_OIDC_CLIENT_ID`, and `STARPORT_IDENTITY_OIDC_CLIENT_SECRET` or `STARPORT_IDENTITY_OIDC_CLIENT_SECRET_REFERENCE` |

For WorkOS, set `STARPORT_IDENTITY_WORKOS_ORGANIZATION`, `STARPORT_IDENTITY_WORKOS_CONNECTION`, or both. One of the two is necessary.

For OpenID Connect, use any issuer that publishes a discovery document, for example an Okta, Entra ID, or Keycloak style issuer. Starport uses the authorization code flow with PKCE, state, and a nonce, and verifies the ID token signature against the issuer keys. These settings are optional:

- `STARPORT_IDENTITY_OIDC_EXTRA_SCOPES` adds scopes after `openid`, `email`, and `profile`.
- `STARPORT_IDENTITY_OIDC_GROUPS_CLAIM` names the ID token claim that holds the groups. The default is `groups`.
- `STARPORT_IDENTITY_OIDC_DISPLAY_NAME` sets the name that the console shows. The default is `OpenID Connect`.

The issuer URL must be the same as the `issuer` value in the discovery document at `<issuer>/.well-known/openid-configuration`. Copy it from there. These are examples of the shape:

| Issuer type | Example issuer URL |
| --- | --- |
| Okta style | `https://idp.example.com/oauth2/default` |
| Entra ID style | `https://<issuer-host>/<tenant-id>/v2.0` |
| Keycloak style | `https://idp.example.com/realms/<realm>` |

Each issuer type puts groups in the ID token in a different way. For an Okta style issuer, add a groups claim and request the scope that the claim needs. For an Entra ID style issuer, set the groups claim in the token configuration of the application. That claim holds group object IDs, not names, so use the IDs in the role settings.

`STARPORT_IDENTITY_OIDC_CLIENT_SECRET_REFERENCE` takes a secret reference, for example `env:OIDC_CLIENT_SECRET`. Set the secret or its reference, not both. Starport reads the reference one time and keeps the value in memory. After you rotate the secret, restart the gateway.

Starport keeps the identity records in the SQL store. Each sign-in updates the subject, email, and display name of the person. A person who signs in again gets the same user record.

## Redirect address

The redirect address is the callback that the provider sends the browser to. Its form is `<base>/console/identity/<provider>/callback`.

- `STARPORT_IDENTITY_CALLBACK_BASE_URL` sets `<base>`.
- If you do not set it, `<base>` is `http://<STARPORT_SERVER_HOST>:<STARPORT_SERVER_PORT>`.
- Behind a proxy or a domain, set the address that the browser reaches.

For WorkOS, add `<base>/console/identity/workos/callback` as a redirect address in the WorkOS dashboard. For OpenID Connect, register `<base>/console/identity/oidc/callback` as the redirect URI of the client at the issuer.

## Configure an identity provider

**Audience:** An operator who lets people open the console with an external sign-in.

**Before you start:**

- Register an OAuth application with Google or GitHub, get a WorkOS API key and client, or register a client at an OpenID Connect issuer.
- Know the address that the browser uses to reach the gateway.
- Keep the client secret and the API key in a secret store. Refer to [Secret references and secret managers](../configure/secret-references.md).

**Steps:**

1. Register `<base>/console/identity/<provider>/callback` with the provider.
2. Set `STARPORT_IDENTITY_CALLBACK_BASE_URL` to `<base>`.
3. Set the client ID and the client secret of each OAuth application.
4. For WorkOS, set the API key, the client ID, and the organization or connection.
5. For OpenID Connect, set the issuer URL, the client ID, and the client secret or its reference.
6. Restart the gateway.

```dotenv
STARPORT_IDENTITY_CALLBACK_BASE_URL="https://<gateway-host>"
STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_ID="<github-client-id>"
STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_SECRET="<github-client-secret>"
```

Starport sends the value of `STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_SECRET` to the provider as the client secret. It does not resolve a secret reference in this setting. Put the resolved secret in the setting, for example with the secret injection of your service manager. Only OpenID Connect has a reference setting.

**Expected result:** The console first-contact page shows each configured provider as a choice. A completed sign-in opens a console session with the same cookie as the other session grants.

**Verification:**

1. Do a check of the provider registration. This command does not prove that a sign-in works:

   ```bash
   rm -f identity-providers.json
   curl --fail-with-body -sS -o identity-providers.json "$STARPORT_URL/console/identity/providers" &&
     jq -c '.providers' identity-providers.json &&
     jq -e '.providers | length > 0' identity-providers.json > /dev/null ||
     echo "FAIL: the gateway lists no identity provider"
   ```

   The output lists each configured provider name, for example `["github"]`, and no `FAIL` line. With no provider, the list is empty, and the command prints `FAIL`.

2. Open the console in a browser, select the provider, and complete the sign-in. The console opens with a session.

**If it fails:**

- An incomplete path stops the gateway at start. The gateway refuses a client ID with no secret.
- The gateway also refuses a WorkOS key with no client, or WorkOS with no organization or connection.
- The gateway refuses an OpenID Connect issuer URL that is not `https`. Plain `http` is permitted only for a loopback host.
- If OpenID Connect discovery fails, the gateway starts without that provider and logs a warning. Starport tries again on a request, at most once every 30 seconds.
- If you configure no provider, the start and callback routes return `503` and name the settings.
- If the provider refuses the callback, compare the registered address with `<base>/console/identity/<provider>/callback`.

**Related settings:**

- `STARPORT_SERVER_HOST` and `STARPORT_SERVER_PORT` set the default callback base.
- `STARPORT_SECURITY_ENABLE_CORS` and `STARPORT_SECURITY_ALLOWED_ORIGINS` control cross-origin clients. Refer to [Allow a browser application on another origin](../configure/tls-and-cors.md#allow-a-browser-application-on-another-origin).

## Identity account selection

An identity session can use only the accounts that grants give to its user or its teams. To create teams and grants, refer to [Accounts, teams, and budgets](accounts-and-teams.md). An identity session gets account scopes. The role of the user decides any admin access. Refer to [Identity roles](#identity-roles).

| Grants | Request | Result |
| --- | --- | --- |
| One account | No header | Starport selects that account. |
| Two or more accounts | No header | `409 account_selection_required` |
| Two or more accounts | `X-Starport-Account-ID: <account-id>` | Starport uses the selected account. |
| Any | An account with no grant | `403 permission_error` |
| Any | Two `X-Starport-Account-ID` headers | `403 permission_error` |

No grant gives access to the default account of the deployment by implication. If the authorization policy is not available, the request gets `503` with `Retry-After: 1`.

## Identity roles

Each identity user has one role. The role adds scopes to the account scopes of the session.

| Role | Added scope | Result |
| --- | --- | --- |
| `member` (default) | None | No admin access. |
| `auditor` | `admin:read` | Reads the admin pages and routes. Changes nothing. Does not read the shared provider credentials. |
| `admin` | `admin` | Reads and changes the admin plane. |

To give a role from the identity provider, set one or more of these comma-separated lists:

```bash
STARPORT_IDENTITY_ROLES_ADMIN_GROUPS=gateway-admins
STARPORT_IDENTITY_ROLES_ADMIN_EMAILS=ada@example.com
STARPORT_IDENTITY_ROLES_AUDITOR_GROUPS=security-review
STARPORT_IDENTITY_ROLES_AUDITOR_EMAILS=grace@example.com
```

- A group matches exactly. WorkOS and OpenID Connect supply groups. For OpenID Connect, the groups come from the configured groups claim, as an array of strings or one string.
- An email matches without case, and only when the provider verified it. Starport stores an OpenID Connect email only when `email_verified` is `true`.
- A user who matches more than one rule gets the highest role. A user who matches no rule is a `member`.
- The mapping applies at each authentication. When a mapped user no longer matches, the next authentication returns the user to `member`.

An admin sets the role of an unmapped user on the console Members page, or with `PUT /api/v1/admin/users/{user_id}/role`. The console cannot change a mapped role. An open session gets a new role on its next request. The audit log records each change as `user_role.update` or `user_role.map`.

To check the roles, open the console Members page. The Role column shows the role of each user, and marks a role that the mapping set as `mapped`. The console reads `GET /api/v1/auth/access` for its own session. The answer is `none`, `read`, or `write` in `admin_access`.

## Directory provisioning with SCIM

A directory, for example Okta or Entra ID, can create, change, and deactivate users and groups through SCIM 2.0. Starport serves SCIM at `<base>/scim/v2`, where `<base>` is `STARPORT_IDENTITY_CALLBACK_BASE_URL`. SCIM has no on and off setting. It works when an identity provider is configured.

| Item | Value |
| --- | --- |
| Base URL | `<base>/scim/v2` |
| Resources | `Users`, `Groups`, `ServiceProviderConfig`, `ResourceTypes`, `Schemas` |
| Credential | The SCIM token in `Authorization: Bearer`. No other gateway API key works. |
| Response type | `application/scim+json` |
| Filters | `eq` only. Users on `userName` or `externalId`. Groups on `displayName` or `externalId`. |
| Page size | At most 200 records |
| Request limit | `STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE`, default `600`, for each token. More requests get `429`. |

The directory owns what it provisions:

- A SCIM group becomes a team that the directory manages. The directory owns the name, the members, and the existence of the team. The admin API refuses a rename, a delete, and a member change with `409`. It accepts a `budget` change that sends the current `name`, and account grants to the team.
- `"active": false`, by `PATCH` or `PUT`, deactivates the user. The user keeps the grants and memberships, but they have no effect. A live console session of the user gets `403` with `Account access denied` at its next request. A new sign-in is refused with `401`.
- `DELETE /scim/v2/Users/{id}` returns `204` and removes the grants and memberships of the user.
- The audit log records each change as a `scim_user.*` or `scim_group.*` action, and each token change as `scim_token.issue` or `scim_token.revoke`.

**Audience:** An operator who connects a directory to Starport.

**Before you start:**

- Configure an identity provider. Refer to [Configure an identity provider](#configure-an-identity-provider).
- Get an admin gateway API key in `$STARPORT_ADMIN_KEY`. Refer to [Keys and roles](../start/keys-and-roles.md#use-an-admin-gateway-api-key).

**Steps:**

1. Read the provisioning state and the base URL.
2. Issue the SCIM token. Starport shows the secret one time.
3. In the directory, set the SCIM base URL and the token.
4. Assign one test user to the Starport application in the directory.

```bash
set -o pipefail
curl --fail-with-body -sS "$STARPORT_URL/api/v1/admin/scim" \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" | jq '{configured, base_url}'

SCIM_TOKEN=$(curl --fail-with-body -sS -X POST "$STARPORT_URL/api/v1/admin/scim/token" \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" | jq -er '.secret') && echo "SCIM token issued"
```

Each `POST` to `/api/v1/admin/scim/token` issues a new token and then deletes each earlier token. A directory that has the earlier token stops at once, so update the directory immediately.

**Expected result:** `configured` is `true`, and `base_url` ends in `/scim/v2`. The output shows `SCIM token issued`. The directory creates the test user in Starport.

**Verification:**

```bash
curl --fail-with-body -sS -G "$STARPORT_URL/scim/v2/Users" \
  -H "Authorization: Bearer $SCIM_TOKEN" \
  --data-urlencode 'filter=userName eq "ada@example.com"' -o users.json \
  && jq '{totalResults, id: .Resources[0].id, active: .Resources[0].active}' users.json \
  && jq -e '.totalResults == 1 and .Resources[0].active == true' users.json
```

Use the `userName` of the test user. The output has `"totalResults": 1` and `"active": true`, and the last line is `true`. To check deactivation, unassign the user in the directory, or send the same change yourself with the `id` from the output:

```bash
set -o pipefail
USER_ID="<id-from-the-users-read>"
curl --fail-with-body -sS -X PATCH "$STARPORT_URL/scim/v2/Users/$USER_ID" \
  -H "Authorization: Bearer $SCIM_TOKEN" \
  -H "Content-Type: application/scim+json" \
  -d '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":false}]}' \
  | jq -e '.active == false'
```

The output is `true`, because `active` is now `false`. A console session of that user then gets `403`.

**If it fails:**

- `401` means that the token is missing, wrong, or replaced. Issue a new token and update the directory.
- `503` with `SCIM provisioning needs an identity provider` means that no identity provider is configured.
- `429` means that the directory sends more than the request limit. Increase `STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE` or slow the directory.

## Related topics

- [Authentication and the local admin token](authentication.md) explains the local admin token and the other session grants.
- [Keys and roles](../start/keys-and-roles.md) explains gateway API keys and scopes.
- [Accounts, teams, and budgets](accounts-and-teams.md) explains accounts, teams, and account grants.
