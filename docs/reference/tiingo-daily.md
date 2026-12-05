# Tiingo end-of-day history

Since #160, Tiingo's end-of-day prices are the gate's bar and action source for
the whole window from 2006, since #189 from December 1998 for the sector ETFs
of hypothesis 5, and since #192 from 1993 for SPY in hypothesis 6. The owner
decided on Tiingo on 2026-12-05 after the
[#159 source checks](../research/pre-2016-daily-history-source.md). Alpaca bars
and actions stay as a cross-check, and Alpaca records that list a pay date
supply each asset's pay lag. Alpaca's own backfill floor stays at 2016.

**Tiingo's terms allow internal use only.** Prices, dividend amounts and split
factors stay in private storage. Never put them in Git, test fixtures, issues,
pull requests or CI logs. Tests use synthetic rows, and the commands below print
counts and dates only.

## Backfill

```sh
mise exec -- go run ./cmd/mantik bars-backfill --source tiingo \
  --database-url "$MANTIK_BACKFILL_DATABASE_URL" \
  --token-file ~/.config/mantik/tiingo-token \
  --assets /path/to/backfill-assets.json \
  --start 2006-12-29 --end 2026-12-04
```

- `--token-file` is a current-user regular file with no group or other
  permissions, holding one token. The token is read only after the job is
  validated and is sent only in the `Authorization` header, never in a URL,
  receipt, error or log.
- `--assets` takes the same reviewed `symbol`/`asset_id` bindings as the Alpaca
  backfill, so Tiingo rows and Alpaca bars share asset IDs.
- `--start` may be as early as 1993-01-01, the year of SPY's first row
  (1993-01-29). `--end` is exclusive and may not be later than the current New
  York date. `--journal`, `--credentials-file` and `--actions-access-ref` are
  refused with `--source tiingo`.

Each asset's whole range is one GET to
`/tiingo/daily/<ticker>/prices?startDate=…&endDate=…&format=json&resampleFreq=daily`.
The free tier allows 50 requests an hour and 1,000 a day, so a six-asset
backfill uses six. Progress prints, per symbol, the row count, first and last
dates, single-source rows, dividend and split rows, inserted, corrected and
unchanged counts and the response SHA-256. A repeated run that receives the
same bytes writes nothing.

## Storage

Migration 0131 adds two append-only tables:

- `mantik_tiingo_daily_responses`: each response body byte for byte, with its
  SHA-256, ticker, request URL and receipt time.
- `mantik_tiingo_daily_rows`: one row per asset, session and revision, holding
  Tiingo's raw fields only: `open`, `high`, `low`, `close`, `volume`, `divCash`
  (the cash dividend going ex that day, 0 when none) and `splitFactor` (1 when
  none). Adjusted fields are not stored: they change when later actions happen.

Numbers are kept as exact decimal text; a value Tiingo sends with more than 12
decimal places is refused rather than rounded. A changed value for a date is
the next revision, and its response must be received later, so a read as of an
earlier clock keeps its answer. Triggers refuse updates and deletes.

**Single-source label.** No free second source has closes before 2011: DoltHub's
prices start on 2011-01-03. Every row dated before 2011-01-03 has
`single_source = true`, enforced by a check constraint. The owner accepted
Tiingo alone for 2006-12-29 to 2010-12-31, and on 2026-12-05 approved the
[hypothesis 5 and 6 data work](../plans/k-candidates-h4-h6.md), Tiingo
backfills of the sector ETFs from 1998 and of SPY from 1993, whose rows before
2011 carry the same label.

## Publication rule `tiingo-eod-daily-2015-ny-v1`

Accepted by the owner on 2026-12-05.

1. The bar for session D counts as available at 20:15 America/New_York on D,
   half days included. This is after Tiingo's documented 20:00 end of
   corrections and equals `alpaca-sip-daily-2015-ny-v1`, so the clock does not
   change where the sources meet.
2. First retained revision only. An earlier receipt stays; a receipt before
   16:00 New York on D, or a correction, is refused. Stored rows and receipt
   times do not change.
3. Raw fields only.
4. A dividend or split counts as known at 09:30 New York on its ex-date, or at
   its receipt if that is earlier.
5. Tiingo gives no pay dates. Every cash dividend is paid by
   `ex-date-median-pay-lag-v1`: its ex-date plus the asset's median ex-to-pay
   lag in exchange sessions, taken from the asset's retained Alpaca cash
   dividends that list both dates, read at the gate's `as_of`. An asset with no
   such record refuses the gate when it has a dividend in the calendar.
6. A session in the declared calendar without a row fails coverage.

This is an assumption about when a close was public, not proof of when the
vendor first held the value.

## Gates on Tiingo bars

A [walk-forward gate](portfolio-gates-and-risk.md#walk-forward-from-retained-backfill-bars)
whose `publication_rule` is `tiingo-eod-daily-2015-ny-v1` reads Tiingo rows
from the bars database instead of Alpaca bars, and takes its actions from the
same rows (`backtest.TiingoGateActions`). `--actions-journal` is still
required: its Alpaca pages supply the pay lag. Tiingo bars carry no VWAP or
trade count; both are 0.

- **Action coverage.** A session is covered when the asset has a Tiingo row for
  it. The review is recorded with `rule: tiingo-eod-daily-2015-ny-v1` and
  `source: tiingo-eod-daily`. Every dividend is listed under
  `assumed_pay_date`, with the lag under `pay_lag`. A dividend without lag
  records is refused as `dividend_without_pay_lag_records`. A split is applied
  as From 1, To `splitFactor`, exactly as Tiingo states it (EFA's 2005 split
  reads 3.000003).
- **Evidence.** The walk-forward output names `bar_source`
  (`tiingo-eod-daily` or `alpaca-sip-daily`), `action_source`
  (`tiingo-eod-daily` or `alpaca-corporate-actions`) and `pay_date_rule`. For
  Tiingo bars, `single_source` counts the calendar's bars before 2011-01-03,
  with their first and last dates.
- **Data digest.** For Tiingo bars the hashed record also names the source, so
  a Tiingo run and an Alpaca run over equal values have different digests. A
  gate on the Alpaca rule hashes exactly what it did before #160; a test pins
  one such digest and declaration computed on the code before this change.

The engine is unchanged, so its version is not bumped.

## Coverage and cross-check

```sh
mise exec -- go run ./cmd/mantik bars-coverage \
  --database-url "$MANTIK_BACKFILL_DATABASE_URL" \
  --assets /path/to/backfill-assets.json \
  --calendar /path/to/calendar.json \
  --as-of 2026-12-05T05:00:00Z \
  --actions-journal /path/to/alpaca-journal \
  --dolthub-dir /private/dolthub \
  --report /private/coverage-report.json
```

`--calendar` is a JSON array of declared session dates, such as Alpaca's market
calendar. The command runs no strategy, gate or backtest and computes no
return. It reports, per asset and source:

- **Tiingo:** rows in the calendar's range, first and last dates, missing
  sessions, rows off the calendar, single-source rows, corrections, dividend
  and split rows, and the action review above (complete or not, pay lag,
  assumed pay dates).
- **DoltHub,** from 2011-01-03: keyless GETs to the public SQL API of
  `post-no-preference/stocks`, one per 20 weekdays for all the symbols' closes, listing the dates (a date
  range scans every symbol and runs into the API's query deadline; listing
  every weekday also finds DoltHub rows on days the market was closed) and one per symbol for
  dividends. A failed query is tried three times. Each response is kept in `--dolthub-dir` (mode 0700)
  with a receipt, and a retained response is reused instead of fetched again.
- **Alpaca,** from the first calendar session in 2016: raw closes from the
  retained bars in the same database, and cash dividends as the Alpaca gate
  reads them from the journal.

The declared tolerance is `tiingo-cross-check-v1`. Raw closes agree when they
differ by at most $0.01. Cash dividends agree when they share an ex-date and
their amounts differ by at most $0.0005; a zero-amount record is not a
dividend. Each disagreement is counted and retained with both values: a close
over tolerance, a session missing on either side, a second-source close on a
date off the calendar, an amount over tolerance, and a dividend only one source
lists.

The full report, with every disagreement, is written to `--report`, which must
not exist and is created mode 0600. Standard output carries the same counts
with every value removed.
