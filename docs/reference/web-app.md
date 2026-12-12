# Web app

`mantik web` serves Mantik's browser app. It runs on the host as the owner's
user, like the terminal app, and keeps the service token on the server: the
browser signs in to `mantik web`, and `mantik web` adds the token when it
forwards a read to the service. [ADR-0004](../adr/0004-web-frontend.md)
records why. The app is a React and TypeScript single-page app built with Vite
and embedded in the binary (roadmap #333). So far it is one page that says
Mantik and has a sign-out button.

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

## The app and its build

The source is in `web/`: React, TypeScript, Vite, pnpm and Vitest. `make web`
installs packages from `web/pnpm-lock.yaml`, type-checks, lints, runs the tests
and builds. Vite writes the build to `internal/web/dist`, which
`internal/web/app.go` embeds with `//go:embed all:dist`. `make build` and
`make verify` run `make web` first, and the Dockerfile builds the app in a Node stage,
so the binary in the image, and the CLI `scripts/install.sh` copies out of it,
serve the app. Node and pnpm versions are pinned in `mise.toml`.

Git tracks only `internal/web/dist/.gitkeep`. A checkout that never built the
app still passes `go vet ./...` and `go test ./...`. In a binary built that
way, `GET /` shows a placeholder page, and every other path that is not a
service route answers 404.

What the server does with a signed-in request that is not `/v1/...`:

- A path that names a file in the build gets that file, with a content type
  chosen from its extension.
- Files under `/assets/`, whose names carry a content hash, get
  `Cache-Control: public, max-age=31536000, immutable`. `index.html` and the
  other files get `Cache-Control: no-cache`.
- A path with no file extension that matches no file gets `index.html` with
  status 200, so a client-side route such as `/stocks/ACHR` loads on a reload.
- A missing path with a file extension, such as an old
  `/assets/index-abc123.js`, answers 404, not `index.html`.
- Paths with a segment that starts with a dot answer 404.

The sign-in page and the security headers are unchanged. The Vite build has no
inline script, so the content security policy needs no script exception.

## Generated types

`web/src/api/types.gen.ts` holds the TypeScript types for the JSON the terminal
app decodes from `/v1`. Go is the source: the file is generated and checked in,
and `make verify` fails when it differs from what the Go types produce.

```bash
make web-types        # regenerate web/src/api/types.gen.ts
make web-types-check  # what make verify runs: regenerate to a temporary file and diff
```

What the file holds, and how it is made:

- **Which types.** The type arguments of every `tuiGet[...]` call in
  `internal/cli`, and every Go type they reach through a field that
  `encoding/json` writes. `brokerAccountStatus` is an alias, so the file has
  `alpaca.PaperAccountStatus`. A new `tuiGet[T]` adds `T` the next time you run
  `make web-types`.
- **Which tool.** [tygo](https://github.com/gzuidhof/tygo) v0.2.21, run as
  `go tool tygo` from the `tool` line in `go.mod`, so `go.sum` pins its source
  and nothing is downloaded outside the module cache. `go run ...@version`
  would fetch it again on every CI run and keep the pin out of `go.sum`.
  `tygo.yaml` at the repository root configures it.
- **What tygo cannot do alone, and `scripts/webtypes` adds.** tygo reads one Go
  package at a time, does not follow a type into another package and does not
  know when a field is null. `scripts/webtypes` takes tygo's per-package files
  (written to `build/web-types`, which Git ignores), keeps only the reached
  types, and writes one file in which each Go package is a namespace:
  `import type { domain } from "./types.gen"` gives `domain.OperationsSnapshot`,
  as in Go. It fails, rather than guessing, when tygo leaves a reference it
  could not resolve, when a reached package is missing from `tygo.yaml`, or when
  a reached type has its own `MarshalJSON` or `MarshalText` and no hand mapping.
- **Nullability follows `encoding/json`.** A nil slice, map or `[]byte` without
  `omitempty` is `null` (`list: string[] | null`). A nil pointer without
  `omitempty` is `null` (`decision: Decision | null`); with `omitempty` the
  field is absent (`decision?: Decision`). `omitempty` on a struct, including a
  `time.Time`, does nothing, so that field is always present; `omitzero` makes
  it optional. An embedded struct is flattened into its parent
  (`interface OutcomeRow extends OutcomeCounts`). A field tagged `json:"-"` is
  left out. Go field names are used as they are when the struct has no JSON tag.
- **Numbers and strings.** Every Go integer and float is `number`. An `int64`
  above 2^53 would lose precision in a browser; none is that large today. Money
  and quantities in these types are decimal strings (`"1250.50"`) or float64
  prices; no reached type has a decimal or money type of its own with custom
  encoding.

Hand mappings, each in `tygo.yaml` with its reason:

| Go type | TypeScript | Why |
|---|---|---|
| `time.Time` | `string` | `encoding/json` writes an RFC 3339 string with nanoseconds, such as `2026-12-12T20:44:00.123456789Z`. |
| `json.RawMessage` | `unknown` | It holds stored JSON of any shape and is written as is. |

Typed `unknown` because the shape belongs to the record, not the type: the
`json.RawMessage` fields `forward.Collection.Input` and `DecisionSources`,
`forwardtrial.Trial.definition`, `storage.GateListing.spec`,
`strategytrial.Start.spec` and `config`, and `theory.Theory.spec`. Read them
with the section that owns them, or add a type for that record's JSON when a
tab needs it.

Not generated:

- Constants. A Go string type with named values (`account.Type`, for example, with its `cash` and `margin`) is
  `string`, not a union of its values; the Go constants are not copied.
- The terminal app's ad hoc shapes, `struct{ Records []struct{} }` and similar
  anonymous types in `tuiGet[...]`. The Records tab reads generic records
  (`recordsOf`) and stays generic. The types they hold are generated when a
  named type reaches them.
- Anything the terminal app does not decode from `/v1`, including the local
  routes that `mantik web` adds.

`web/src/api/types.test.ts` checks two real Go values, marshalled by
`encoding/json` into `web/src/api/testdata`, against their generated types: a
nil slice, a nil pointer, a raw message and a time (`storage.GateListing`), and
an embedded struct (`theory.Outcomes`). `go test ./scripts/webtypes` fails when
a fixture no longer matches Go's encoding; rewrite them with
`UPDATE_WEB_TYPE_FIXTURES=1 go test ./scripts/webtypes`.

## On the tailnet

[Web app on the tailnet](../runbooks/web-app.md) runs `mantik web` as a user
service (`scripts/systemd/mantik-web.service`) and publishes it over HTTPS with
`tailscale serve`, with rollback steps. Tailscale accepts tailnet traffic
before the host firewall sees it, so the sign-in is what limits access.

## Not yet

- Local routes for services, logs, private files and jobs.
