# Market scan

`serve --market-scan` scans the listed US stock market after each trading
day's close. It stores a year of daily bars for every listed stock, applies the
liquidity screen and ranks the liquid stocks by the day's move, volume, opening
gap and new 52-week highs and lows. Research then investigates the top picks.

The scan only feeds research. It creates no strategy, order, size or
allocation, and a pick is not evidence that a stock will move again. It is
step 1 of the [research loop](../plans/research-loop.md).

## Turning it on

```sh
mantik serve \
  --market-scan \
  --market-scan-credentials-file /path/to/alpaca-credentials.json \
  --market-scan-journal /path/to/market-scan-journal
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `--market-scan` | off | Runs the scan worker |
| `--market-scan-credentials-file` | none | Alpaca key and secret, or OAuth token, in the usual mode-0600 JSON file. The paper-account file works |
| `--market-scan-journal` | none | A private directory for the original provider responses. It must not be another worker's journal: the process that opens a journal locks it |
| `--market-scan-at` | `16:30` | New York time to scan each session, from 16:15 to 23:59. A session's bars are complete 15 minutes after the 16:00 close |

The credentials and journal flags are refused without `--market-scan`, and
`--market-scan` is refused without them.

## When it runs

The worker checks once a minute. The scan is due for the latest session whose
scan time has passed: on a trading day after 16:30 that is the same day; on a
weekend, a holiday or before 16:30 it is the previous session. The exchange
calendar in `internal/exchangecalendar` decides which days are sessions.

A session gets one scan. When the service starts and the latest due session
has none, the worker scans at once. After a failure it waits 5 minutes, then
10, 20, 40 and 60, and a scan that takes longer than 45 minutes is stopped and
tried again.

## What it reads

1. **The asset list.** Alpaca's active US equity list, one request. The scan
   keeps assets that are tradable, not on OTC, and whose symbol the bar store
   accepts (`^[A-Z][A-Z0-9.]{0,15}$`). A symbol two assets share is left out.
2. **Share-basis actions.** Every forward, reverse and unit split, stock
   dividend and spin-off that Alpaca processed in the scan window, for the
   whole market, read in 31-day ranges (13 requests for a year). The ranges
   run through the day of the scan, so an action processed after its ex-date
   is still found.
3. **Daily bars.** Raw SIP bars, 100 symbols a request. A stock starts from its
   last stored session, so a correction to that session is read again. A stock
   with no stored bars, or none in the last 380 days, gets 380 days. In the
   first scan after a start, a stock whose stored history begins inside the
   window gets the whole window once.

Bars go to the daily bar store (`mantik_daily_bars`) under the stock's Alpaca
asset ID, at most `storage.MaxDailyBarWrite` bars a write. Each response is
kept in the journal before it is read. Nothing in the journal or the bar store
is deleted.

When the daily-bar worker has already stored a newer reading of a stock's bar,
the scan writes that stock alone and keeps the newer reading.

### Requests and time

The scan's client spaces its bar requests 0.6 s apart, about 100 a minute,
because the same Alpaca key serves the quote workers and the market view, and
the free plan allows 200 a minute in all. The asset list and action requests
are 1 s apart.

These are estimates from the request sizes; the first live run will give the
real numbers, which the scan records in `counts.requests`. The active list had
14,406 assets on 2026-11-15, OTC included, so the scan lists at most about
14,000 stocks, 140 bar requests of 100 symbols.

| Run | Requests | Time |
| --- | --- | --- |
| First scan | 1 asset list, 13 action pages, about 140 × 7 bar pages (4,000 bars a page): about 1,000 | about 10 minutes |
| Each day after | 1 asset list, 13 action pages, about 140 bar pages | about 2 minutes |

The first scan adds about 3 million rows to the bar store and about 0.5 GB to
the journal; each day after adds one row per stock and a few megabytes, mostly
the asset list.

## The screen and the figures

The scan applies the [stock-universe](stock-universe.md) screen to the listed
stocks: a close of at least $5 and at least $1 million traded a day over 20
sessions, with a session no more than 7 days old. It screens at the UTC
midnight after the session, or at the scan's own time if that is later, so it
sees the session's bar and nothing after it.

For each liquid stock with a bar for the session and a previous close:

| Figure | Meaning |
| --- | --- |
| Move | Close against the previous close, in percent |
| Gap | Open against the previous close, in percent |
| Volume ratio | The session's volume against the mean of the 20 sessions before it. Needs 21 sessions |
| 52-week high and low | Whether the session's high (low) beat the highs (lows) of the 251 sessions before it. Needs 252 sessions |

Each row has a short reason, such as "It rose 14.0% on 5.0 times its usual
volume. It opened 10.0% above the previous close. It reached a new 52-week
high."

### Splits

Bars are raw, so a two-for-one split would look like a 50% fall. The scan does
not adjust prices. It leaves figures out instead:

- A stock with a share-basis action whose ex-date is after the previous
  session and on or before the scanned one is not ranked at all.
- A volume ratio or 52-week figure is left out when such an ex-date falls
  inside its window. The row lists the ex-dates in `share_actions`.

An action is matched to a stock by every ticker the action names and every
ticker the stock's bars used in the window. A ticker another company used
earlier in the year can therefore leave a figure out that was sound. Cash
dividends do not change the share basis and are not checked.

## The ranked lists

Each list holds up to 25 rows:

| List | Order |
| --- | --- |
| `movers` | Largest move, up or down |
| `volume` | Highest volume ratio |
| `gaps` | Largest gap, up or down |
| `new_highs` | New 52-week highs, largest rise first |
| `new_lows` | New 52-week lows, largest fall first |
| `picks` | The first row of each list in turn, then the second, skipping repeats |

Ties go to the symbol, then the asset ID.

## The record

The scan is stored in `mantik_market_scans`, one row per session date. A second
scan of a session that already has one changes nothing. The table refuses
updates and deletes.

PostgreSQL schema 135 adds the table. Older binaries refuse schema 135.
Rollback uses a private pre-upgrade backup with its matching binary.

A record holds the session date, when it was made, when the asset list was
read, the screen, the counts (`listed`, `priced`, `liquid`, `ranked`,
`share_actions`, `new_highs`, `new_lows`, `requests` and the bars inserted,
corrected and unchanged) and the six lists. Each row has the asset ID, symbol,
open, close, previous close, move, gap, volume, usual volume, volume ratio,
52-week high and low and the reason.

## Service routes

They need the service token and work whether or not the worker runs.

| Route | Reply |
| --- | --- |
| `GET /v1/market/scan` | The latest scan; 404 with code `market_scan_not_found` when there is none |
| `GET /v1/market/scans` | The latest 100 scans without their lists |
| `GET /v1/market/scans/{date}` | The scan of one session, `YYYY-MM-DD`; 400 for another form, 404 when there is none |

## Readiness

`mantik readiness --scope market_scan`, `/v1/readiness/market_scan` and
`/readyz?scope=market_scan` report the `market_scan` capability:

| Status | Code | When |
| --- | --- | --- |
| `not_configured` | `market_scan_not_configured` | The service runs without `--market-scan` |
| `ready` | `market_scan_current` | The latest session whose scan time passed more than an hour ago has a scan |
| `degraded` | `market_scan_missing` | It has none, or the worker has not read the store since the start |
| `degraded` | `market_scan_failed` | It has none and the last attempt failed |

The hour after the scan time lets a scan finish before readiness reports it
missing.

## Research and the terminal app

`mantik research` adds the latest scan's top picks after the stocks that
followed posts, holdings, the watchlist and followed accounts made due. Each
pick's question is its reason followed by "What explains that?". `--scan-picks`
sets how many picks it considers (default 10, 0 to 25). A pick with a note
from the last 20 hours is skipped, as other stocks are.

The terminal app shows the latest scan under Stocks › Market scan: the counts,
then every row of every list. A row opens to its figures and then the stock.
`i` investigates the stock with the scan's question filled in, and `w` adds it
to the watchlist. Records › All records lists the past scans. Once the scan has
filled the bar store, the Stocks list no longer adds every stock with stored
bars; it adds them only while there are 100 or fewer.

## Limits

- The asset list is today's. A stock delisted before the scan is not in it, so
  a scan says nothing about stocks that stopped trading.
- Bars are Alpaca's SIP bars as first read. The scan rereads a stock's last
  stored session each day, which catches most corrections; older corrections
  are not looked for.
- The scan is a list of things to look at. It is not a backtest, it earns no
  qualification credit and nothing reads it as evidence for a decision.
