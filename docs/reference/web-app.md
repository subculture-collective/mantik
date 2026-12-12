# Web app

`mantik web` serves Mantik's browser app. It runs on the host as the owner's
user, like the terminal app, and keeps the service token on the server: the
browser signs in to `mantik web`, and `mantik web` adds the token when it
forwards a read to the service. [ADR-0004](../adr/0004-web-frontend.md)
records why. The page it serves is a placeholder until the React app lands (roadmap
#333).

## Running it

```bash
mantik web                 # listens on http://127.0.0.1:40881
mantik web link            # prints a one-time sign-in link
```

`mantik web` flags:

| Flag | Default | Meaning |
|---|---|---|
| `--addr` | `127.0.0.1:40881` | Address to listen on. |
| `--allow-remote` | off | Allow a listen address that is not loopback. Without it, `mantik web` refuses `0.0.0.0`, a tailnet address or any other non-loopback address. |
| `--api-url` | `http://127.0.0.1:40880` | The service's HTTP origin. |

It finds the service token the way the terminal app does: `MANTIK_API_TOKEN`,
else the token `scripts/install.sh` wrote to the deploy directory's `.env`
(`MANTIK_STATE_DIR`, default `~/.local/state/mantik-deploy`), used only when
`--api-url` is this machine's service on its configured port. With no token it
logs a warning and forwards without one.

It logs to standard error. Stop it with Ctrl-C; it waits up to 5 seconds for
open requests.

`mantik web link` flags:

| Flag | Default | Meaning |
|---|---|---|
| `--url` | `MANTIK_WEB_URL`, else `http://127.0.0.1:40881` | The web app's address as the browser reaches it, such as its tailnet HTTPS name. |
| `--for` | `10m` | How long the link stays usable, at most `1h`. |

## Signing in

1. On the host, run `mantik web link` (over SSH from a phone works too). It
   prints a link such as `https://<name>.ts.net/sign-in?code=...`.
2. Open the link on the device. The page shows a **Sign in** button; pressing
   it signs that device in. You can also paste the link or its code into the
   sign-in page.
3. The device stays signed in for 30 days. **Sign out** on the page ends it on
   that device.

Rules:

- A link works once, and only until it expires. Opening it does not sign in;
  the button does, so a chat app that previews the link cannot use it up.
- The sign-in key is `~/.local/state/mantik/web-sign-in.key`, mode 0600,
  created on first use. `mantik web` refuses to start when the file can be
  read or written by other users. Both commands read the same key, so
  `mantik web link` does not need the server running.
- To sign out every device, stop `mantik web`, delete the key file and start
  it again. Old sessions and unused links stop working.
- Used links are remembered in memory. A link used just before a restart of
  `mantik web` could be used once more until it expires.
- The session cookie, `mantik_session`, is HttpOnly and SameSite=Strict. It is
  Secure when the request came over HTTPS: directly, or through a proxy on the
  same machine (such as `tailscale serve`) that sends
  `X-Forwarded-Proto: https`. `X-Forwarded-Proto` from any other address is
  ignored.
- A POST is refused with 403 when its `Sec-Fetch-Site` or `Origin` header shows
  another origin (Go's `http.CrossOriginProtection`). The sign-in and sign-out
  forms are the only POST routes so far.

Without a valid session, a browser page request gets the sign-in page with
status 401, and any other request gets `401 {"code":"sign_in_required"}`.

## Reading the service

A signed-in request to `/v1/...` goes to the same path and query on the
service, with `Authorization: Bearer <token>` added.

- Only GET and HEAD pass. Any other method gets
  `405 {"code":"method_not_allowed"}` and never reaches the service. Changes
  will go through the web app's own POST routes.
- The browser's `Cookie` and `Authorization` headers are not forwarded, and
  the service's `Set-Cookie` is not returned.
- When the service cannot be reached, the answer is
  `502 {"code":"service_unreachable"}` and the log names the path and error.
- The token never appears in a response, a header or the log.

Every response carries `Content-Security-Policy` (same-origin scripts and
styles, no framing), `Referrer-Policy: no-referrer`, `X-Content-Type-Options:
nosniff` and `X-Frame-Options: DENY`.

## On the tailnet

[Web app on the tailnet](../runbooks/web-app.md) runs `mantik web` as a user
service (`scripts/systemd/mantik-web.service`) and publishes it over HTTPS with
`tailscale serve`, with rollback steps. Tailscale accepts tailnet traffic
before the host firewall sees it, so the sign-in is what limits access.

## Not yet

- The React app and its build.
- Local routes for services, logs, private files and jobs.
