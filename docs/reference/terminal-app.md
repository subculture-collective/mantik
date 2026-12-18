# Terminal app

`mantik`, or `mantik tui`, opens the terminal app. It shows everything the
service retains, the Alpaca paper account and stock prices, and it starts
runs. The service sends it the account and the prices only when it was started with
[`--paper-account-credentials-file` and `--paper-account-id`](alpaca-paper.md#account-view).

```bash
mantik                              # the service on 127.0.0.1:40880
mantik tui --view stocks            # open on one tab
mantik tui --api-url URL            # another service
```

The app takes the service token from `MANTIK_API_TOKEN`. Without it, the app
reads the token from the [deploy script](../../scripts/install.sh)'s `.env`
(`${MANTIK_STATE_DIR:-~/.local/state/mantik-deploy}/.env`), but only for a
loopback service on the port in that file. When output is not a terminal,
`mantik tui` prints the line-based `mantik supervise` views.

## Tabs

| Tab | What it shows |
| --- | --- |
| Home | What needs attention, the account, the paper book, trading windows, markets, posts, background services. The top line says which session the market is in |
| Stocks | Prices and moves of the stocks the paper account holds, the reviewed universe the service collects daily prices for, the stocks you watch or looked up, SPY and QQQ. One stock opens to a year's chart, numbers, posts, news and corporate actions. The [market scan](market-scan.md) of the latest session: one row per stock, naming every list it is on. All stocks: every stock with stored daily prices, about 13,000, with its latest close, the move from the close before, volume and session; closes are as traded, not adjusted for splits, and the list is read every 10 minutes. Press `/` to find one; it opens to the live view |
| Portfolio | Account holdings and orders, the paper book's strategies, fills and deposits, and [Position history](position-review.md#operator-history) for the bound main portfolio |
| Social | Followed Bluesky accounts, their posts (with the newest page of archived posts), the research they started, retention limits |
| Trading | Trading windows, [forward trials](forward-trials.md#in-the-terminal-app-and-the-daily-brief) and their admission runs, collector runs, strategy tests and ideas, decisions |
| Research | Investigations, the [theories](theories.md) they proposed and how they fared, daily briefs, research cases, news cases, questions, trials, methods |
| System | Readiness, each paper book's safety workers, problems, background services and their logs, kept data, the activity log |
| Runs | Things to start, the output of what was started, every `mantik` command |
| Records | Every list the service publishes; any record opens, whatever its shape |
| Kalshi | The [collected markets](kalshi-data.md), the [weather forecasts](kalshi-weather.md) with their outcomes and Brier scores, each model version's calibration, the [paper book](kalshi-book.md#in-the-service-and-the-terminal-app) by sleeve (positions, intents, fills, settlements) and the [arbitrage log](kalshi-recipes.md). Portfolio can also show the bound promoted sleeve’s reviewed positions. Kalshi stays outside Home and the SPY comparison. Rehearsal sleeves earn no credit. Open it with Tab or `:`, because `1` to `9` stop at Records |

`:` searches everything the app can do, `?` lists the keys of the page, and
`g`, `i` and `b` look up a stock, investigate one and follow a Bluesky account
from anywhere.

## Keys

A section's own key wins over these: on a page with an action on `s`, `s` runs
the action instead of sorting. The [web app](web-app.md#keys) has the same
keys, except that Tab and Shift+Tab move the focus there.

| Key | What it does |
| --- | --- |
| `1` to `9` | Opens that tab, on the section it showed last |
| Tab, Shift+Tab | Opens the next or previous tab |
| `h`, `l`, `[`, `]`, ←, → | Opens the previous or next section of the tab, wrapping round |
| `j`, `k`, ↓, ↑ | Moves the cursor one row; on an opened row or a page of text, scrolls it |
| PgDn, PgUp, Ctrl+D, Ctrl+U, Space | Moves a page |
| Home, End, `G` | Goes to the first row, or the last |
| Enter | Opens the row under the cursor |
| Esc, Backspace | Closes the opened row; with none open, clears the filter |
| `J`, `K`, Shift+↓, Shift+↑ | Scrolls the details beside the list, or the opened row |
| `/` | Filters the list: every word must appear in the row. Enter keeps the filter, Esc clears it |
| `s`, `S` | `s` sorts by the next column, and after the last column returns to the original order; `S` reverses the order |
| `r` | Reads the section again now |
| `g`, `i`, `b` | Goes to a stock, investigates one, follows a Bluesky account |
| `:`, Ctrl+K, Ctrl+P | Opens the palette |
| `?` | Lists the keys and the page's actions |
| `q`, Ctrl+C | Quits; with runs still going, asks first |

### Portfolio › Position history

Press `:` and choose Position history. Use `/` to filter by opportunity or
record, then Enter to inspect one source alongside the last reviewed state.
The app reads `GET /v1/position-history` every 15 seconds while open. The
[main portfolio binding](web-app.md#private-evidence) selects both books
independently of `--book`. The service requires its owner token.

## What it can change

Everything but the stock watchlist and the Kalshi book's pause changes through a `mantik` or
`systemctl --user` command, shown with its output under Runs › Output. Changes
to a paper book or a background service, and commands that can place paper
orders, start only after `y`. The service keeps its own checks: an owner
action names the book version it was decided on, and the service refuses it if
the book has changed.

| Where | Keys |
| --- | --- |
| Social › Accounts | `b` follow an account, `e` change its stocks, `a` look for any stock, `p` pause or resume it |
| Stocks | `i` investigate, `w` watch, `t` the theories tried on the stock. On a market scan row, `i` asks the scan's question |
| Portfolio › Paper book | `p` pause, `u` resume or `x` retire a strategy, `c` clear a halt, `d` record a deposit |
| Trading › Collector | `a` run the collector now |
| System › Problems | `x` recheck a problem |
| System › Services | `a` start, `t` restart or `x` stop one of Mantik's user services |
| Kalshi › Book | `p` pause or `u` resume the whole book. The service saves it at the book's version, as `mantik kalshi-book` does, and the screen says when the book was already in that state |
| Runs | start a run, or any `mantik` command with its options |

The app never places an order itself. The collector run and the commands under
Runs do what they do from a shell, with one difference: a command that calls
the service gets `--api-url` with the app's own service at the end, unless its
arguments name another, so a `mantik tui --api-url URL` reaches its runs too.

The app's own files are private to the user, under `~/.local/state/mantik`:
the stock watchlist, investigations and daily briefs.

## Stock investigations

```bash
mantik investigate AAPL --question "Why did it fall?"
mantik investigate AAPL --writer none       # the facts without a write-up
```

An investigation collects prices, corporate actions, news and retained posts
about one stock and numbers each fact. A subscription model (`--writer claude`
or `codex`) can then write them up. Statements that cite no collected fact are
left out, and the note says how many. Write-ups stop at 40 model calls in a UTC
day, counted with any others that use `~/.local/state/mantik/model-journal`.

Notes are saved with mode 0600 under `~/.local/state/mantik/investigations`.
A note is advisory research. Nothing in Mantik reads it back as evidence, and
it cannot open a case, finalize a decision or place an order.

A write-up may also propose up to three [theories](theories.md): typed trading
rules over prices and volume that later steps of the research loop test. The
service checks and stores them, and the note lists which it kept and why it
dropped the others. A theory cannot place an order either.

**Research → Theories** lists every theory. Its Stage column says how far
the theory got. Before a forward trial it shows the
[history check](theory-check.md): `waiting` for a kept theory not checked yet,
`lead` with its score, `dropped:` with the reason, `failed (n of 3)` when the
latest attempt failed, and `—` for a theory dropped when it was proposed.
`repeat of SET/N` marks a theory dropped because it repeats one already tried
on the same stocks, and `no verdict` one whose three check attempts all
failed. After admission it shows `in forward trial`, then `trial passed`,
`trial failed` or `trial ended by an outage`. Opening a row shows the theory,
then a HISTORY CHECK section with the outcome, the window, the cutoff note,
each run, the base run by year, the before- and after-cutoff periods and the
deflated Sharpe, then a RECORD section with the stage, the reason, the
theory it repeats, the forward trial and its outcome. A lead passed a filter
on history and nothing more, and a passed trial is forward evidence on paper,
not proof that a rule makes money.

`t` on a stock opens every theory tried on it, from
[`/v1/theory-records/stocks/{symbol}`](theories.md#theory-records). The next
investigation of a stock reads those theories too, and its note lists them
under "Theories already tried".

**Research → Theory outcomes** counts how kept theories fared: one row for all
of them, then one per kind, per signal (what a score reads) and per cadence,
with columns for each stage from waiting to a forward trial's outcome. These
are the [counts](theories.md#outcome-counts) a research desk declaration may
carry.

### On a schedule

```bash
mantik research --show      # the stocks that are due, without investigating
mantik research --max 2     # investigate the first two
```

`mantik research` investigates the stocks that are due. First come those that a
followed account posted about; the saved note closes their research case. Then
come the stocks you hold, watch or follow, in that order, each starting with
the largest price move. Last come the top 10 picks of the latest
[market scan](market-scan.md) (`--scan-picks`), each asking why it moved. A
stock is due again after 20 hours (`--again`), or when an account posts about
it again.

[`mantik-research.timer`](../../scripts/systemd/mantik-research.timer) runs it
every hour from 7:10 to 19:10 New York time on weekdays, two stocks a time:

```bash
cp scripts/systemd/mantik-research.{service,timer} ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now mantik-research.timer
```

## Trading hours

US stocks trade from 21:00 to 20:00 New York time, five days a week, but only
on some exchanges overnight. In regular hours (9:30 to 16:00) the app shows
IEX's live price. Outside them it shows the last price of all exchanges, 15
minutes late, and says so. Daily prices still come from regular hours alone.

Mantik itself trades and protects positions in regular hours only.

## Following a Bluesky account

```bash
mantik bluesky-watch --account name.bsky.social
mantik bluesky-watch --account name.bsky.social --symbols AAPL,SPY
mantik bluesky-watch --account name.bsky.social --any-stock
mantik bluesky-watch --account name.bsky.social --pause
```

This resolves the account's permanent ID on Bluesky's public API and writes a
`research` [social watch](owned-social-watches.md). A new account looks for any
listed US stock its posts name as `$SYMBOL`, unless `--symbols` lists up to 16.
Repeating the command with `--symbols` or `--any-stock` edits the watch. In the
app, leaving the Stocks field empty means any stock. Any-stock watches need the
service's market view (`--paper-account-credentials-file`) to check that a
symbol is a listed stock. Posts are read only while the service runs with
[`--social-bluesky-journal`](owned-social-watches.md#bluesky-intake-14).

## Service routes

All six need the service token and only read.

| Route | Reply | Kept for |
| --- | --- | --- |
| `GET /v1/market/quotes?symbols=A,B` | Latest IEX price and the previous close, for 1 to 100 stocks | 15 s |
| `GET /v1/market/history?symbols=A,B` | About a year of adjusted daily closes | 10 min |
| `GET /v1/market/stocks/{symbol}` | One stock's description, quote, daily prices, news and corporate actions; a part that could not be read is named in `unavailable` | 1 min |
| `GET /v1/market/closes` | Every stock with a stored bar in the 14 days up to the newest stored session: its latest close, volume and session, and the close and session before, as traded (not adjusted for splits). `session` is the newest stored session | not kept |
| `GET /v1/market/daily-universe` | The reviewed universe the daily collector keeps current: `configured`, and `symbols` in order (empty without a collector). The market scan stores prices for many more stocks | not kept |
| `GET /v1/trading-records` | Paper books, strategy tests, trading windows, trial counts and retained price history | not kept |

The market routes answer 404 with code `market_view_not_configured` without an
account, 404 with `unknown_stock` for a symbol Alpaca does not know, 422 for a
malformed symbol and 502 when Alpaca could not be read. Market readings are
for people: the service does not retain them, and they are not evidence for a
decision, a fill or qualification.

The market scan's routes, which read recorded scans, are listed in its
[reference](market-scan.md#service-routes), the history check's in
[its reference](theory-check.md#service-routes), the forward trials' in
[theirs](forward-trials.md#routes), and each theory's whole record in
[the theories reference](theories.md#theory-records). The Kalshi tab's routes
are in the [paper book reference](kalshi-book.md#in-the-service-and-the-terminal-app).
