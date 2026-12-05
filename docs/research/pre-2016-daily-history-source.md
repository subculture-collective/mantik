# Pre-2016 daily history source (K4, #159)

**Status: draft, observed 2026-12-04 (New York). Not decided.** The
recommendation below rests on a reading of Tiingo's terms that the owner has
not yet confirmed, and Tiingo's data was not compared with any other source.
No return, trend, moving average or strategy statistic was computed, and no
gate or backtest was run.

## Recommendation

**Record that no free source evaluated here is usable, and run hypothesis 3
(#164) on 2016-onward history**, as its
[registered design](../plans/k-h3-multi-asset-trend.md) already provides. This
becomes the decision once the owner reads Tiingo's Terms of Use and confirms
the storage clause quoted below.

- **Tiingo** appears to have the history, but its free plan forbids keeping the
  data. Mantik's backfill retains response pages and appends bars to a store.
- **DoltHub** `post-no-preference/stocks` may be kept, but its prices start on
  2011-01-03, after hypothesis 3's 2008-01-02 test start. It also has rows on
  market holidays, missing sessions, no dividend pay dates and no stated origin.
- **Stooq**, **Alpha Vantage** and **Yahoo** are ruled out by access or terms.

The cost is test power. The registered design estimates that a true appraisal
ratio of 0.5 passes about 37% of the time on 2008–2026 and 18% on 2016–2026.

## Comparison

| | Tiingo end-of-day, free "Starter" | DoltHub `post-no-preference/stocks` | Stooq | Alpha Vantage, free key | Yahoo Finance |
| --- | --- | --- | --- | --- | --- |
| Access | Free token | Public SQL API, no key | CSV URL now returns a browser-verification page | Free key | No key |
| Closes | Raw `close` and adjusted `adjClose` (documented; not checked) | Raw (checked against samples) | Not observed | `TIME_SERIES_DAILY` raw; adjusted endpoint is premium | Not fetched |
| Splits and dividends | `splitFactor` and `divCash` on the ex-date in price rows; the separate endpoints, which carry pay dates, answered 403 | Ex-date and amount only; splits table starts 2014-03-28 | Not observed | Not checked | Not fetched |
| Price start for the seven ETFs | All seven answered a request for January 2007; first dates not recorded | 2011-01-03 for all seven | Not observed | Free output is the latest 100 bars | Not fetched |
| Licence for private research | Internal and personal use; **free plan may not store the data** | CC BY-SA 4.0 declared in the database | Redistribution needs consent (search excerpt); terms page returned no text | Terms PDF not readable | Terms forbid automated collection without permission |
| Rate limits | 50 requests/hour, 1,000/day, 500 symbols/month, 1 GB/month | None published that I found; wide queries time out | Unpublished daily limit (secondary report) | 25 requests/day | Not checked |
| Verdict | Not usable unless the terms reading is wrong | Not usable for the 2008 design | Not usable | Not usable | Not usable |

The seven ETFs are SPY, XLK, IEF, GLD, EFA, VNQ and DBC. Hypothesis 3 needs
SPY, EFA, IEF, VNQ and DBC. Its widest neighbour looks back 252 sessions from
2008-01-02, so a backfill would have to start in 2006.

## Tiingo

### Terms

A web search returned this text from
[Tiingo's Terms of Use](https://app.tiingo.com/tos/), shown as last updated
2026-10-06. I did not load the page itself: another terms URL on that host
answered 403, so I did not fetch more from it.

> If you use a Starter Plan or any free or paid trial plan (each, a "Trial
> Plan"), you may not write, save, archive, back up, or otherwise retain Tiingo
> Data in any persistent or durable storage.

The same excerpts say that processing must be transient, that the limit also
covers "Derived Products" made by transforming or analysing the data, that a
paid plan permits storage only while it is active and requires deletion after
it ends or is downgraded, and that no exception is offered to Starter or Power
accounts. The [pricing page](https://www.tiingo.com/about/pricing), read
directly, says: "Internal use means you may only use the data for your own
personal use and you may not display or share the data with another person or
organization."

If that is right, the free plan cannot feed K5 or K9, and a paid plan is
outside the "free tier first, no paid feed" scope.

### Documented interface

From the [end-of-day documentation](https://www.tiingo.com/documentation/end-of-day):

- Metadata: `GET https://api.tiingo.com/tiingo/daily/<ticker>` returns
  `startDate` and `endDate`.
- Prices: `GET .../daily/<ticker>/prices?startDate=…&endDate=…` (JSON or CSV).
- Fields: raw `open`, `high`, `low`, `close`, `volume`; adjusted `adj*`
  versions; `divCash` (on the ex-date) and `splitFactor`. Adjustment follows
  the CRSP method and includes splits and dividends.
- Publication: most US prices at 17:30 New York, with exchange corrections
  until 20:00.
- Token: `Authorization: Token <token>` header.

The [dividend](https://www.tiingo.com/documentation/corporate-actions/dividends)
and [split](https://www.tiingo.com/documentation/corporate-actions/splits)
pages describe separate endpoints with record, payment and declaration dates.
The pages disagree about who gets them.

### What was checked with the owner's token

Nine requests. Response bodies were held in a shell variable and discarded;
only the status and whether a body was empty were printed.

- The price endpoint answered 200 with a non-empty body for 2007-01-03 to
  2007-01-05 for each of the seven ETFs.
- `corporate-actions/spy/distributions` and `corporate-actions/xlk/splits`
  answered 403.

Still unchecked: first dates, raw and adjusted values, `divCash` and
`splitFactor` records, agreement with Alpaca bars and actions, and corrections.
These checks would put values or comparisons derived from them into logs and
this repository, which the quoted terms do not allow on the free plan.

## DoltHub `post-no-preference/stocks`

Queried through
`https://www.dolthub.com/api/v1alpha1/post-no-preference/stocks/master?q=<SQL>`.
Tables are `ohlcv` (date, symbol, open, high, low, close, volume), `dividend`
(symbol, ex-date, amount), `split` (symbol, ex-date, factors) and `symbol`.

The `dolt_docs` table holds a CC BY-SA 4.0 licence and an agent guide. I found
no statement of where the data comes from; the repository page and DoltHub's
terms page returned no readable text. A licence declared by an uploader does
not show that the uploader held the rights.

### Coverage

| ETF | First price | First dividend record |
| --- | --- | --- |
| SPY | 2011-01-03 | 1993-03-19 |
| XLK | 2011-01-03 | 1999-12-17 |
| IEF | 2011-01-03 | 2002-09-03 |
| GLD | 2011-01-03 | none (the fund has paid none) |
| EFA | 2011-01-03 | 2001-10-02 |
| VNQ | 2011-01-03 | 2004-12-22 |
| DBC | 2011-01-03 | 2006-12-18 |

On every weekday from 2011-01-03 to 2015-12-31, I asked which of the seven had
a row, without reading prices:

- **Rows on eight days the market was closed:** 2011-04-22, 2012-10-30,
  2013-01-21, 2013-02-18, 2013-03-29, 2013-07-04, 2014-09-01 and 2014-11-27.
  I read three of them (2011-04-22, 2013-07-04, 2014-11-27) for SPY, IEF and
  DBC: each repeats the previous session's close and volume. The holiday list
  is the standard NYSE one, not a retained calendar.
- **SPY has no row on 2011-10-18 or 2015-06-30**, while the other six do.

The newest rows were not same-day: at 20:01 New York on 2026-12-04, all seven
had 2026-12-03 and none had 2026-12-04.

### Against retained Alpaca bars

Retained Alpaca SIP daily pages cover SPY and the nine original sector ETFs
(XLB, XLE, XLF, XLI, XLK, XLP, XLU, XLV, XLY), 2016-01-04 to 2026-11-30. They
were read from the private journals under
`~/.local/state/mantik-j3-20261201/` and `~/.local/state/mantik-j3b-20261202/`.
**No Alpaca bars are retained for IEF, GLD, EFA, VNQ or DBC**, so those five
were not cross-checked.

Closes for all ten, in five fixed windows of ten sessions or so:

| Window | Symbol-days | Equal | Within $0.01 | Within $0.05 | Over $0.05 |
| --- | --- | --- | --- | --- | --- |
| 2016-01-04 to 01-15 | 100 | 96 | 1 | 3 | 0 |
| 2016-09-12 to 09-23 | 100 | 74 | 9 | 14 | 3 |
| 2020-03-09 to 03-20 | 100 | 61 | 1 | 8 | 30 |
| 2025-12-01 to 12-12 | 100 | 100 | 0 | 0 | 0 |
| 2026-11-16 to 11-30 | 100 | 100 | 0 | 0 | 0 |
| All | 500 | 431 | 11 | 25 | 33 |

The largest gap is $7.13, SPY on 2020-03-12. See
[the open question about closes](#open-question-alpaca-daily-closes).

### Actions against retained Alpaca pages

Only two Alpaca action windows are retained: 2016-09-05 to 09-30 and
2025-11-20 to 12-15.

- **Splits:** all five 2-for-1 splits of 2025-12-05 (XLB, XLE, XLK, XLU, XLY)
  match in date and ratio.
- **Dividends:** ex-dates match for all eleven distinct symbol and ex-date
  pairs of September 2016. XLB's amount is equal. XLE, XLK, XLP and XLY are cut
  to five decimals. SPY, XLF (09-16), XLI, XLU and XLV are rounded to three, an
  error of up to $0.0005 a share.
- **XLF 2016-09-19** is 4.44356 in DoltHub and 0.139146 in Alpaca. The likely
  reason is that DoltHub records the XLRE share distribution as cash; these
  records do not prove it.

### Why not use it from 2011

A 2011 start would add about five years, but it needs all of these first:

1. An owner amendment to hypothesis 3's test window, which allows 2008 or 2016.
2. Dividend pay dates. Mantik refuses a cash dividend without one
   (`dividend_without_pay_date`). The existing
   [SPDR workbook parser](../../internal/issuerdoc/workbook.go) covers only the
   State Street funds.
3. An explicit exclusion of the holiday rows and a second source for the
   missing sessions.
4. Acceptance of data of unstated origin, with no second pre-2016 source to
   check it against.

## Other sources

- **Stooq:** `https://stooq.com/q/d/l/?s=spy.us&d1=20160908&d2=20160930&i=d`
  answered 200 with a JavaScript proof-of-work page instead of CSV. I did not
  script around it. The terms and bulk-download pages returned empty bodies to
  the fetch tool.
- **Alpha Vantage:** its
  [documentation](https://www.alphavantage.co/documentation/) says full daily
  history needs a premium key; a free key gets the latest 100 bars and 25
  requests a day.
- **Yahoo Finance:** its
  [Terms of Service](https://legal.yahoo.com/us/en/yahoo/terms/otos/index.html)
  forbid collecting data by automated means without prior permission. No data
  was fetched.
- **Other free tiers** (Marketstack, Massive, EODHD, Twelve Data, FMP):
  secondary search summaries suggest short or restricted free history. They
  were not evaluated from primary pages.

## Proposed publication rule

No pre-2016 source is adopted, so no rule should be added to code now. If one
is adopted later (for example Tiingo with written permission to retain), I
propose a rule named for that source, such as `tiingo-eod-daily-2015-ny-v1`:

1. The bar for session D counts as available at **20:15 America/New_York on
   D**, half days included. This is after Tiingo's documented 20:00 end of
   corrections and equals `alpaca-sip-daily-2015-ny-v1`, so the clock does not
   change at 2016.
2. As for the Alpaca rule: first retained revision only; an earlier receipt
   stays; a receipt before 16:00 New York on D, or a later correction, is
   refused. Stored bars and receipt times do not change.
3. An action counts as known at 09:30 New York on its ex-date, as under
   `alpaca-action-ex-date-open-v1`. Pay dates must come from a source; assuming
   one needs a separate owner decision.
4. A bar dated outside the declared exchange calendar fails coverage.

This is an assumption about when a close was public, not proof of when the
vendor first held today's value. For DoltHub it would not describe the
database's own timing, which was later than 20:01 on the one day observed.

## Found along the way

These affect the 2016-onward run too and are not fixed here.

### Open question: Alpaca daily closes

On sampled dates the retained Alpaca close differs from DoltHub's, mostly in
March 2020. On 2020-03-12, 2020-03-18 and 2016-09-16 I compared whole bars for
SPY and XLE: highs and lows are equal, opens are equal except XLE by $0.01 on
2020-03-12, volumes differ by up to about 10%, and the closes differ in five of
the six bars. Alpaca may not be reporting the official closing price. A
[third-party report](https://github.com/josejuarez96/tradepartner/issues/3077),
seen as a search summary, describes the same gap on SPY 2020-03-12. The cause
is not established. It should be checked against an official or licensed source
before #164 relies on these closes.

### Alpaca dividends without pay dates

In the retained September 2016 page, 10 of the 12 cash dividend records have no
`payable_date`; only two XLF records do. The gate refuses such a record when
its ex-date is inside the calendar. A 2016-onward gate could therefore be
refused until pay dates are sourced. Only this page and the December 2025 split
page were examined. This belongs with #162.

## Decisions for the owner

1. Read sections on storage in
   [Tiingo's terms](https://app.tiingo.com/tos/). If they match the quotation,
   accept "no usable free source" (recommended). If they allow retention, the
   Tiingo data checks above can run and this recommendation must be revisited.
2. Alternatively, ask Tiingo for written permission to retain free-plan data.
   The excerpts suggest it will be refused.
3. Alternatively, amend hypothesis 3 to start from DoltHub in 2011, with the
   four conditions above. This is not recommended.

## What was read and kept

- Price samples shown during this work: DoltHub rows for the seven ETFs and
  the sector funds on selected dates, and retained Alpaca bars for SPY and
  sectors on the comparison dates. This includes a few price levels for the
  five hypothesis 3 assets, after its design was frozen. They were used only to
  compare sources.
- DoltHub and Stooq downloads went to a temporary directory outside the
  repository. No Tiingo response was written to disk.
- Retained Alpaca files were only read. The stopped bars database was not
  started, and no Alpaca request was made.

## Sources

- [Tiingo end-of-day documentation](https://www.tiingo.com/documentation/end-of-day),
  [pricing](https://www.tiingo.com/about/pricing),
  [API overview](https://www.tiingo.com/documentation/general/overview),
  [dividends](https://www.tiingo.com/documentation/corporate-actions/dividends),
  [splits](https://www.tiingo.com/documentation/corporate-actions/splits),
  [Terms of Use](https://app.tiingo.com/tos/) (search excerpts only)
- [DoltHub database](https://www.dolthub.com/repositories/post-no-preference/stocks)
- [Alpha Vantage documentation](https://www.alphavantage.co/documentation/) and
  [premium page](https://www.alphavantage.co/premium/)
- [Yahoo Terms of Service](https://legal.yahoo.com/us/en/yahoo/terms/otos/index.html)
- [Stooq terms](https://stooq.com/terms.html) (search excerpt only)
