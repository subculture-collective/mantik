# Web app

`mantik web` serves Mantik's browser app. It runs on the host as the owner's
user, like the terminal app, and keeps the service token on the server: the
browser signs in to `mantik web`, and `mantik web` adds the token when it
forwards a read to the service. [ADR-0004](../adr/0004-web-frontend.md)
records why. The app is a React and TypeScript single-page app built with Vite
and embedded in the binary (roadmap #333). It has the terminal app's tabs and
sections; so far only System › Health shows data, and the other sections say
they are not in the web app yet.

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

## Pages

The tab bar lists the [terminal app](terminal-app.md)'s tabs, and the bar under
it the open tab's sections, with the same names and in the same order. `/`
opens Home and `/<tab>` opens the tab's first section, as the terminal app
does. A section that is not built yet says so and names where the terminal app
shows it. On a phone both bars scroll sideways.

The URL holds what a section shows, so a reload or a link opened on another
device shows the same view:

```text
/<tab>/<section>?q=<filter>&sort=<column>&desc=1&row=<row key>&book=<book id>
/system/health?q=bluesky&sort=last&desc=1&row=social_bluesky_intake
```

| Part | Meaning |
|---|---|
| `<tab>/<section>` | The terminal app's ids from `tuiTabs()`, such as `system/health`. An unknown one shows "The web app has no such page". |
| `q` | The filter. As with `/` in the terminal app, every word must appear somewhere in the row (its key or any cell), ignoring case. |
| `sort`, `desc` | The column id the rows are sorted by, and `desc=1` for largest first. Without `sort` the rows keep the order the section gives them, as the terminal app does before `s`. |
| `row` | The opened row's key. |
| `book` | The paper book that Portfolio's Paper book, Fills and Deposits show (see Portfolio). Without it they show the first book the service lists. |

Values are plain text, not JSON. Typing a filter or sorting replaces the
browser's history entry; opening a row adds one, so Back closes it.

Tables:

- Pressing a column heading sorts by it, again sorts largest first, and a third
  time returns to the section's order. A column sorts by number when any of its
  rows has a number (times sort by time), with the rows that have none last in
  either direction; other columns sort by text as Go's `strings.Compare` does,
  so capitals come before lower case.
- Cells use the terminal app's tones: green for working, red for failing,
  amber for a warning, grey for off or unimportant.
- Columns the terminal app drops first on a narrow terminal (Why, in Health)
  are hidden below 768 px.
- Pressing a row, or Enter on it, opens its details: the row's records drawn
  field by field, nested records indented under their name and list items as
  "1 of 3", as the terminal app draws them. On a wide screen the details sit
  beside the table; on a narrow one they replace it until Close or Back.
- The table draws every row. All stocks (about 13,200 rows) will need TanStack
  Virtual when it is added.

Each section reads its service route through the `/v1` forward when it opens
and again every interval the terminal app uses for it (15 seconds for Health),
while the page is visible. The line above the table says:

| State | Text |
|---|---|
| Reading | "Reading…" until the first answer. |
| Read | "Read at 15:00:01, 29s ago." |
| Out of date | The data is older than twice the interval, for example after the page was hidden: "Out of date: read at ...". Shown in amber. |
| Failed | "Not updated: ... Showing what was read at ...", in red. The last data stays on screen. If no read has worked yet, the table area shows the error and **Try again**. |

A section with no rows says so (Health: "The service reports no parts."), and
a filter that matches nothing says so with a
**Clear the filter** link. A read answered with `401 sign_in_required` (the
session ended) sends the browser to `/sign-in` with a full page load.

The theme follows the system's light or dark setting. The button beside
**Sign out** switches to light, then dark, then back to the system setting;
the choice is kept in that browser's local storage.

### Portfolio

Five sections, as in the terminal app's Portfolio tab. Holdings and Orders read
the Alpaca paper account (`GET /v1/broker-account`, every 15 seconds). Paper
book, Fills and Deposits read one of Mantik's own paper books (`GET
/v1/capped-books/{id}/owner-view`; Paper book every 15 seconds, Fills and
Deposits every 60). All five are read-only: pausing or retiring a strategy,
clearing a halt and recording a deposit are not in the web app yet.

**Which book.** The terminal app takes the first book in `GET
/v1/trading-records` and `n` moves to the next. The web app shows the first
book too and keeps the choice in the URL as `?book=<id>`. Paper book lists the
service's books as buttons above the page when there are two or more; pressing
one changes `book` and adds a history entry, so Back returns to the earlier
book. The Portfolio section links carry `book`, so Paper book, Fills and
Deposits agree, as they do in the terminal app. A `book` the service does not
list is said so, with the books it has, and a service with no book says "there
is no paper book yet", as the terminal app does. The list is read every 60
seconds. A book in the URL is read at once, without waiting for the list.

**Stock pages.** A Holdings or Orders row opens to its record. When the symbol
is a stock (`A` to `Z` first, then up to 15 capitals, digits or dots, as
`hostinfo.StockSymbol`), the details start with an **Open SPY** link to
`/stocks/SPY`. An order that spans several stocks, and a holding such as
`BTC/USD`, have no link. The stock page is not built yet (#344): until it is,
the link shows "The web app has no such page".

### Portfolio › Holdings

The account's facts (equity, last move in green or red, cash, buying power,
holdings, the market's state, status) above a table of its positions: Stock,
Shares, Price, Worth, Gain or loss and Share (of the equity; hidden below 768
px). Rows keep the order the service sends. The market's state is worked out
when the account was read, in the browser's zone. Without a paper account the
section says "The service was started without an Alpaca paper account." If
Alpaca refuses the read, the section says "Mantik HTTP 502: ..." with Alpaca's
reason and offers **Try again**.

### Portfolio › Orders

The account's recent orders, newest first: Sent, Order, Stock, Shares, Filled,
At and Status. A status is green when filled, red when rejected and uncoloured
for the rest (for example `canceled`). An order with no single stock reads
"several". Without a paper account it says so, as Holdings does.

### Portfolio › Paper book

The book as one page, in the terminal app's order: its state (green when ready,
amber when paused or only allowed to reduce its holdings, red when halted or
stopped by its kill switch), then equity, cash, settled cash, what it opened
with, its deposits, account type, **Changes recorded** (the book's version) and
**As of**, the time of its figures; **Trading so far** (bought, sold, fees, fills), **Holdings**,
**Strategies** and **Safety brakes**. Each strategy shows its strategy, stage,
status (active, paused or retired), gate, last budget and last review.

### Portfolio › Fills

The book's fills, newest first: When, Order, Stock, Shares, Price, Total, Fee
and Strategy (the last two hidden below 768 px). A row opens to the fill and
the allocation it belongs to.

### Portfolio › Deposits

The book's deposits, newest first: Received, Amount, Deposit and Where it came
from ("the book's own schedule", or the source the owner recorded). A row opens
to the deposit's record.

### System › Health

The same table as the terminal app's System › Health, from `GET
/v1/operations`: Part, State, Why and Last worked, failing parts first, then
working ones, then those that are off. Each paper book's safety workers follow
the service's parts, and a book worker that is degraded outside regular trading
hours reads "market closed" in grey, as in the terminal app. The market phase
is taken when the snapshot was read, by a copy of the exchange calendar's
`PhaseAt` in `web/src/lib/market.ts`. A row opens to its readiness record and,
when it has one, its worker record.

## Sections and parity

Three files keep the web app in step with the terminal app:

- `web/src/tabs.json` lists every tab and section of `tuiTabs()` with its id
  and title, in order. `TestWebTabsMatchTerminal` in `internal/cli` fails when
  it differs.
- `web/src/sections.json` lists the sections the web app has built: tab,
  section, `everySeconds` (the terminal app's `every`) and the action keys it
  has. `TestWebSectionsManifest` fails on a terminal section or action key that
  is neither in the manifest nor on `webPending` in that test, on a
  `webPending` entry the manifest already has, and on an interval that differs
  from `tuiTabs()`. `web/src/sections/registry.test.ts` fails when the
  manifest and the app's section list differ. A section is added by building
  it, registering it in `web/src/sections/registry.ts`, listing it in the
  manifest and removing it from `webPending`.
- Go writes test fixtures that the web tests read, so a ported mapping cannot
  drift from the Go one. `TestWebHealthFixture` writes an operations snapshot
  and the rows `healthPane` makes of it, in and outside regular hours, to
  `web/src/sections/testdata/`; `TestWebPhaseFixture` in
  `internal/exchangecalendar` writes `PhaseAt` for 276 instants around
  holidays, closures, weekends and clock changes to
  `web/src/lib/testdata/market-phases.json`; `TestWebPortfolioFixture` writes a
  paper account, four paper-book views and the Portfolio panes and page Go makes
  of them, with Go's text for dollars, shares and percentages
  (`portfolio-input.json`, `portfolio.json`). Rewrite all three with
  `UPDATE_WEB_FIXTURES=1 go test -run TestWeb ./internal/cli ./internal/exchangecalendar`.

A table section is a `TableSection` (`web/src/sections/TableSection.tsx`) with
a service path and a function that turns the answer into a `Pane`
(`web/src/table/pane.ts`): columns, rows of cells with a tone and an optional
number to sort by, and each row's details. It mirrors the terminal app's
`tuiPane`, so a section is ported by rewriting its Go loader in TypeScript.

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

## The app and its build

The source is in `web/`: React, TypeScript, Vite, pnpm and Vitest, with
TanStack Router, Query and Table, Tailwind CSS 4 and the shadcn/ui components
the app uses (in `web/src/components/ui`; `web/components.json` configures the
shadcn CLI). `@/` in an import is `web/src/`. `make web`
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

What the server does with a signed-in request that is not `/v1/...` or
`/api/...`:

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

- Every section but System › Health, and every action.
- The command palette and the terminal app's key bindings.
- Local routes for logs, private files and jobs.
