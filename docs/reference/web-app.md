# Web app

`mantik web` serves Mantik's browser app. It runs on the host as the owner's
user, like the terminal app, and keeps the service token on the server: the
browser signs in to `mantik web`, and `mantik web` adds the token when it
forwards a read to the service. [ADR-0004](../adr/0004-web-frontend.md)
records why. The app is a React and TypeScript single-page app built with Vite
and embedded in the binary (roadmap #333). It has the terminal app's tabs and
sections; so far Home, the Portfolio, Social, System, Records and Kalshi tabs,
every Trading section, and Research › Investigations and Daily briefs
show data, and each stock has a page. The other sections say they are not in
the web app yet.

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
| `book` | The paper book that Home and Portfolio's Paper book, Fills and Deposits show (see Portfolio). Without it they show the book last named, else the first book the service lists. |
| `path` | Only on Records › Opened: the service path it shows, such as `path=%2Fv1%2Fcases`. |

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
- A table can show labelled facts above it (`head` in the pane), as Holdings
  does with the account's figures, or lines of toned text (`headLines`):
  Problems says when its list is cut, and Data lists the cash rates.
- A cell can name stocks (`stocks` on a cell, `stocks` on a detail): each is a
  link to the stock's page, and pressing the link does not open the row. Social
  uses it for the stocks a post names.
- A row can be a link (`link` in the pane, from `stockLink` in
  `web/src/lib/stock.ts`): its first cell is an anchor and pressing the row
  follows it instead of opening details.
- When a read brings rows above the ones the reader is looking at, the table
  scrolls by their height so the rows in view stay put (`web/src/table/keepPlace.ts`;
  the browser's own scroll anchoring is off on the table).
- A table of up to 300 rows draws every row. A longer one (All stocks has about
  13,200) draws only the rows in view and ten more each side, through TanStack
  Virtual (`useRowWindow` in `web/src/table/DataTable.tsx`), with a blank row
  above and below for the rest, so the scroll bar is true. The cursor row is
  always drawn. When a key moves the cursor to a row that is not drawn, the
  list scrolls to it and the row takes the focus. Filtering and sorting work on
  all rows, not on those drawn.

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

### Keys

The web app has the [terminal app's keys](terminal-app.md#keys) and reads them
in the same order (`key` in `internal/cli/tui.go`): an open box or menu takes
every key; then a focused text field, where no single key works; then the open
section's actions; then the app's own keys. A section's key therefore wins over
an app key with the same letter: on a page with an action on `s`, `s` runs the
action instead of sorting. No key works with Alt or Meta (Cmd) held, and
outside a box Ctrl works only in Ctrl+K, Ctrl+P, Ctrl+U and Ctrl+D.

| Key | What it does |
|---|---|
| `1` to `9` | Opens that tab, from `1` Home to `9` Records. From another tab it opens the tab's first section, as the tab bar does; the terminal app returns to the section that tab showed last. On the open tab it does nothing. |
| `h`, `l`, `[`, `]`, Left, Right | Opens the previous or next section of the tab, wrapping round. |
| `j`, `k`, Down, Up | Moves the row cursor one row. |
| PgDn, PgUp, Ctrl+D, Ctrl+U, Space | Moves the row cursor a page: as many rows as the table shows. |
| Home, End, `G` | Moves the row cursor to the first row, or the last. |
| Enter | Opens the row under the cursor, as pressing it does: a row that links elsewhere, such as a stock in System › Data or a catalogue in Records › All records, goes there. |
| Esc, Backspace | Closes the opened row; with none open, clears the filter. Esc also closes a box or a menu. |
| `J`, `K`, Shift+Down, Shift+Up | Scrolls the opened row three lines down or up. |
| `/` | Puts the caret in the section's filter. In the filter, Enter leaves it and keeps the text; Esc clears the text and leaves. |
| `s`, `S` | `s` sorts by the next column, and after the last column returns to the section's order; `S` reverses the order. The line at the foot of the page says which, as in the terminal app, and the URL keeps the sort. |
| `r` | Reads the section again now. |
| `g` | Asks for a stock and opens its page, `/stocks/<SYMBOL>`. It takes one symbol, in any case and with or without `$`, as the terminal app does. It works on every page, and the stock is then listed in Stocks › Stocks (see there). |
| `i` | Asks for a stock, an optional question and who writes it up, then investigates the stock (see [Starting an investigation](#starting-an-investigation)). Where the section has an `i` of its own, such as a stock list, that one runs, as in the terminal app. |
| `b` | Asks for a Bluesky account to follow, as Social › Accounts `b` does (see there). It works on every page. |
| `:`, Ctrl+K, Ctrl+P | Opens the palette. |
| `?` | Lists these keys, then the section's actions under "On this page". |
| A section's key | Runs that action. |

Tab and Shift+Tab are the one difference from the terminal app, where they step
through the tabs. Here they keep their browser meaning and move the focus, so
the app still works with a keyboard alone and with assistive technology; the
numbers change tabs,
and `q` has no counterpart: close the browser tab.

**The row cursor** is the row with a bar at its left edge. It follows the
focus: a key that moves the cursor focuses its row and scrolls it into view,
and a row that gets the focus by Tab or a press becomes the cursor. It stays on
its row when the focus moves elsewhere, such as into the filter. A table has no
cursor until a key or the focus puts one there; a move down then starts at the
first row. A page opened with a row starts with the cursor on that row. The
terminal app starts every table with its cursor on the first row. While a row
is open, a key that moves the cursor opens the row it lands on, so the details
follow the cursor as they follow the selection in the terminal app.

Enter and Space on a focused button or link press it, as anywhere in a
browser, rather than opening the row under the cursor, moving a page or
running a section's `enter` action.
Ctrl+D and Ctrl+U move the cursor only on a page with a table; elsewhere the
browser's own shortcuts for them work.

**The palette** ("What do you want to do?") lists the open section's actions,
then every other section's actions, then every tab and section, built or not.
Typing narrows it as the terminal app's palette does: titles that start with
what was typed come first, then titles that contain every typed word, then
those that match only with the hint beside them ("go to", "this page", or the
section an action belongs to). Up and Down (or Ctrl+N and Ctrl+P) move, Enter
or a tap runs the choice, and Esc closes it. Picking another section's action
opens that section first. The **Do anything** button beside the theme button
opens the palette on a touch screen. **Go to a stock** and **Follow a Bluesky
account** are the last choices; they ask as `g` and `b` do. Unlike the terminal app's palette, it does not
list runs, commands, the listed stocks or record paths yet, and Enter does
nothing when no choice matches.

**Actions.** Each section's actions are in `web/src/actions/registry.ts`, with
the terminal app's key and label, whether the action needs a row, and the text
of its confirmation when it changes something. An action that needs a row acts
on the opened row, the one the page shows, or on the row under the cursor when
no row is open; with neither it says "Open a row first." Every action can also be reached by
touch: the **Actions** menu above the table lists the section's actions that
need no row, and the menu at the end of each row, and beside **Close** on an
opened row, lists all of them for that row. Each menu item shows its key. The menu
at the end of each row appears only on a section that has an action on a row. An
action that needs more than a row may open a box that asks for one line of text,
as `o` does in Records; a line it refuses stays in the box, with the reason. The
actions built so far are `w` and `t` on the stock sections and a stock's page
(see Stocks › Stocks and The stock key `t`), the keys that open pages in
Records and Research › Investigations, and Portfolio › Paper book's keys (see
below).

**Confirmation.** An action that changes something asks first, in a dialog
with its question, its warning and the exact terms it will send, such as the
paper book and the change it expects. **No** has the focus, so Enter, `n`, Esc
and a tap outside the dialog all cancel, and the page says "Cancelled. Nothing
was changed." **Yes** or `y` runs the action. In the terminal app, too, `y`
says yes and any other key says no.

**Forms.** An action that needs several values opens a form, as the terminal
app's does: a title, a line about what it does, and its fields, each with a hint
under it. A field is a text field, or a list where the terminal app offers a
choice (`choices` on `FormField`), such as the strategy in Paper book's `p`. The caret starts in the field the terminal app starts in. Enter in a
field moves to the next one, and in the last one sends the form; Esc or
**Cancel** closes it. When the server refuses what was typed, the form stays
open and says why under the fields.

**Runs.** An action that runs something on the host starts a run through
[`POST /api/jobs`](#get-apijobs-post-apijobs) with `ctx.startJob`
(`web/src/jobs/start.ts`). The page says "<title>… Its output is in Runs.",
and when the run ends it says how, in the terminal app's words: the run's last
line when it failed or printed only one line, else "<title> is done.". Then it
reads the page again. A run the server will only start after a yes shows the
server's question in the confirmation dialog first.

What an action reports, and its errors, show in a line at the foot of the page
for 12 seconds, like the terminal app's status line.

### Home › Overview

The terminal app's Home, from the local route [`GET /api/home`](#get-apihome),
read every 15 seconds. The line at the top says the account's equity and its
move since the last close, which session the market is in (market open, market
closed, overnight trading, pre-market or after hours) and how many things need
attention. It is the terminal app's top line, and when the account cannot be
read the web page still adds the session, taken from the exchange calendar.

Under it, in the terminal app's order:

- **Needs your attention**, or "✓ Nothing needs your attention.". The items
  are the overview's, bad ones first, in red or amber. An item that names a
  section ends in "See System, Services." with the section's name as a link to
  `/system/services`. The overview names sections by their titles, so
  `placeLink` in `web/src/sections/home.ts` looks the title up in `tabs.json`.
  Go and Vitest tests check that every section an alert names resolves.
- **Cards**: Alpaca paper account, Markets (the first ten quotes, then "and N
  more in Stocks"), the paper book, Trading windows, Latest posts, Largest
  moves, Live data, Background services and Investigations. A card with
  nothing to say is left out, as in the terminal app. A stock named on a card
  links to its page, `/stocks/<SYMBOL>`.

Times are written in the browser's time zone, not the host's, and an empty
Investigations card says "None yet. Press i to investigate a stock.", as in the
terminal app.

The paper book card shows the book Portfolio shows: the one named in Home's
URL (`/home/home?book=<id>`), else the book last chosen in Portfolio, else the
first. The terminal app's Home likewise shows the book given with `--book`, or
the one Portfolio's `n` moved to.

A part the overview could not read is left out of the cards, and its reason is
an item in red under Needs your attention ("Cannot read the paper account. ...");
the other cards stay. A read of `/api/home` that fails keeps the last overview
on screen and says "Not updated: ..." as other sections do.

The words on the cards are made by `homeModelOf` in `internal/cli/home_model.go`,
which the terminal app draws in columns and the web app copies in
`web/src/sections/home.ts`. `TestWebHomeFixture` writes five overviews (market
open, closed and overnight, an unreadable account, no account) and Go's answer
for each to `web/src/sections/testdata/home.json`, in the UTC zone, and
`home.test.ts` expects the same here. Number and money formats are ported in
`web/src/lib/money.ts` and `web/src/lib/format.ts`, including Go's rounding of
a tie to the even digit.

### Stocks › Stocks

The terminal app's Stocks list (`loadStocks` in `internal/cli/tui_stocks.go`),
refreshed every 20 seconds. It lists, in this order and each stock once:

1. the stocks looked up in this browser tab, oldest first;
2. the stocks the paper account holds, by symbol;
3. the watchlist;
4. the daily-price universe, from `GET /v1/market/daily-universe`;
5. SPY and QQQ.

A name that is not a stock symbol is left out. Each row has the live price
and today's move from `GET /v1/market/quotes`, then the closes' 3-month trend
line, what you hold, the moves over 1 week, 1 month and 1 year, the RSI and the
move against the 200-day average, from `GET /v1/market/history`. The terminal
app's last six columns are the ones a phone hides. A watched stock has a `*`
after its symbol. Pressing a row, or Enter on it, opens the stock's page.
The quotes and closes are read 100 stocks a request, as in the terminal app. When prices cannot be read, the rows stay and an amber
line says why above the table, in the terminal app's words.

The section reads the account (no account, or an account the service cannot
read, means nothing held), the watchlist (a file that cannot be read fails the
section), the universe (left out when it cannot be read), then the quotes and
the closes.

**Looked-up stocks.** The terminal app keeps them in memory for the session. The
web app keeps them in the tab's `sessionStorage` (`web/src/lib/lookups.ts`): a
reload keeps them, a new tab starts without. `g` and opening any stock page add
one; nothing removes one. They are not a server route.

**`w` watches or unwatches** the stock on the row under the cursor or the
opened row, on Stocks › Stocks, Market scan and All stocks, Portfolio ›
Holdings and Orders, System › Data and a stock's page. It says "SYM is on your watchlist." (green)
or "SYM is off your watchlist.", then reads the page again. A row without a
stock, such as a multi-leg order, does nothing, as in the terminal app. The
watchlist is the file the terminal app writes, `watchlist.json` in the private
state directory, so a change in one app shows in the other when it next reads: within 20
seconds, or at once with `r`.

`web/src/sections/stocks.ts` copies `stockOrder` and `stocksPane`.
`TestWebStocksFixture` writes the inputs and Go's order, cells and tones to
`web/src/sections/testdata/stocks-input.json` and `stocks-rows.json`, and
`stocks.test.ts` expects the same. Rewrite them with
`UPDATE_WEB_FIXTURES=1 go test -run TestWebStocksFixture ./internal/cli`.
`i` (investigate) and `t` (theories tried) are described under
[Starting an investigation](#starting-an-investigation) and
[The stock key `t`](#the-stock-key-t).

### A stock's page

`/stocks/<SYMBOL>` shows one stock as the terminal app's stock page does, from
`GET /v1/market/stocks/{symbol}`. It is not a section. The ids `stocks`, `scan`
and `all` stay the Stocks tab's sections, and any other id in that tab is a
symbol, so section ids are lower case and symbols upper case. `/stocks/nvda`
goes to `/stocks/NVDA`. Other pages link to it with `stockLink("SPY")` from
`web/src/lib/stock.ts`.

The page shows:

- the symbol and name, the price, today's move since the previous close (green,
  red or grey) and the exchange with whether the stock is tradable;
- a year of daily closes, drawn with [Lightweight Charts](https://github.com/tradingview/lightweight-charts)
  in the theme's colours and redrawn when the theme changes. SPY, started from
  the stock's first price, is the grey line; it is left out for SPY itself. With
  fewer than 10 days there is no chart;
- Numbers: the terminal app's lines (52-week range, moves over 1 week to 1
  year against SPY, 50- and 200-day averages, RSI, daily range, volatility,
  beta, worst fall and money traded a day);
- News, the 12 newest headlines, and Splits, dividends and other changes, the
  10 newest.

Outside regular hours the price is the last price of all exchanges, 15 minutes
late. The page says so under the price, and the Numbers have a "Price from"
line. The page reads the stock again every minute, as the terminal app does for
an open stock, and shows when it was read as the sections do.

A part the service names in `unavailable` is reported in amber, such as "The
news could not be read: ...", and the rest of the page is shown. Three failures
get their own message: an unknown symbol ("No stock has the symbol ZZZZ."), a
symbol that cannot be one (it must start with a capital letter and have up to 20
capital letters, digits, dots or hyphens; the service is not asked) and a
service with no market view (it says to start the service with
`paper-account-credentials-file` and `paper-account-id`).

The page has `w`, which watches or unwatches the stock (see Stocks › Stocks),
and `t` (see The stock key `t`), with an **Actions** menu for touch. Opening the
page lists the stock in Stocks › Stocks for the tab's session, as the terminal
app's `openStock` does.

A link at the foot, "Theories tried on SYMBOL", opens Records › Opened on
`/v1/theory-records/stocks/<SYMBOL>`, as the key `t` does.

Not on the page yet: what you hold, investigations and posts by followed
accounts, which come from other routes, and the investigate action.

`web/src/stock/measures.ts` copies `measureStock` and `stockFacts`, with the Go
TA-Lib port's RSI (a flat series reads 50) and ATR. `TestWebStockFixture` writes service answers and Go's
numbers for them to `web/src/stock/testdata/`, and the web tests expect the
same. Rewrite them with
`UPDATE_WEB_FIXTURES=1 go test -run TestWebStockFixture ./internal/cli`.

### Stocks › Market scan

The latest scan of the whole market, from `GET /v1/market/scan` every 60
seconds. A service with no scan yet answers 404, and the section says so, as the
terminal app does. The line above the table gives the session, when it was
scanned and how the market narrowed: listed, traded, passed the liquidity
screen, ranked, and how many stocks had a split or a distribution in the window.

One row for each stock, in the terminal app's order: picks, movers, volume,
gaps, 52-week highs, then 52-week lows, each stock where it first appears. The
columns are Stock, Lists, Move, Gap, Volume (the ratio to the usual volume, such
as `3.5×`), Close and Why. Lists names every list the stock is on, such as
`pick, mover, gap`; the lists hold the same figures for a stock. Move and Gap
are green, red or grey; Gap, Volume, Close and Why are hidden on a narrow
screen. The row key is the stock's asset ID.

Pressing a row, or Enter on it, opens the stock's page. The terminal app opens
the scan's figures and the live view; here the page is the live view, and the
scan's figures (session, lists, close, previous close, open, move, gap, volume,
usual volume, 52-week range, splits and distributions) are the row's details,
which `?row=<asset ID>` shows. `w` and `t` work on its rows (see Stocks › Stocks
and [The stock key `t`](#the-stock-key-t)); `i` investigates the stock and asks the
scan's own question (see [Starting an investigation](#starting-an-investigation)).

`scanPane` in `web/src/sections/market.ts` copies the terminal app's
`scanPane`. `TestWebMarketFixture` writes a scan and Go's rows and head line for
it to `web/src/sections/testdata/` (`market-scan.json` and `market.json`), and
`market.test.ts` expects the same.

### Stocks › All stocks

Every stock with a stored daily price, from `GET /v1/market/closes` every 10
minutes (it changes once a session). About 13,200 rows, in the service's order.
The columns are Stock, Close, Move (from the previous close), Volume and
Session; a stock whose newest stored day is older than the newest session has
its Session dim. The line above the table says closes are as traded, not
adjusted for splits, so a split shows as a move.

The filter finds a stock by symbol (type `/` to reach it) among all rows at
once; 13,000 rows filter in about 20 ms. Pressing a row, or Enter on it, opens
the stock's page. `w` and `t` work on its rows, as on Stocks › Stocks; `i` is not
in the web app yet.

The pane is built once for each answer (`closesPane` in `web/src/sections/Market.tsx`),
so a read that finds the same data does not build 13,000 rows again.
`allStocksPane` copies the terminal app's, except that its last sentence names
the web app's keys. The same fixture, `market-closes.json`, checks it.

### Portfolio

Six sections, as in the terminal app's Portfolio tab. Holdings and Orders read
the Alpaca paper account (`GET /v1/broker-account`, every 15 seconds). Paper
book, Fills and Deposits read one of Mantik's own paper books (`GET
/v1/capped-books/{id}/owner-view`; Paper book every 15 seconds, Fills and
Deposits every 60). Paper book has the terminal app's keys for changing the
book. The other five only read.

Holdings and Orders identify the configured Alpaca paper account as their
source. Choosing a book changes Paper book, Fills and Deposits. It leaves
the broker account unchanged. The web app compares the selected book's
broker binding in `GET /v1/trading-records` with the account returned by
`GET /v1/broker-account` without displaying either account ID in the notice.
It reports a missing book or an unknown binding separately. If the book
list is unavailable, broker positions and orders remain readable.

**Which book.** The terminal app takes the book given with `--book`, else the
first book in `GET /v1/trading-records`, and `n` moves to the next. The web app
keeps the choice in the URL as `?book=<id>`, and remembers the book a URL last
named until the page is loaded again. A Portfolio or Home page whose URL names
no book shows that one, else the first. The book's keys act on the book the
page shows. Paper book lists the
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
`/stocks/SPY`, the stock's page. An order that spans several stocks, and a
holding such as `BTC/USD`, have no link.

### Main portfolio overview

Open **Portfolio → Paper book → Main portfolio overview**. The dialog reads
`GET /v1/portfolio-overview` through the signed-in web session. It follows the
service's explicit binding even if the page underneath shows a different book.
Expand a venue's commitments for pending and deployed amounts. **Open paper
book** goes to the bound stock book. Holdings and Orders continue to identify
the configured Alpaca paper account and compare it with the selected book.

**Managed capital** shows the service's entry eligibility message, including
any reason for refusing an entry. Check the observation time under **As of**.
The capital mode and account framework explain which rules apply. The broker's
equity, cash and buying power describe the account. **Managed funds** shows
the equity Mantik manages, allocated venue capital, available venue cash,
open capital, settled and unsettled cash, pending amounts, the next settlement
and its source. **Risk and limits** shows open stressed risk, remaining risk,
risk per trade, daily loss, drawdown and each venue's limit. For stocks,
stressed risk is the retained protective-loss estimate including the fee bound.
For Kalshi it is the whole maximum loss. Open capital and open risk answer
different questions and should not be added together.

The browser reads these figures from the overview without a separate broker
request. Missing values appear as **Unavailable**. If the service omits the
managed snapshot, the policy and both books remain visible. Neither a blank
reason nor a positive balance authorizes a trade. The retained stock book is
cash only. Simulated Kalshi has no margin.

The service shows one authorized budget. After the protected reserve, pending
orders and open cost, any surplus is uncommitted and any shortfall is a
deficit. A venue ceiling is the least of its unlocked settled cash, remaining
venue limit and uncommitted budget. Both ceilings overlap. Unsettled proceeds,
cash outside the promoted Kalshi sleeve and cash locked by safety controls
cannot fund an entry. A runtime binding includes shared reservations. The main
screen labels its remaining loss allowance **Risk available for new
entries**. The cash available for purchases appears separately under
**Managed funds**. Other managed schedules charge the full cost to risk
and label the corresponding upper bound **Spendable capacity**. A release
does not refund session turnover. Without a fresh reading or matching approval, that figure is
unavailable. A static binding alone cannot reconcile shared reservations.

The offline plan lists proposals in comparison order with the planner's
decision, capital cost including its fee bound, stressed risk, and binding or
deferral reasons. Its idle amount is what would remain after those proposals.
No proposal changes actual commitments. Commitment rows repeat the retained
open-risk attribution when it is available. Missing attribution is shown as
unavailable and never reconstructed from a current quote.
The overview gives no performance or qualification credit. A failed or stale
refresh hides the previous figures.

#### Private evidence

`mantik serve` reads the path in `MANTIK_PORTFOLIO_OVERVIEW_FILE` when it
starts. Leave it unset for an unbound service. A service token is mandatory
even on loopback. The route accepts no query parameters. It returns 404
(`portfolio_unbound`) without a path or runtime binding and 503 for missing authentication
configuration, unreadable evidence or an unreconciled pair. Missing books
and stale or missing required stock marks have separate messages. The
response omits the native account and order keys. Dollar strings preserve
up to six decimal places.

Supply one private JSON document of at most 1 MiB. The service reads it
on each request. Replace the file atomically and keep it outside Git.
Use only reviewed, display-safe policy, strategy and opportunity names.
The following synthetic binding matches the paired test journals. It
does not create or activate an account.

```json
{
  "Binding": {
    "PolicyVersion": "main-v1",
    "StockBookID": "main-stocks",
    "BrokerAccountID": "paper",
    "KalshiBookID": "contracts",
    "KalshiSleeveID": "main",
    "Budget": {
      "ID": "main",
      "Currency": "USD",
      "AuthorizedMicros": 100000000,
      "ReserveMicros": 10000000,
      "StockLimitMicros": 100000000,
      "KalshiLimitMicros": 100000000,
      "MaxAge": 30000000000
    }
  }
}
```

Use integer microdollars and a positive `MaxAge` in nanoseconds (30 seconds
above). The optional sibling `Allocation` holds the following retained
[offline allocation](portfolio-allocation.md) evidence in Go JSON format.

- `StockSHA256` and `KalshiSHA256` are the two `StateSHA256` values from the
  [paired readback](portfolio-capital.md#reading-retained-paper-books).
- `Owners` maps each commitment ID to its original `portfolio.Attribution`.
- `Plan` is the original `portfolio.Plan`. Its policy ID must equal
  `Binding.PolicyVersion`.

The service checks source hashes, age, policy, both balances, commitment
coverage and plan arithmetic. It trusts the supplied attribution and reasons
and never reruns a proposal. An absent or mismatched plan withholds strategy
names and decisions while the independently reconciled books remain visible.
No scheduler supplies this file automatically.

### Portfolio › Position history

Open `/portfolio/position-history` or choose **Position history**. The signed-in
session reads `GET /v1/position-history` every 15 seconds. Both apps use the
[main portfolio binding](#private-evidence), regardless of the selected book.
Filter by opportunity to follow a proposal through its fills and reviews.
Open a row for the individual record, original terms and last reviewed
outcome. The URL retains the row selection.

The optional `PositionAllocations` field in the private document supplies
the original capital decisions. See [operator history](position-review.md#operator-history)
for the evidence format, expiry rules and missing data.

### Portfolio › Holdings

The account's facts (equity, last move in green or red, cash, buying power,
holdings, the market's state, status) above a table of its positions: Stock,
Shares, Price, Worth, Gain or loss and Share (of the equity; hidden below 768
px). Rows keep the order the service sends. The market's state is worked out
when the account was read, in the browser's zone. Without a paper account the
section says "The service was started without an Alpaca paper account." If
Alpaca refuses the read, the section says "Mantik HTTP 502: ..." with Alpaca's
reason and offers **Try again**. `w` watches or unwatches the row's stock (see
Stocks › Stocks) and `t` opens the theories tried on it
([The stock key `t`](#the-stock-key-t)); `i` investigates it (see [Starting an
investigation](#starting-an-investigation)).

### Portfolio › Orders

The account's recent orders, newest first: Sent, Order, Stock, Shares, Filled,
At and Status. A status is green when filled, red when rejected and uncoloured
for the rest (for example `canceled`). An order with no single stock reads
"several". Without a paper account it says so, as Holdings does. The stock
keys `i`, `w` and `t` work on an order that has one stock.

### Portfolio › Paper book

The book as one page, in the terminal app's order: its state (green when ready,
amber when paused or only allowed to reduce its holdings, red when halted or
stopped by its kill switch), then equity, cash, settled cash, what it opened
with, its deposits, account type, **Changes recorded** (the book's version) and
**As of**, the time of its figures; **Trading so far** (bought, sold, fees, fills), **Holdings**,
**Strategies** and **Safety brakes**. Each strategy shows its strategy, stage,
status (active, paused or retired), gate, last budget and last review.

**Keys.** As in the terminal app: `p` pauses a strategy, `u` resumes one, `x`
retires one, `c` clears a halt, `d` records a $500 deposit and `n` moves to the
next book. Each acts on the book the page shows. The first five run
`mantik book` through [`POST /api/jobs`](#get-apijobs-post-apijobs) with kind
`book`:

1. The page reads [`GET /api/book-actions`](#get-apibook-actionsbookid) for
   the book's version and what each key can act on. When there is nothing to
   act on it says so in the terminal app's words, such as "The book is not
   halted." or "No strategy in this book can be resumed.", and sends nothing.
2. `p`, `u` and `x` ask for the strategy in a list of only the strategies the
   action can change: pause offers strategies that are neither paused nor
   retired, resume the paused ones that are not retired, and retire every one
   that is not retired. `d` asks when the money arrived (now, in UTC, to start
   with) and for the receipt, for the deposit that is due. `c` asks nothing.
3. The page sends the book, the version it read, the action and the owner's
   choice. The server reads the book again and builds the terms; the
   confirmation shows the terminal app's question and warning, and under them
   "Paper book <id>, after change <version>. Nothing is recorded if the book
   changes first." Retire's warning says it is permanent.
4. On yes the server runs `mantik book` only if the book is still at that
   version and the terms it builds again have the pin the owner was shown.
   Otherwise the page says "Paper book <id> changed after you saw it: it is
   now after change <n>, not <m>. Nothing was recorded." If the book changes
   after that check, the service refuses the stale version, and when the run
   ends the page says mantik book's reason: "… failed: owner service refused
   the action (HTTP 409): the book changed since that version, …; nothing was
   recorded."
5. When the run ends, Paper book, Fills and Deposits read the book again.

`n` moves to the next book the service lists, after the last back to the
first, by changing `?book=`, as the book buttons do. With one book it says
"There is only one paper book."

### Portfolio › Fills

The book's fills, newest first: When, Order, Stock, Shares, Price, Total, Fee
and Strategy (the last two hidden below 768 px). A row opens to the fill and
the allocation it belongs to.

### Portfolio › Deposits

The book's deposits, newest first: Received, Amount, Deposit and Where it came
from ("the book's own schedule", or the source the owner recorded). A row opens
to the deposit's record.

### Social › Accounts

The same table as the terminal app's Social › Accounts, from `GET
/v1/social-history`, read every 15 seconds: Account, Stocks, Posts, State and
Last read (hidden below 768 px). Stocks says what the watch looks for, either
its stocks or "any stock". State is green for reading, amber for waiting (never
read), red for failing (the connector reported an error), grey for paused, and
the provider's name for one that is not Bluesky. A row opens to the watch's
facts, the connector's problem when it has one, and its newest 60 posts.

Keys, each as the terminal app's, running `mantik bluesky-watch` through
[`POST /api/jobs`](#get-apijobs-post-apijobs) and reading the section again
when the run ends:

| Key | What it does |
|---|---|
| `b` | "Follow a Bluesky account": a form with Account (a handle, an @handle, a profile address or a DID; a bare name gets `.bsky.social`) and Stocks. It runs `--account <account> <stocks> --resume`. `b` also works on every page and from the palette. |
| `e` | "Stocks to look for in posts by <account>": one Stocks field that starts with the account's stocks. It runs `--account <account id> <stocks>`. |
| `a` | Asks "Look for any stock in posts by <account>?", then runs `--account <account id> --any-stock`. An account that already looks for any stock says so and asks nothing. |
| `p` | Asks "Pause <account>?" or "Resume <account>?" ("Posts already kept stay."), then runs `--account <account id> --pause` or `--resume`. |

`<stocks>` is `--symbols A,B` for the listed stocks (at most 16, any case, with
or without `$`, sorted and without repeats), or `--any-stock` when the field is
empty. A wrong symbol or an empty account keeps the form open with the reason,
as does a refusal from the server. The run's output is in Runs. The browser
leaves `--api-url` out and `mantik web` adds its own service address, so the
run changes the service the page reads. A row that is not a Bluesky account
refuses `e`, `a` and `p`.

### Social › Posts

The same table as the terminal app's Social › Posts, newest first: Posted,
Account (hidden below 768 px), Stocks and Post. It reads `GET /v1/social-history`
every 15 seconds and, when the journal has archived entries, the newest page of
`GET /v1/social-archive?kind=entry`, which it merges by sequence number. A
failed read of the archive leaves it out. Each stock a post names is a link to
the stock's page, in the Stocks column and above the details. A row opens to
the post's text, when it was posted and read, its kind, whether it started
research, its status and where to read it. `i` ("investigate its stock") opens
the investigation form with the post's first stock, or none (see [Starting an
investigation](#starting-an-investigation)). `o` opens the first stock the post
names, as the terminal app does.

### Social › Research started

The same table as the terminal app's Social › Research started, from `GET
/v1/social-research-dispatches`, read every minute, newest first: Stock, When
and Case (hidden below 768 px). The stock is a link to its page. A stock that
started research more than once is numbered in the row's key (`AAPL`, `AAPL
#2`). A row opens to the whole record.

### Social › Insider filings

The same table as the terminal app's Social › Insider filings, read every
minute: Filed, Stock, Bought, What happened and Who (hidden below 768 px). It
reads `GET /v1/sec-market-filings` and, when the intake is on, `GET
/v1/sec-market-research`; when cases are archived it also reads the newest page
of `GET /v1/sec-market-research/archive` and adds the finished cases that the
recent filings no longer list ("research finished"). A grey line above the table
says the rule (the size of buy, at most so many cases a day) and how many cases
are used. When the intake is off, the table says how to turn it on. A row opens
to the filing's facts, with a link to its page on EDGAR.

### Social › Limits

The terminal app's Social › Limits page, read every minute, not a table: a bar
for the posts and account changes the journal keeps (of 512) and one for the
posts that started research (of 256), green below 70%, amber from 70% and red
from 90%. Under them are the archive's counts, a note on retention and, for
each provider, how soon after posting Mantik reads a post (usually, fastest,
slowest). It reads `GET /v1/social-history`, `GET
/v1/social-research-dispatches` and `GET /v1/social-delay-profile`. If the last
two fail the page shows what it can, as the terminal app does. The two limits
are copied from Go constants, and `TestWebSocialFixture` keeps them the same.

### Trading › Windows

The terminal app's Trading › Windows, from `GET /v1/trading-records`, read every
minute. One row per declared window, in the order the service lists them:
Window, State, Closes, and (hidden on a phone) Strategy, Opens and Kind
(qualifying or rehearsal). The state is "opens in 2 days" (amber), "open"
(green), "closing its holdings" (amber), "finished" or "replaced" (grey). A
later window for the same book, strategy and share of the book replaces an
earlier one. A row opens to the window's state, kind, strategy, paper book,
benchmark, when it opens, until when it buys, when it ends and when everything
must be sold, how long it holds each position, what it needs to qualify, then
its assessment plan, if it has one, and its full record. As in the terminal
app, an opened window first asks the service what it allows now (`GET
/v1/forward-declarations/{id}/eligibility`): May buy now, Results are open and
Must sell now, each yes or no. If the service cannot say, the reason is shown
in red and the rest of the window still shows.

### Trading › Forward trials

The same table as the terminal app's Trading › Forward trials, from `GET
/v1/forward-trials` every 60 seconds: Trial, State, Stocks, Holds, Cycles and
Opens, with the newest admission first. State is `waiting`, `running`,
`closing`, `finished`, or `qualified` once the trial is promoted, and `unknown`
(red) when the trial book could not be read. Holds and Opens are hidden on a
phone. A row opens to the trial's theory and history score, its window (opens,
ends, all sold by), its forward record (holdings, last target, cycles, orders,
fills and budget), its assessment once concluded, and the records that
declared it (gate, window, assessment plan and admission run). Above these,
as in the terminal app, Next cycle says what the trial's next cycle does, read
from its window's eligibility when the row opens: it may buy or sell toward its
rule, buys nothing new, sells everything, takes no part, or, once promoted,
trades as a qualified sleeve. When is the trial collector's next weekday run.
Read-only: trials are admitted and collected by timers.

### Trading › Trial admissions

The same table as the terminal app's Trading › Trial admissions, from the same
route and interval: one row per admission run with its time, book, and the
number admitted, skipped, still running and covered stocks. A row opens to the
run's facts and each decision with its status, theory, stocks, score and
reason. Both sections read the same route, each when it is opened.

### Trading › Collector

The terminal app's Trading › Collector: the runs of the paper rehearsal's
collector, from its journal, newest first, read every 15 seconds from
[`GET /api/collector`](#get-apicollector). The columns are Run (when it ran),
Result, Window (hidden on a phone) and Why. The result is `collected` (green;
Why gives the cycle), `missed` (amber) or `failed` (red), each with its reason,
or `too early` (grey) for a run before its window opened, which missed
nothing. A row opens to the whole journal entry under "Collector run".

With no runs the page says "The collector has not run on this machine yet.", or
"No collector is set up on this machine. It is configured in <file>." when the
collector's settings file names none.

Key `a` ("run it now") asks "Start mantik-qual-collect.service?" with the
terminal app's warning: "The collector reads prices now and hands them to the
supervisor, as it does on its schedule. It records a real run in the open
trading window, and the supervisor may trade paper money from it." On yes it
starts the unit as a run (`systemctl --user start mantik-qual-collect.service`,
kind `systemctl`), and the section and Home are read again when the run ends.
Key `v` ("its log") starts `journalctl --user --no-pager --lines=200 --unit
mantik-qual-collect.service` as a run called "Collector log" (kind
`journalctl`), with no question. Like the terminal app's, both say "… Its
output is in Runs." and stay on the page; the output is in Runs › Output. The
server accepts the unit only while System › Services lists it. When the
collector is not installed, the page shows the server's reason ("that is not
one of Mantik's services"). Neither key needs a row.

### Trading › Tests

The terminal app's Trading › Tests, from `GET /v1/trading-records`, read every
minute: Test, Result, Strategy, and (hidden on a phone) Declared and Stocks.
The result is the gate's decision status with its underscores removed ("passed"
green, "rejected" red, "not decided" amber). A row opens to the strategy,
result, rules, stocks, benchmark and family, then each check with ✓ (passed),
✗ (failed) or – (skipped) and its reason, then the full record.

### Trading › Ideas

The terminal app's Trading › Ideas: Idea, State and Claim. The registries of
strategy ideas are built into `mantik`, so the page reads them from
[`GET /api/ideas`](#get-apiideas), which pairs them with the runs in
`/v1/trading-records`. The state is "not tested", "running" (amber), the gate's
status once a run has finished, "tested" for an idea that ran before the
registry, "replaced" or "on hold". A row opens to the claim, the registry,
signal, stocks, benchmark and source, why it is in its state, and its run.
Read every minute.

### Trading › Decisions

The terminal app's Trading › Decisions: the lists the service keeps at
`/v1/paper-decisions`, `/v1/paper-outcomes` and `/v1/paper-attribution`,
joined, newest first, read every minute. Columns: Record (decision, outcome
or attribution), ID, Action (hidden on a phone) and When. A list the service
does not offer (404) is left out; any other failure shows as an error. A row
opens to the whole record.

### Research › Investigations

The terminal app's Research › Investigations, from `GET /api/investigations`
and refreshed every 10 seconds: When, Stock, Facts (the number of numbered
facts; hidden below 768 px) and What it found (the write-up's summary, or "No
write-up." and why), newest first, at most 200. The stock page's link is in the
opened row.

A row opens to its note, as the terminal app lays it out: the title, the date
with "research note, not trading advice", the question, then the summary, what
stands out, risks, what to find out next, the theories and who wrote it, and
the numbered facts (prices, news, corporate actions, posts), the theories
already tried and what could not be read. The browser wraps the lines. The
note is read from `GET /api/investigations/{name}` when the row opens, not with
the list, so a list of 200 stays small. A link above the note opens the stock's
page (`stockLink`). A note is advisory research; the page does not present it
as evidence.

Key `o` ("open the stock") opens the stock page of the opened or selected note,
as the link does. With no row it says "Open a row first." Key `n` ("new
investigation") opens the investigation form (see [Starting an
investigation](#starting-an-investigation)); it needs no row. A run's new note
shows here when the run ends.

### Research › Theories

The terminal app's Research › Theories, refreshed every minute: one row for
each theory an investigation proposed, newest first. The columns are Proposed,
From (the stock investigated), Status (`kept` or `dropped`), Stage, Theory
(its name and cadence, or why it was dropped), Trades (hidden below 768 px)
and Why (hidden below 768 px). The text above the table says how many
theories were kept and what happens to them. A lead passed a filter and
nothing more, and none of this can place an order.

The page reads `GET /v1/theories`, then `GET /v1/theory-checks` and `GET
/v1/theory-records` for the Stage. As in the terminal app, the checks and the
records are extra: when one cannot be read, the sets still show, and the Stage
falls back to the history check, or to `waiting` for a kept theory. The Stage
is one of these:

| Stage | Meaning |
|---|---|
| `waiting` | Kept, with no history check yet. |
| `lead 0.97` | The history check kept it as a lead; the number is its score. |
| `dropped: <why>` | The history check dropped it. |
| `failed (n of 3)` | The latest check attempt failed; three failures leave no verdict. |
| `—` | Dropped when it was proposed. |
| `repeat of SET/N` | The same rule on the same stocks as an earlier theory. |
| `no verdict: every check failed`, `no verdict: its data` | No verdict on the rule: all three attempts failed, or the check dropped it for its data. |
| `in forward trial`, `trial passed`, `trial failed` | Where its forward paper trial stands. |
| `trial ended by an outage` | An outage ended the trial; it is no verdict. |

A row opens to the terminal app's detail: the reason, the labelled facts (status,
stocks, who proposed it, kind, cadence, warm-up, strategy), SPEC, EVIDENCE
CITED, HISTORY CHECK (with RUNS, BASE RUN BY YEAR and SCORES for a checked
theory) and RECORD (stage, why, the theory it repeats, its rule, forward trial
and outcome). The stocks it trades link to their pages. The evidence is read
from `GET /v1/theories/{id}` when the row opens. So is a kept theory's latest
history check, from `GET /v1/theory-checks/{set}/{number}`, as in the terminal
app: the list holds only the newest 100 checks, so a theory whose latest check
is older reads `waiting` in the Stage column but shows its check here. When
that route answers 404, the detail shows the list's check, or `waiting`; any
other error shows under the evidence with Try again. The record comes from
the list, and each read fails on its own, so the rest still shows. A note under
the history check says that a lead passed a filter on history and nothing
more; a note under the record says that a pass is forward evidence on paper,
not proof that the rule makes money. The spec is shown as fields, not as JSON.
Starting an investigation is not part of this page.

### Research › Theory outcomes

The terminal app's Research › Theory outcomes, from `GET /v1/theory-outcomes`
and refreshed every minute: how kept theories fared. The first row is all kept
theories, then there is one row for each kind, signal and cadence. The
columns are By, Value, Tried, Waiting, No verdict (hidden below 768 px),
Dropped, Leads, In trial, Passed, Failed and Aborted (hidden below 768 px).
The text above the table says how many investigations were read, how many
theories were proposed, kept, not kept and dropped as repeats, that older
investigations are left out when the service says so, and that a pass is
forward evidence on paper, not proof that a rule makes money. A row opens to
its counts and what each word means. As in the terminal app, the counts sort
as text.

### Research › Daily briefs

The terminal app's Research › Daily briefs, from `GET /api/briefs`, refreshed
every 60 seconds: Day, Equity, Return (the book's time-weighted return as a
percent) and Paper book, newest day first. A row opens to the brief: its paper
book, equity, return, cash, deposits, strategies and when it was written, then
"Full record", every field of the brief. The brief is read from
`GET /api/briefs/{name}` when the row opens.

### Research › Cases, News cases, Questions, Methods

The terminal app's four lists of research records, each read from the service
every minute and shown with `recordPane`, the same code as Records › Opened.
A row opens to the whole record in the field viewer. The lists are in
`web/src/sections/research-records.ts`, copied from `internal/cli`'s
`researchCases`, `researchNewsCases`, `researchQuestions` and `researchMethods`;
`TestWebResearchRecordsFixture` keeps the two the same.

| Section | Route and field | Order | Columns |
|---|---|---|---|
| Cases | `GET /v1/cases`, `routing` | newest first | Case (`id`), Started by (`owner`; hidden on a phone), Status, Matches (`match_count`, right-aligned; hidden on a phone), Updated |
| News cases | `GET /v1/news-cases`, `cases` | newest first | guessed from the first record |
| Questions | `GET /v1/hypotheses`, `questions` | newest first | guessed from the first record |
| Methods | `GET /v1/library`, `methods` | the service's order | Method (`id`), Kind (`definition.entry.kind`), Evidence (`definition.entry.evidenceclass`; hidden on a phone) |

"Newest first" reverses the order the service sends.
Guessed columns are the ones [Records › Opened](#records--opened) describes.
An empty list says "No research case is open.", "No news case is retained.",
"No research question is retained." or "The service has no methods."

### Research › Trials

The terminal app's Research › Trials, from `GET /v1/trading-records` (the route
Windows and Tests read), every minute: one row for each strategy family, in the
service's order, with Strategy family, Trials (how many trials were registered,
right-aligned) and Latest (when the last started). A row opens to the family's
record and says that every trial counts against the family, so more tries need
stronger evidence to pass. Empty, it says "No strategy trial is registered."
`web/src/sections/trials.ts` copies `trialsPane`.

### The stock key `t`

`t` ("theories tried") opens Records › Opened on
`/v1/theory-records/stocks/<SYMBOL>` for the stock of the opened row, or of the
row under the cursor. The path is in the URL, so Back returns to the section.
It works on Stocks › Stocks, Market scan and All stocks, Portfolio › Holdings
and Orders, System › Data and a stock's page. A row that is not a stock, such as `BTC/USD`, says "This row is
not a stock." The list is in `web/src/actions/stock.ts`; a stock row carries
its symbol in `row.detail.stock`, or links to the stock's page. The terminal
app's order on those pages is `i`, `w`, `t`.

### Starting an investigation

`i` ("investigate") on every page that has the stock keys, `i` anywhere else,
`n` in Research › Notes, `i` in Social › Posts and the run "Investigate a stock"
open the terminal app's form (`askInvestigateAbout`): the stock, "Question
(optional)" and "Written up by" (`claude`, `codex` or `nobody`, which collects
the facts only). The intro says the result is a private note, not trading
advice, and that it cannot place an order; the last field says a write-up
uses your own subscription and counts against the 40 model calls a day, counted
in UTC. The stock starts with the row's stock: the opened or selected row's
symbol, a market scan row's too, with the scan's question ("<its reason> What
explains that?", `marketscan.Row.Question`), a post's first stock, or empty.
The stock must be one symbol, and the question at most 500 bytes; the form
stays open with the reason when it is not, or when the server refuses.

It starts `mantik investigate` with `POST /api/jobs` (kind `investigate`) and
says "Investigating SYM… The note will be in Research, Investigations." When
the run ends it says how, and reads Research › Investigations and Home again,
so the new note is there. Write-ups stop at 40 model calls a UTC day; the note
then says the day's calls are used up.

### System › Health

The same table as the terminal app's System › Health, from `GET
/v1/operations`: Part, State, Why and Last worked, failing parts first, then
working ones, then those that are off. Each paper book's safety workers follow
the service's parts, and a book worker that is degraded outside regular trading
hours reads "market closed" in grey, as in the terminal app. The market phase
is taken when the snapshot was read, by a copy of the exchange calendar's
`PhaseAt` in `web/src/lib/market.ts`. A row opens to its readiness record and,
when it has one, its worker record.

### System › Problems

The same table as the terminal app's System › Problems, from `GET
/v1/exceptions?limit=100`, read every 15 seconds: Seen, State, Problem and
Part. Open problems come first, then the rest, each group newest first. State
is amber for open, green for resolved and red for failed. When the service has
more than 100 problems, a grey line above the table says the rest are in
Records. A row opens to the whole record.

Check again (`x`) rechecks an open problem, as the terminal app does: it starts
`mantik recover --operation recheck` for that problem as a run, with no
question first, and says "Checking quote stale… Its output is in Runs." The
section reads again when the run ends. On a problem that is resolved or failed
it says "This problem is already over." and runs nothing.

### System › Services

The same table as the terminal app's System › Services, from `GET
/api/services`, read every 10 seconds: Service, State, Next run and What it
does, for Mantik's systemd user units and the containers of its compose
project. State reads as it does there: "running", "next run Mon 14:45" for a
timer, "waits for its next run" for the service a timer starts, a container's
own status in lower case, and red `failed (failed)` or `inactive (dead)` for a
unit that is down (the supervisor, its safety quotes and every timer must be
active; a container must be running and healthy). Next run and What it does are
hidden below 768 px.

A row opens to what the unit does, its state and, for a timer, its next and
last run, and below them its log: the newest 200 lines, newest first, read
once when the row opens (**Reload** reads them again).

Start (`a`), restart (`t`) and stop (`x`) change the unit of the open row, as
the terminal app's keys do. Each asks first, with the terminal app's warning:
the supervisor's when it would be restarted or stopped, the collector's when it
would be started, the safety quotes' when they would be restarted or stopped,
and otherwise what the unit does. On yes it runs `systemctl --user <verb>
<unit>` as a run, says "Restart mantik-supervisor.service… Its output is in
Runs.", and reads the list again when the run ends. A container row says
"Containers are changed with scripts/install.sh or docker compose." and
runs nothing. The warnings come from `hostinfo.Unit.Warning`, which the
terminal app and `GET /api/services` both call, so the two cannot differ.

### System › Data

The same table as the terminal app's System › Data, from `GET
/v1/trading-records`, read every minute. Above the table is one line for each
interest-rate series (`Cash rate DTB3: 3.6% on 2026-12-10 (1.3K days)`). The
table lists each stock with retained daily prices: Stock, Days, From and To.
The stock is a link to its page, `/stocks/<SYMBOL>`, and pressing anywhere on
the row follows it. Rows do not open details. `t` opens the theories tried on
the row's stock ([The stock key `t`](#the-stock-key-t)) and `w` watches or
unwatches it (see Stocks › Stocks); `i` investigates it (see [Starting an
investigation](#starting-an-investigation)).

### System › Activity

The same table as the terminal app's System › Activity, newest event first:
When, Number, What happened and About. About is the first of the event's
exception code, case, observation and exception ID that it has. It reads the
service twice, as the terminal app does: `GET /v1/activity?limit=1` for the
newest sequence number, then `GET /v1/activity?limit=100&after=<newest -
100>&through=<newest>` for the last 100 events. It reads again every 5
seconds. A row opens to the event.

New events arrive above the rows the reader is looking at, so the section
keeps their place. The filter and the opened row are in the URL and stay. The
table is not redrawn from scratch, and when the reader has scrolled down it
scrolls by the height of the new rows, so the rows in view do not move. A
reader at the top sees the new rows arrive. An opened event that falls out of
the 100 shown says so.

### Runs › Start a run

The terminal app's Runs › Start a run (`tuiRuns` in `internal/cli/
tui_actions.go`): the same runs, with the same descriptions and in the same
order, from `web/src/actions/runs.ts`. `TestWebRunsFixture` writes the terminal
app's titles and descriptions to `web/src/sections/testdata/runs.json`, and
`runs.test.ts` expects the same. Rewrite it with
`UPDATE_WEB_FIXTURES=1 go test -run TestWebRunsFixture ./internal/cli`. Enter on
a row ("start") starts it. The palette lists each run as "start", on every page.

| Run | Starts |
|---|---|
| Investigate a stock | The investigation form, above. |
| Research what is due | `mantik research` (`POST /api/jobs`, kind `research`). |
| Follow a Bluesky account | Social › Accounts' `b`. |
| Run the collector now | Trading › Collector's `a`, with its warning. |
| Write today's brief | `mantik daily-brief` for the first paper book, dated in New York (kind `daily-brief`). It writes into the `briefs` directory of the private state directory, and the run's end reads Research › Daily briefs again. With no paper book it says "There is no paper book yet." in amber and starts nothing. |
| Test a registered strategy idea, Show a strategy test, Show the paper trading run, Run the research desk, Run the model analyst | The command form of Runs › All commands, with the terminal app's arguments written; the paper trading run's `--id` is the book Home shows. |
| Show the registered strategy ideas | `mantik programme`, titled "Registered strategy ideas". |
| Run any other command | Runs › All commands. |

Follow a Bluesky account and Run the collector now run the other section's key,
with its form or its confirmation.

### Runs › Output

The runs started from the web app, newest first, as the terminal app's Runs ›
Output lists its own: Started, Run, State and Took, from
[`GET /api/jobs`](#get-apijobs-post-apijobs), read every second. State is amber
"running", green "done" or red "failed"; a stopped run failed with the error
"stopped". Took is how long the run took, or has taken so far, written as Go
writes a duration (`1m15s`), and is hidden below 768 px. The list belongs to
`mantik web`, not to the browser: every signed-in browser sees the same runs, a
reload shows them again, and they end when `mantik web` stops. It keeps the
newest 50. The terminal app's runs are its own and are not listed.

A row opens to the command as a reader would type it, why it failed, and its
output so far as plain text without colours. While the run runs, the page
follows its output over server-sent events from
[`GET /api/jobs/{id}/events`](#get-apijobsidevents), so each line is sent once,
as it is written, and the page stays scrolled to the newest line unless the
reader scrolls up. When the run ends the page reads its output once from
`GET /api/jobs/{id}`, and does not read it again. If the stream drops before
the run ends, the page reads the output once, says so, and does not follow the
run any more; Reload follows it again, and so does reloading the browser. A
page keeps the newest 256 KiB of a run's output, as the server does. The
terminal app shows only the newest 200 lines of a running run; the page shows
them all. The list of runs is still read every second.

`x` stops the run under the cursor, or the opened one, after the terminal app's
question "Stop this run?" with the run's title. The run gets an interrupt and
is killed if it has not ended 5 seconds later. On a run that has ended, `x`
says "This run has already ended." (the terminal app does nothing).

### Runs › All commands

Every command `mantik help` lists, by name, with what it does, from
[`GET /api/commands`](#get-apicommands). The commands that would start an app
or a server inside the app (`tui`, `web`, `supervise`, `serve`,
`supervision-mcp`, `converse` and `observe`) are left out, as in the terminal
app. A row opens to what the command's `--help` prints, read when it opens.

`a` opens the terminal app's form for the command: a settings file and the
arguments, with the caret in Arguments. The arguments are split as the
terminal app splits them, at spaces except inside quotes, and a leading `~/`
means the home directory; no shell reads them. The settings file holds
`NAME=value` lines, such as the collector's
`~/.config/mantik/qual-collect.env`, whose values the command gets in its
environment. The page shows the file's path, never its values. When the
server refuses the arguments or the settings file, the form says why and stays
open. `alpaca-paper`, `incubation` and `qual-collect` can place or cancel paper
orders, so before one of them runs the page asks "Run mantik <command>?" with
"This command can place or cancel orders in the paper account.", unless its
arguments only read (`--help`, or `--action show`). Once the run starts, the
page opens Runs › Output on it.

### Records › All records

The same list as the terminal app's Records › All records: each catalogue the
service publishes, in the reader's words, with its service path. It comes from
[`GET /api/record-lists`](#get-apirecord-lists), which serves the Go list in
`internal/recordlists` that the terminal app also reads, so the two cannot
differ. Both read it once an hour. Pressing a row, or Enter on the row under
the cursor, opens that catalogue under Opened, as Enter does in the terminal
app, and Back returns to the list. Keys: `enter` ("open the list") opens the
selected row's catalogue, the same as pressing it, and `o` ("open a path") is
described under Opened.

### Records › Opened

Any service path as a table, or as one record when its answer is not a list.
The path is in the URL (`/records/list?path=%2Fv1%2Fcases`), so Back and a
reload show the same answer, and the page reads it every minute. Type a path
above the table and press **Open** to see another; that adds a history entry
and clears the filter, the sort and the opened row.

- A path must start with `/v1/`. Anything else is refused in the page, with
  "A service path starts with /v1/.", before any request, whether it was typed
  or came from the URL. The page reads the path as the browser does, so
  `/v1/../api/home` is refused too, and `/v1/a/../b` is read as `/v1/b`.
- The table is the answer's longest list of records (the first when two tie).
  The line above it names the path and the list's field. The columns are
  guessed from the list's first record, as the terminal app does (`guessColumns`):
  an `id`, or a field that ends in `id`; a `status`, `state`, `action` or
  `kind`; up to two short text fields; and a time. Columns after the first two
  are hidden below 768 px. Rows keep the service's order. A repeated first cell
  gets `#2`, `#3` and so on, and a few words (ready, failed, open, none) have a
  tone. When the first cell is empty, the row's position names the row.
- Key `o` ("open a path") asks for a path in a box and opens it here, from
  this page or from All records. As in the terminal app, a path without the
  leading slash gets one. A path outside `/v1/` is refused in the box before any
  request, by the same check as above.
- The rest of the answer is one more row, "everything else in this answer".
- Any row opens in the field viewer, the same layout as System › Health.
- An answer with no list of two or more records opens as a page: the whole
  answer in the field viewer, titled with the path.
- Text from the service is cleaned as the terminal app does: line breaks and
  tabs become spaces, and control and invisible characters are dropped.

`web/src/sections/records.ts` copies the terminal app's column guess.
`TestWebRecordsFixture` writes answers of several shapes and Go's columns,
keys, cells and tones for them to `web/src/sections/testdata/records.json`, and
`records.test.ts` expects the same from the TypeScript. Rewrite them with
`UPDATE_WEB_FIXTURES=1 go test -run TestWebRecordsFixture ./internal/cli`. Where
the browser differs from Go:

- It reads numbers as JavaScript does, so an integer above 2^53 loses its
  last digits, and a number the service wrote with a trailing zero
  (`1.50`) is shown as `1.5`. Go's encoder writes neither.
- An object with keys that look like whole numbers (`"1"`, `"2"`) lists them
  first, in numeric order.

### Kalshi › Markets, Forecasts, Calibration, Book, Opportunities

The same five views as the terminal app's Kalshi tab, from the service's
[Kalshi routes](kalshi-book.md#in-the-service-and-the-terminal-app), with the
terminal app's columns, words and details. Kalshi paper money is its own: no
section adds it to the portfolio, Home or the SPY comparison, and every head
says so. A service without a route says so in the section, as the terminal app
does, such as "The service has no Kalshi markets route."

- **Markets** (`GET /v1/kalshi/markets?limit=5000`, every minute): each market
  as last seen, with how many are collected and how many are listed.
- **Forecasts** (`GET /v1/kalshi/forecasts?limit=2000`, every minute): the
  weather forecasts with the chance of yes, the outcome once Kalshi settled the
  market (pending, yes or no) and the Brier score.
- **Calibration** (`GET /v1/kalshi/calibration` and
  `/v1/kalshi/calibration/daily-high-normal-v2`, every minute): one report for
  each model version that has one, never pooled, with its forecasts, settled
  and pending counts, Brier score and the filled probability buckets.
- **Book** (`GET /v1/kalshi/book`, every 15 seconds): the paper book's state
  (green running, amber paused), paper balance, what no sleeve holds and the
  change count, then a row for each sleeve. A rehearsal sleeve's label is amber
  and its details say "none: a rehearsal sleeve earns no credit". A row opens
  to the sleeve's capital, cash, positions, resting and ended intents, fills
  and settlements.
- **Opportunities** (`GET /v1/kalshi/opportunities?limit=1000`, every minute):
  the arbitrage log, newest first, with each set's cost, fees, payout and edge
  after fees.

**Keys.** `p` pauses the book and `u` resumes it, each after the terminal app's
question and warning ("Pause the Kalshi book?", "Resume the Kalshi book?").
On yes the page sends [`POST /api/kalshi-book/{action}`](#post-apikalshi-bookaction)
with `{"confirmed":true}`. It says "The Kalshi book is paused." or "The Kalshi
book is running.", and "Nothing to do: ..." when the service answers that the
book is already in that state. The service saves the change at the book's
version, as `mantik kalshi-book` does.

## Browser checks

`make web-e2e` runs the Playwright checks in `web/e2e` against a real
`mantik web` in a real Chromium. It is not part of `make verify`, because it needs a
browser. CI runs it in its own job, `web-e2e` in `.github/workflows/mirror-ci.yml`
(part of the Mirror CI gate), and `make web-e2e WEB_E2E_INSTALL=--with-deps`
there also installs Chromium's system libraries.

```bash
make web-e2e                       # build the app and mantik, install Chromium, run the checks
cd web && MANTIK_BIN=../bin/mantik pnpm e2e   # run them again without rebuilding
```

What the target does: `pnpm build` and `go build` (so the binary embeds the
current app), `playwright install chromium` (only Chromium; the browser build
follows the exact `@playwright/test` version in `web/package.json`, which
`scripts/test_web_build.py` requires to stay pinned, and lands in
`~/.cache/ms-playwright`, about 720 MB for Chromium and its headless shell),
then `pnpm e2e`. Reports and traces go to `web/test-results` and
`web/playwright-report`, which Git ignores; a failed test keeps a trace
(`pnpm exec playwright show-trace <trace.zip>`).

The harness, `web/e2e/harness.ts`, is what later flows reuse:

- Each Playwright worker starts a fake service and a `mantik web` in front of
  it, on free ports (`mantik web --addr 127.0.0.1:0` reports the port it got),
  and stops both when it ends. The `harness` fixture holds them, and `baseURL`
  points at `mantik web`.
- `mantik web` runs with a bare environment: `HOME` is a temporary directory,
  so its sign-in key is created there and never under `~/.local`, and the
  service token is random for each run. It never uses the running service, the
  running `mantik-web` unit or their ports.
- `FakeService` answers `GET` routes from JSON fixtures
  (`harness.service.route("/v1/operations", fixture("sections/testdata/operations.json"))`),
  answers 401 to any request without its bearer token, and records every
  request it gets. A flow adds the routes its section reads.
- `signIn(page, harness)` signs in the way a person does: the one-time link
  from `mantik web link`, then the **Sign in** button.
- `watchResponses(page)` and `expectNoToken(harness, responses, page)` record
  every response (URL, headers, body) and fail if the service token appears in
  one, in the page, in the browser's cookies or in `mantik web`'s log.

`web/e2e/signin-health.spec.ts` is the first flow. A page request, a forged
cookie and a `/v1` read without a session get the sign-in page or 401 and never
reach the service; a signed-in browser opens System › Health and shows rows from
the fake service, the service saw the token and no cookie, and the token is in no
response; a sign-in link works once.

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
  manifest and removing it from `webPending`. An action is added to
  `web/src/actions/registry.ts`, its key to the section's `actions` in the
  manifest, and its `"tab/section key"` entry is removed from `webPending`;
  `web/src/actions/registry.test.ts` fails when the registry and the manifest
  differ.
- Go writes test fixtures that the web tests read, so a ported mapping cannot
  drift from the Go one. `TestWebHealthFixture` writes an operations snapshot
  and the rows `healthPane` makes of it, in and outside regular hours, to
  `web/src/sections/testdata/`, and `TestWebHomeFixture` the overviews of Home
  and the cards `homeModelOf` makes of them; `TestWebServicesFixture` writes
  the units `GET /api/services` can send and the rows `unitsPane` makes of them
  (the times and the timer's clock are left out, because the browser writes
  them in its own zone); `TestWebPhaseFixture` in
  `internal/exchangecalendar` writes `PhaseAt` for 276 instants around
  holidays, closures, weekends and clock changes to
  `web/src/lib/testdata/market-phases.json`; `TestWebPortfolioFixture` writes a
  paper account, four paper-book views and the Portfolio panes and page Go makes
  of them, with Go's text for dollars, shares and percentages
  (`portfolio-input.json`, `portfolio.json`).
  `TestWebProblemsFixture`, `TestWebDataFixture` and `TestWebActivityFixture`
  do the same for `problemsPane`, `dataPane` and `activityPane`: Go writes the
  service answer and the rows (and head lines) it makes, and each section's
  test expects the same from the TypeScript pane. Times are left out of the rows,
  because each side writes them in its own zone. `TestWebSocialFixture` does the
  same for Social's `watchesPane`, `postsPane`, `insiderPane` and Research
  started (`researchStartedColumns`), and writes the two limits for Limits.
  `TestWebTradingFixture` does the same for Trading's Windows, Tests, Ideas and
  Decisions (`trading-input.json` and `trading.json`). `TestWebJobsFixture`
  writes runs as `GET /api/jobs` lists them and the cells `jobCells` makes of
  them, with their states, tones and run times (`jobs.json`, `jobs-rows.json`).
  `TestWebStocksFixture` does the same for Stocks › Stocks (`stockOrder` and
  `stocksPane`). `TestWebCollectorFixture` writes a collector journal, its
  windows and the rows `collectorPane` makes of them (`collector.json`,
  `collector-rows.json`). Rewrite them all with
  `UPDATE_WEB_FIXTURES=1 go test -run TestWeb ./internal/cli ./internal/exchangecalendar`.
  `TestWebNotesFixture` writes what the server answers for a few notes and
  briefs (`notes.json`, `briefs.json`) and what the terminal app shows of the
  same (`research.json`): table cells, a note's lines laid out without
  wrapping, and a brief's facts. The web tests expect the same text, so
  `web/src/sections/note.ts` cannot drift from `stockNoteLines`. Rewrite them
  with `UPDATE_WEB_FIXTURES=1 go test -run TestWebNotesFixture ./internal/cli`.
  `TestWebTheoriesFixture` writes the theory sets, checks, records and
  outcomes the Theories sections read, and what `theoriesPane` and
  `theoryOutcomesPane` make of them (`theories.json`, `theories-rows.json`):
  the rows, the text above the table and, for each theory, the words of its
  detail. `web/src/sections/theories.test.ts` expects the same from
  `theories.ts`. `TestWebKalshiFixture` writes the answers the Kalshi tab
  reads and what the terminal app makes of them: each table's columns, head,
  rows and opened details, and the calibration page (`kalshi.json`,
  `kalshi-rows.json`). Go writes the times in UTC, and
  `web/src/sections/kalshi.test.ts` reads them in UTC.

A table section is a `TableSection` (`web/src/sections/TableSection.tsx`) with
a service path (or a local `/api/` route) and a function that turns the answer into a `Pane`
(`web/src/table/pane.ts`): columns, rows of cells with a tone and an optional
number to sort by, and each row's details. It mirrors the terminal app's
`tuiPane`, so a section is ported by rewriting its Go loader in TypeScript. A
row's details are parts (a record, labelled facts or lines of text). A row can
also name a route to read when it opens (`Detail.read`), for a record too big
to send with every refresh; Investigations, Daily briefs and Theories do.
`Detail.alsoRead` names more routes, each shown after the last with its own
error; `lazyOrNone` makes a 404 mean "none" rather than an error. Theories
reads the evidence, then a kept theory's history check. `Detail.after` holds
parts that follow what the reads give, as Theories puts the record last.

## Local routes

`mantik web` answers some questions itself, because the service does not
publish them or because the page would otherwise make a dozen reads. Local
routes are JSON and live under `/api/`. Like the forward, they need a session.
They answer GET and HEAD, and only the job and watchlist routes also take POST;
any other method gets `405 {"code":"method_not_allowed"}`. An unknown `/api/`
path gets `404 {"code":"not_found"}`. The server reads the service with its own token and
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
| `book_id`, `books`, `book` | The paper book shown (`?book=<id>`, else the first one), every book's ID, and the shown book's `state`, `tone` and `view`. `view` is `GET /v1/capped-books/{id}/owner-view` as the service sends it. |
| `windows` | Trading windows that are open, open later or are closing their holdings; finished and replaced ones are left out. Each has `id`, `rehearsal`, `strategy`, `state`, `tone`, `start` and `entry_end`. |
| `safety`, `last_run` | The supervisor's safety check (`current`, and `text` when it is not) and the collector's newest run. |
| `markets` | `quotes` (the indexes, stocks held and watched) and `movers` (every collected stock with a known move, best first). A quote's `move` is a percent and is left out when unknown. |
| `posts` | `following` (accounts) and the `latest` kept posts, newest first. |
| `data` | The live data feeds (`feeds`), the stocks with daily prices (`prices`) and `cash_rates`. |
| `investigations` | The newest saved investigations: `at`, `symbol`, `text`. |
| `services` | Mantik's background services on this machine. |

A part that could not be read is empty (or left out) and named in `failed`; the
answer is still `200`. A list with nothing in it is `[]`, not `null`. With
`?book=<id>` the route shows that paper book, as the terminal app's `--book`
does; a book the service does not have is named in `failed`. An ID that is not
a paper book's (letters, digits, `_` and `-`, at most 64) is refused with
`400` and code `bad_book`, before the service is asked.

### `GET /api/services`

Mantik's background services on this machine, the list the terminal app's
System › Services shows: `hostinfo.Services.List` in `internal/hostinfo`. It is
a JSON array, `[]` when there are none, of units sorted by name, systemd units
first and then containers:

| Field | Meaning |
|---|---|
| `unit` | The unit's name, or the container's. |
| `load`, `active`, `sub` | systemd's states. For a container `active` is `active` when it runs (else Docker's state) and `sub` is Docker's status text, such as `Up 2 hours (healthy)`. |
| `description` | What it does. |
| `next`, `last` | A timer's next and last run, and those of the service it starts. Left out when unknown. |
| `docker`, `timed` | Whether it is a container, and whether a timer starts it. |
| `warnings` | For a systemd unit, what the terminal app says before each change, by `start`, `restart` and `stop` (`hostinfo.Unit.Warning`). Left out for a container, which `scripts/install.sh` or `docker compose` changes. |

Only `mantik-*` units that systemd lists for the user, and containers of
Mantik's compose project (`COMPOSE_PROJECT_NAME`, else `mantik-dev`), are
read. When systemd does not answer the status is `502` and the code
`host_unreadable`, with the reason as `error`.

### `GET /api/services/log?unit=<name>`

The newest 200 log lines of one unit, newest first:
`{"unit": "<name>", "lines": ["…"]}`. It reads `journalctl --user` for a systemd
unit and `docker logs` for a container. The name must be one of the units
`GET /api/services` lists right now. Any other name answers
`404 {"code":"unknown_unit"}` and no log is read; a name that could not be a
Mantik unit or a container name (an option such as `-f`, a path, a space)
runs no command at all. A log that cannot be read is `502 host_unreadable`.
Neither service route runs a command that changes a unit.
[`POST /api/jobs`](#get-apijobs-post-apijobs) starts, restarts or stops one of
Mantik's units, which System › Services' `a`, `t` and `x` use.

### `GET /api/collector`

The collector's runs, the list the terminal app's Trading › Collector shows,
newest first. The journal is `qual-cycles.jsonl` in the directory the
collector's settings file names as `QUAL_JOURNAL`
(`hostinfo.CollectorCycles`); the file is `~/.config/mantik/qual-collect.env`.
The answer is `{"configured", "settings_file", "runs"}` (`web.Collector`):
`configured` says whether the settings file names a collector, and
`settings_file` is where it is kept. Each run has:

| Field | Meaning |
|---|---|
| `number` | The run's place counted from the oldest, which is 1. It names the row. |
| `at` | When it ran. |
| `state`, `why`, `tone` | What came of it, as `overview.CycleState` says it: `collected`, `missed`, `failed` or `too early`, with the reason and `good`, `warn`, `bad` or `dim`. |
| `window` | The declaration it collected for. |
| `record` | The whole journal entry. |

A run that missed before its window opened is `too early`, so the route reads
`/v1/trading-records` for the windows; when the service cannot answer, the
status is `502` with the code `service_failed`, and when the journal cannot be
read `502 host_unreadable`. It only reads.

### `GET /api/ideas`

The strategy ideas registered in this build of `mantik`, and the runs the
service has recorded for them. Trading › Ideas reads it.

| Field | Meaning |
|---|---|
| `programmes` | Each registry, oldest first: `programme` and its `hypotheses`. A hypothesis has `name`, `registered`, `statement`, `source`, `proposer`, `signal`, `cadence`, `stocks`, `benchmark` and `test_window`, and `spent`, `replaced_by` and `hold` when it has them. The executable recipes in the registries are left out. |
| `runs` | The `programme_runs` of `GET /v1/trading-records`, as the service sends them. |

When the service cannot be read the answer is 404 with no message (an older
service), or 502 with `service_unreachable` or `service_failed`.

### `GET /api/investigations`, `GET /api/investigations/{name}`

The private investigation notes in `investigations/` of the state directory
(`~/.local/state/mantik`), read with `hostinfo.ListInvestigations` and
`ReadInvestigation`, which the terminal app's loaders share.

The list is `{"investigations": [...]}`, newest first, at most 200 (`[]` when
there are none). Each entry (`web.InvestigationRow`) has `name` (the file name,
such as `20261212T154400Z-NVDA.json`), `at`, `symbol`, `stock` (the company's
name, left out when the note has none), `facts` and `found`. The second route
returns the whole note as `hostinfo.Investigation` writes it.

### `GET /api/briefs`, `GET /api/briefs/{name}`

The saved daily briefs in `briefs/` of the state directory. The list is
`{"briefs": [...]}`, newest day first. Each entry (`web.BriefRow`) has `name`,
`date`, `book_id`, and `equity` and `return` as the brief holds them (decimal
strings, `return` a fraction; empty when the brief has no number). The second
route returns `{"date", "brief"}` (`web.Brief`): the brief with the Go field
names `service.DailyBrief` has. The request and source saved beside it are not
sent.

For both pairs:

- `{name}` is a file name in that directory. A name that is empty, `.` or `..`,
  or holds a slash, a backslash or a NUL byte, answers `400
  {"code":"bad_name"}`, as does a name an investigation's file cannot have. The
  read goes through `os.Root`, so it cannot leave the directory. A symbolic
  link, a directory and a file that is not a note or brief answer `404
  {"code":"not_found"}`, and links are left out of the lists.
- A missing directory is an empty list. A directory that cannot be read answers
  `500 {"code":"unreadable"}`.
- Without `Config.StateDir` they answer `503 {"code":"no_state_directory"}`.
  `mantik web` sets it to the same state directory as the terminal app.

### `GET /api/record-lists`

The service's catalogues in the reader's words, from `recordlists.All()` in
`internal/recordlists`, which the terminal app's Records › All records also
reads. It does not read the service.

```json
{"lists": [{"title": "Research cases", "path": "/v1/cases"}, {"title": "Recorded problems", "path": "/v1/exceptions?limit=100"}]}
```

`lists` is in the order the terminal app shows. Each `path` starts with
`/v1/` and can be read through the `/v1` forward.

### `GET /api/jobs`, `POST /api/jobs`

The runs this `mantik web` started, and starting one. They run on the machine
`mantik web` runs on, as the user it runs as.

GET answers `{"jobs": [...]}`, newest first, at most 50 (`web.JobView`):

| Field | Meaning |
|---|---|
| `id` | The run's number, counted from 1 since `mantik web` started. |
| `title` | Its name, such as `mantik version`. |
| `command` | The command as a reader would type it, with the program's base name. |
| `state` | `running`, `done` or `failed`. |
| `started`, `ended` | When it started and ended. `ended` is left out while it runs. |
| `error` | Why it failed, such as `exit status 1` or `stopped`. Left out otherwise. |

POST takes one JSON object (`web.JobRequest`, sent as `application/json`, at
most 16 KiB) that names a kind of run and its fields. The server builds the
program and its arguments from it and never starts a shell. It runs only:

| `kind` | Fields | Runs |
|---|---|---|
| `mantik` | `command`, `arguments`, `settings`, `confirmed` | `mantik <command> <arguments>` with the running `mantik` binary. `command` must be one that `GET /api/commands` lists. `arguments` are as typed; they are split as the terminal app splits them (`internal/commands`). `settings` names a file of `NAME=value` lines (read by `hostjob.ReadEnvFile`) whose values go only into the run's environment. When the command calls the service (`commands.CallsService`) and the arguments name no `--api-url`, the server adds `--api-url <service>` at the end. |
| `systemctl` | `verb`, `unit` | `systemctl --user <verb> <unit>`, where `verb` is `start`, `restart` or `stop`. |
| `journalctl` | `unit` | `journalctl --user --no-pager --lines=200 --unit <unit>`. |
| `investigate` | `symbol`, `question`, `writer` | `mantik investigate <SYMBOL> --api-url <service> --writer <writer> --dir <state>/investigations [--question <question>]`. `symbol` is one stock symbol (any case); `question` is at most 500 bytes; `writer` is `claude` (when left out), `codex` or `none`. |
| `research` | none | `mantik research --api-url <service> --dir <state>`. |
| `daily-brief` | none | `mantik daily-brief --url <service> --book <first paper book> --date <today in New York> --outbox <state>/briefs`. The book is read from `/v1/trading-records`. |
| `recheck` | `exception` | `mantik recover --api-url <service> --exception <exception> --operation recheck --request-id web-<time>`. `exception` is a recorded problem's id: letters, digits and `_ . : -`, at most 128, starting with a letter or digit. The server names the service and makes a new request identity for each run; the browser sends neither. It is the only way to run `recover`, and only with `recheck`. |
| `book` | `book`, `version`, `action`, `strategy`, `received_at`, `receipt`, `confirmed`, `action_id`, `pin` | `mantik book --api-url <service> --id <book> --action <action> --action-id <id> --expected-version <version> --confirm <pin>`, with `--strategy-id`, or `--amount 500 --source <receipt> --effective-at <time>` for a deposit. The server builds the terms with `internal/bookaction`, as the terminal app does, and gives the run the service token in `MANTIK_API_TOKEN`, never in the arguments. See below. |

`investigate`, `research` and `daily-brief` are the runs of Runs › Start a run
that need what only the server knows: the service's address and the private
state directory (`Config.StateDir`; without it they are refused). The browser
sends the stock, the question and the writer, and nothing else: no arguments,
no paths, and none of `command`, `arguments`, `settings`, `confirmed`, `verb`
or `unit`. A `daily-brief` with no paper book is `400 {"code":"no_book"}` and
makes the briefs directory only when there is one.

For `systemctl` and `journalctl`, `unit` must be one of Mantik's own systemd
user units (`mantik-*.service` or `mantik-*.timer`) that `GET /api/services`
lists at that moment. A container is not a unit here. A field that does not
belong to the kind, such as `exception` with another kind, is refused. Every
kind but `book` takes an optional `title` of at most 80 characters; without
one the run is called `mantik <command>`, `Start <unit>` (with its verb),
`Log of <unit>` or `Checking a problem`. A book action's run is named as in
the terminal app, such as "Pause a strategy spy-hold".

A `book` request names a paper book (`book`, as `mantik book --id` takes it),
the book's `version` the owner decided on, and an `action`:
`pause_strategy`, `resume_strategy` and `retire_strategy` take a `strategy`;
`owner_clear_halt` takes nothing more; `deposit` takes `received_at` (RFC
3339) and `receipt`. The browser never sends terms. The server reads the book
from the service and refuses, before anything runs, a version that is no
longer the book's, a strategy the action cannot change, a halt clear on a book
that is not halted, and a deposit when none is due. Without `confirmed` it
answers 409 with the terms and their action ID and pin. The confirmed request
sends `action_id` and `pin` back; the server reads the book again, builds the
terms again with that action ID, and runs them only when the version is
unchanged and the pin matches. The action ID is `web-<action>-<UTC time>`, or
the due deposit's ID (`deposit-YYYY-MM-DD`) for a deposit.

Answers:

- `201` with the run and `Location: /api/jobs/<id>`. The run goes on after the
  answer.
- `400` with a `code`, before anything runs: `not_allowed` for a kind,
  command, verb or unit outside the table, or a field that does not belong to
  the kind; `bad_symbol`, `bad_question` and `bad_writer` for an investigation
  the form should not have sent; `no_book`; `bad_arguments` for a quote that is not closed; `bad_settings` for
  a settings file that cannot be read or holds no settings; `bad_title`; and
  `bad_request` for a body that is not one JSON object of these fields.
- `409 {"code":"confirm_required","title":"Run mantik incubation?","warning":"…","error":"…"}`
  for `alpaca-paper`, `incubation` and `qual-collect`, which can place or
  cancel paper orders, unless `confirmed` is true or the arguments only read
  (`--help`, or `--action show`). `title` and `warning` are the terminal app's
  question and warning, kept in `internal/commands` so both apps say the same.
  The page shows them in its confirmation dialog and, on yes, sends the request
  again with `"confirmed": true`. A book action's 409 also has `terms` ("Paper
  book <id>, after change <version>. Nothing is recorded if the book changes
  first."), `action_id` and `pin`, and the page sends the last two back.
- `409 {"code":"book_changed"}` when the book is no longer at `version`, and
  `409 {"code":"terms_changed"}` when the terms built again do not have `pin`.
  Nothing runs, and `error` says that nothing was recorded.
- For a book action, `400` with `bad_book` for a book ID `mantik book` would
  refuse and `bad_terms` for terms the terminal app would not send (with its
  reason, such as "write the time like 2026-12-11T15:04:05Z"), and `502
  book_unreadable` when the service cannot give the book.
- `415` when the body is not sent as JSON, and `502 host_unreadable` when the
  services cannot be listed.

A settings file's values never appear in an answer, an error or the log: an
error names the file, never a line of it. A POST from another site (its
`Sec-Fetch-Site` or `Origin` says so) is refused with `403` by the server's
cross-origin protection, and one without a session gets `401`, as on every
route.

Runs belong to the `mantik web` process. They end when it stops, as the
terminal app's end when it quits: each gets an interrupt, and `mantik web`
waits up to 6 seconds for each before it exits. Without a runner
(`Config.Jobs`) the job routes answer `503 {"code":"jobs_unavailable"}`.

A run inherits `mantik web`'s environment. Like the terminal app, `mantik web`
puts the service token there at start (`MANTIK_API_TOKEN`, or the token
`scripts/install.sh` wrote for this machine's service), so commands that call
the service, such as `bluesky-watch`, `investigate` and `recover`, are let in.
The token never reaches the browser or the log. A run also calls the service
`mantik web` forwards to: for a command that calls the service, the server
adds `--api-url <service>` unless the arguments name another address, so a
`mantik web --api-url` other than the default reaches its runs too. The
commands that call the service are listed in `internal/commands`
(`callService`), and a test checks that list against each command's help.
`demo` takes `--api-url` too, but without it runs in memory, so it gets none.

### `GET /api/book-actions?book=<id>`

What each of a paper book's owner actions can act on now, for Paper book's
keys. The server reads the book from the service and answers
`web.BookActions`: `book`, `version` (the change an action is decided on) and
`actions`, keyed by `pause_strategy`, `resume_strategy`, `retire_strategy`,
`owner_clear_halt` and `deposit`. Each has:

| Field | Meaning |
|---|---|
| `title`, `intro` | The form's title and first line, in the terminal app's words: the action's warning, or the deposit that is due. |
| `strategies` | For pause, resume and retire: the strategies the action can change, in the book's order. |
| `nothing` | Why there is nothing to act on, such as "The book is not halted." |
| `error` | Why the action cannot be offered, such as a deposit schedule that cannot be read. |

A missing or malformed `book` answers `400 {"code":"bad_book"}`, and a book
the service cannot give `502 {"code":"book_unreadable"}`.

### `POST /api/kalshi-book/{action}`

Pauses or resumes the Kalshi paper book, for Kalshi › Book's `p` and `u`.
`action` is `pause` or `resume`; any other is `404 {"code":"not_found"}`. The
body is JSON, and without `{"confirmed":true}` the answer is `409
{"code":"confirm_required"}` with the terminal app's `title` and `warning`,
and nothing reaches the service. A confirmed request makes the server POST
`/v1/kalshi/book/<action>` to the service with the token, for the book the
service's cycle runs (the browser names no book), and answers the book's view
(`service.KalshiBookView`). The service's 409 (the book is already in that
state, or changed during the save) and 404 pass through with its words as
`conflict` and `not_found`; any other failure is `502`. Like every change, the
route refuses a request that does not come from the app's own origin.

### `GET /api/jobs/{id}`

One run with `lines`: what it has printed so far on standard output and error,
as plain lines (`hostjob.PlainLine`: colours and control characters removed, a
tab as four spaces, a progress bar at its last state). The newest 256 KiB are
kept. `lines` is `[]` before the run prints anything. An unknown id answers
`404 {"code":"unknown_job"}`.

### `GET /api/jobs/{id}/events`

A run's output as server-sent events (`Content-Type: text/event-stream`,
`Cache-Control: no-store`), for a page that follows a long run. Only GET is
accepted; any other method answers `405`. An unknown id answers
`404 {"code":"unknown_job"}`, as the other run routes do.

Two kinds of event, each with a JSON object as its data:

- `output`, `{"from": 2, "lines": ["…", "…"]}`: keep the first `from` lines you
  hold, then add `lines`. The first event has `from` 0 and every line the run
  has kept, which is `[]` before it prints anything. After that, `from` is the
  first line that changed: the last line sent when it was not finished yet (it
  had no line break) or when a carriage return redrew it, so such a line is
  sent again, whole, each time it grows. The lines are plain, as in
  `GET /api/jobs/{id}`.
- `end`, the run as `GET /api/jobs` lists it, with its final `state`. It comes
  after the last `output` event. The server then ends the stream, so the
  browser's `EventSource` must close it, or it would reconnect and replay the
  output.

A run keeps only its newest 256 KiB of output. When a reader is so far behind
that older lines were dropped before they were sent, the next `output` event
has `from` 0 and starts at the oldest line the run still has: the reader
replaces everything it holds, which is what `GET /api/jobs/{id}` would show. A
reader that keeps up never sees this. A page that streams a very long run
keeps only the newest 256 KiB itself, so it never holds more than the server.

Events for a burst of output are batched: at least 100 ms pass between two
`output` events, and the stream otherwise waits for the run to write; it does
not poll. A `: keep-alive` comment goes out after 20 seconds without an event,
so a proxy does not close a quiet stream. A run that has ended gets its output
and the `end` event at once. Each event is flushed as it is written
(`http.ResponseController`), and the route is not wrapped by anything that
buffers or compresses; `X-Accel-Buffering: no` is set for proxies that would.
`tailscale serve` passes the stream through. Closing the page ends the request,
and the server frees the stream at once; the run goes on. A write that takes
30 seconds fails and ends the stream.

### `POST /api/jobs/{id}/stop`

Asks the run to stop and answers with it at once. The run gets an interrupt
and is killed if it has not ended 5 seconds later; it then has the state
`failed` and the error `stopped`. Stopping a run that has ended does nothing.

### `GET /api/commands`

The commands Runs › All commands lists, from `internal/commands`, which the
terminal app's list also reads:

```json
{"commands": [{"name": "bars-backfill", "about": "Retain daily price history for chosen stocks"}], "settings_file": "/home/me/.config/mantik/qual-collect.env", "settings_found": true}
```

`settings_file` is the collector's settings file, which the command form names
as an example, and `settings_found` says whether it exists. When a form's
arguments name `DATABASE_URL` and the file exists, the form starts with it, as
the terminal app's does. Only the path is sent, never the values.

### `GET /api/commands/{name}/help`

What `mantik <name> --help` prints, as `{"lines": [...]}` of plain lines, with
the terminal app's 10-second limit. A name that `GET /api/commands` does not
list answers `404 {"code":"unknown_command"}` and runs nothing. A command that
prints nothing and fails answers `502 host_unreadable`.

### `GET /api/watchlist`, `POST /api/watchlist`

The stocks you watch: the file `watchlist.json` in the private state
directory, which the terminal app reads and writes through the same code
(`hostinfo.Watchlist` and `hostinfo.ToggleWatch`). Without a state directory
both answer `503 {"code":"no_state_directory"}`. A file that cannot be read is
`500 {"code":"unreadable"}`, and a POST then leaves it alone.

`GET` answers the list, sorted:

```json
{"symbols": ["AAPL", "NVDA"]}
```

`POST` takes one symbol and watches it when it is not on the list, or unwatches
it when it is, as the terminal app's `w` does, so repeating a request undoes it:

```json
{"symbol": "AAPL"}
```

It answers `{"symbol": "AAPL", "watched": true}`, where `watched` says whether
the stock is on the list now. The symbol must match `hostinfo.StockSymbol`
(capitals, digits and dots, starting with a letter, 16 characters at most), and
the body must hold nothing else; otherwise the answer is
`400 {"code":"bad_symbol"}` and the file is untouched. The file is replaced
whole through a temporary file, with mode 600, as the terminal app writes it.
Like every change, the route refuses a request that does not come from the
app's own origin, and the server handles one POST at a time.

## The app and its build

The source is in `web/`: React, TypeScript, Vite, pnpm and Vitest, with
TanStack Router, Query and Table, Tailwind CSS 4 and the shadcn/ui components
the app uses (in `web/src/components/ui`; `web/components.json` configures the
shadcn CLI), built on Radix and cmdk. `@/` in an import is `web/src/`. `make web`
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
  `internal/cli`, the responses listed in `webRouteTypes` in `scripts/webtypes`
  (`overview.Overview` and `service.PortfolioOverview`), and every
  Go type they reach through a field that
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
- Anything the terminal app does not decode from `/v1` and no local route
  answers with. The cards' text (`homeModel`) is the terminal app's own type
  and is written out by hand in `web/src/sections/home.ts`.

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
