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
status 401, and any other request, including every `/v1/` and `/api/` request,
gets `401 {"code":"sign_in_required"}`.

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

## Local routes

`mantik web` answers some questions itself, because the service does not
publish them or because the page would otherwise make a dozen reads. Local
routes are JSON and live under `/api/`. Like the forward, they need a session
and answer only GET and HEAD (any other method gets
`405 {"code":"method_not_allowed"}`); an unknown `/api/` path gets
`404 {"code":"not_found"}`. The server reads the service with its own token and
this machine with the same readers as the terminal app, so the token never
reaches the browser.

### `GET /api/home`

What the terminal app's Home page shows, as data. Both apps get it from
`overview.Gather` in `internal/overview`, so they raise the same alerts.

| Field | Meaning |
|---|---|
| `at` | When it was gathered. |
| `attention` | What needs a look, bad first and then by text: `{"tone", "text", "where"}`. `tone` is `good`, `warn`, `bad` or `dim`. `where` is `{"tab", "section"}` of the terminal app's page that says more, and is left out when there is none. |
| `failed` | Parts that could not be read: `{"parts", "reason"}`. Parts that fail for one reason are one entry; each entry also raises a `bad` item in `attention`. |
| `account` | The Alpaca paper account: `configured`, `failure` (why it could not be read) and `status`, which has the shape of `GET /v1/broker-account`. |
| `book_id`, `books`, `book` | The paper book shown (the first one), every book's ID, and the shown book's `state`, `tone` and `view`. `view` is `GET /v1/capped-books/{id}/owner-view` as the service sends it. |
| `windows` | Trading windows that are open, open later or are closing their holdings; finished and replaced ones are left out. Each has `id`, `rehearsal`, `strategy`, `state`, `tone`, `start` and `entry_end`. |
| `safety`, `last_run` | The supervisor's safety check (`current`, and `text` when it is not) and the collector's newest run. |
| `markets` | `quotes` (the indexes, stocks held and watched) and `movers` (every collected stock with a known move, best first). A quote's `move` is a percent and is left out when unknown. |
| `posts` | `following` (accounts) and the `latest` kept posts, newest first. |
| `data` | The live data feeds (`feeds`), the stocks with daily prices (`prices`) and `cash_rates`. |
| `investigations` | The newest saved investigations: `at`, `symbol`, `text`. |
| `services` | Mantik's background services on this machine. |

A part that could not be read is empty (or left out) and named in `failed`; the
answer is still `200`. A list with nothing in it is `[]`, not `null`. The route
shows the first paper book; picking another is not yet possible.

## On the tailnet

[Web app on the tailnet](../runbooks/web-app.md) runs `mantik web` as a user
service (`scripts/systemd/mantik-web.service`) and publishes it over HTTPS with
`tailscale serve`, with rollback steps. Tailscale accepts tailnet traffic
before the host firewall sees it, so the sign-in is what limits access.

## Not yet

- The React app and its build.
- Local routes for logs, private files and jobs.
