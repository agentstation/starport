---
title: HTTPS and browser clients
area: configure
order: 6
summary: Serve the gateway over HTTPS with your own certificate, and let a browser application on another origin call the gateway.
---

By default, the gateway listens with plain HTTP and sends no cross-origin headers. A browser blocks a call from another origin when the response has no such headers.

`starport dev` always turns TLS off. `starport dev --ephemeral` also turns cross-origin access off. Use `starport serve` for the procedures on this page.

## Serve HTTPS

**Audience:** An operator who exposes the gateway to clients that need HTTPS.

**Before you start:**

- Get a certificate and its private key in PEM format. The certificate must name the host that clients use.
- Use absolute paths, or set `STARPORT_RELATIVE_PATH_BASE=config`. Refer to [Configuration sources and precedence](precedence.md#relative-paths).
- Make the key file readable only by the gateway user.
- The gateway listens on `127.0.0.1` by default, so only the gateway host can connect. For clients on other hosts, set `STARPORT_SERVER_HOST` to `0.0.0.0`, or to the address of the interface that clients use. To check on the gateway host only, use a host name that the certificate names and that resolves to `127.0.0.1` on that host.
- Before the first start on an address other than loopback, prepare the data root. First-run initialization reads the root overrides only from the process environment. If the configuration file sets `STARPORT_HOME` or `STARPORT_DATA_DIR`, export the same value in the shell before step 1. If you do not, the gateway does not initialize the root, and it stops with `provider credential master key is required`:
  1. Initialize the root. A gateway on an address other than loopback does not initialize a clean root, and it stops with `provider credential master key is required`. Start `starport serve` one time on the default loopback host, save the gateway API key that it prints, and stop it. For configured storage, use [Production form of initialization](../start/local-persistent.md#production-form-of-initialization).
  2. Run `starport auth rotate` as the user that runs the gateway, with the same environment. A gateway on such an address does not start with the first-boot local admin token. Refer to [Rotate the local admin token](../operate-starport/authentication.md#rotate-the-local-admin-token).
  3. Compare the token file that `starport auth` reads with the token file that the gateway reads. The command prints `true` only if the two paths are equal and the token allows a bind to an address other than loopback:

     ```bash
     rm -f auth-status.json paths.json
     starport auth status --json > auth-status.json &&
       starport config paths --json > paths.json &&
       jq -e --slurpfile paths paths.json '.token_file == $paths[0].local_token_file and .allows_network_bind == true' auth-status.json
     ```

     If the command prints `false`, compare `token_file` with `local_token_file`. Different values mean that the commands read a different root than the gateway.

**Steps:**

1. Set the TLS values in the configuration file or the gateway environment:

   ```dotenv
   STARPORT_SECURITY_ENABLE_TLS=true
   STARPORT_SECURITY_TLS_CERT_PATH=/etc/starport/tls/cert.pem
   STARPORT_SECURITY_TLS_KEY_PATH=/etc/starport/tls/key.pem
   ```

2. Start the gateway:

   ```bash
   starport serve
   ```

3. Check readiness over HTTPS from a client host. Replace `gateway.example.com` with the host name in the certificate. For a certificate from a private authority, add `--cacert` with the authority certificate:

   ```bash
   export STARPORT_URL="https://gateway.example.com:7827"
   curl --fail-with-body "$STARPORT_URL/health/ready"
   ```

**Expected result:** The startup log shows `"scheme":"https"`. The readiness check returns `200` with `"status":"ok"`. The gateway accepts TLS 1.2 and later.

**If it fails:**

- Startup stops with `TLS cert path required when TLS is enabled`, or the same message for the key: set both paths.
- Startup stops with `TLS cert file not found` or `TLS key file not found`: correct the path.
- A plain `http://` request returns `400`: the listener serves HTTPS only. Use `https://`.
- Startup stops with `the first-boot token was printed to this machine's terminal`: run `starport auth rotate`, and then start the gateway again.
- `curl` cannot connect from another host: the gateway listens on `127.0.0.1`. Set `STARPORT_SERVER_HOST` and restart the gateway.
- `curl` reports a certificate failure: the certificate does not name the host, or the client does not trust its authority.

**Related settings:** `STARPORT_SECURITY_ENABLE_TLS`, `STARPORT_SECURITY_TLS_CERT_PATH`, `STARPORT_SECURITY_TLS_KEY_PATH`.

## Allow a browser application on another origin

**Audience:** An operator whose browser application calls the gateway from another origin.

**Before you start:** Get the exact origin of the application, such as `https://app.example.com`. An origin is the scheme, the host, and the port. It has no path.

**Steps:**

1. Set the cross-origin values. Separate more than one origin with commas:

   ```dotenv
   STARPORT_SECURITY_ENABLE_CORS=true
   STARPORT_SECURITY_ALLOWED_ORIGINS=https://app.example.com
   ```

2. Restart the gateway.

3. Send the preflight request that a browser sends before a chat request:

   ```bash
   rm -f preflight.txt
   curl -sS -D preflight.txt -o /dev/null -X OPTIONS \
     -H "Origin: https://app.example.com" \
     -H "Access-Control-Request-Method: POST" \
     -H "Access-Control-Request-Headers: Authorization, Content-Type" \
     "$STARPORT_URL/v1/chat/completions" &&
     grep -i '^access-control-' preflight.txt &&
     grep -qi '^access-control-allow-origin: *https://app.example.com' preflight.txt &&
     grep -qi '^access-control-allow-methods:.*POST' preflight.txt ||
     { echo "FAIL: the preflight response does not allow the origin and POST"; false; }
   ```

**Expected result:** The command prints the `access-control-` headers and no `FAIL` line. The response contains `access-control-allow-origin: https://app.example.com` and `access-control-allow-methods: POST`. For a named origin, it also contains `access-control-allow-credentials: true`.

**If it fails:**

- The response has no `access-control-allow-origin` header: the origin is not in the list, or `STARPORT_SECURITY_ENABLE_CORS` is not `true`. Compare the scheme, the host, and the port.
- Startup stops with `invalid origin format`: each origin must start with `http://` or `https://`.

**Related settings:** `STARPORT_SECURITY_ENABLE_CORS`, `STARPORT_SECURITY_ALLOWED_ORIGINS`.

The gateway allows the methods `GET`, `POST`, `PUT`, `DELETE`, and `OPTIONS`. It allows the request headers `Accept`, `Authorization`, `Content-Type`, `X-CSRF-Token`, `X-API-Key`, and `X-Starport-Account-ID`. A browser caches a preflight result for 300 seconds.

The value `*` allows every origin, but then the gateway does not allow credentials. A browser then does not send cookies. Name each origin when the application sends a console session.

For a console on another origin, name the console origin in `STARPORT_SECURITY_ALLOWED_ORIGINS`. The allowed headers include `X-Starport-Account-ID`, so a client on another origin can select an account. Refer to [Identity account selection](../operate-starport/identity.md#identity-account-selection).
