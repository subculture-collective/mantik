# Pre-2016 daily history source (K4, #159)

**Status: decided. Use Tiingo's free tier as the one pre-2016 source for #160.
On 2026-12-05 the owner widened this: Tiingo is the gate's source for the whole
window from 2006, and the publication rule below was accepted (owner decisions
15–17 in [the evaluation plan](../plans/decision-engine-evaluation.md)). The
implementation is described in [Tiingo end-of-day history](../reference/tiingo-daily.md).** Observed
2026-12-04 (New York). No return, trend, moving average or strategy statistic
was computed, and no gate or backtest was run.

## Decision

Use Tiingo end-of-day prices on the free "Starter" plan.

- **Licence:** the owner read Tiingo's terms on 2026-12-05 UTC and decided that
  storing free-tier data for private research is allowed. An earlier draft of
  this note recommended "no usable free source" because search excerpts
  suggested otherwise. That objection is dropped.
- **History:** first rows run from 1993 (SPY) to 2006 (DBC). All five of
  hypothesis 3's assets start early enough for its 2008-01-02 test start. Its
  widest neighbour looks back 252 sessions, to 2006-12-29.
- **Quality:** the rows pass the calendar and range checks below. On a
  500 symbol-day sample from 2016 on, Tiingo is within $0.01 of DoltHub
  everywhere, including where both differ from Alpaca.

Hypothesis 3 (#164) therefore waits for #160 and tests from 2008-01-02, as its
[registered design](../plans/k-h3-multi-asset-trend.md) provides.

### What #160 must handle

1. **No free second source for closes before 2011.** DoltHub prices start on
   2011-01-03, and #160 requires agreement with a second source. I recommend
   that the owner accept Tiingo alone for 2006-12-29 to 2010-12-31 and that
   coverage report those bars as single-source. The other choice is a shorter
   test window, which would amend a frozen design.
2. **Pay dates.** Tiingo's price rows have none. See
   [the publication rule](#proposed-publication-rule). The nine sector ETFs
   have almost no retained Alpaca records with a pay date (two XLF records in
   September 2016), so the assumed-date rule would refuse most of them until
   their Alpaca actions are backfilled.
3. **A source change at 2016.** Alpaca closes differ from Tiingo's on part of
   2016–2022 ([below](#closes-against-alpaca-from-2016)). Settle #181 before
   #164 scores a series that joins the two.
4. **Split factors are not exact ratios.** EFA's 2005-06-09 split reads
   3.000003.
5. **A spin-off appears as cash.** See XLF 2016-09-19 under
   [actions](#actions-against-alpaca-from-2016).
6. **Action coverage needs its own definition.** K1's rule is built on Alpaca
   action pages. Tiingo actions arrive only as `divCash` and `splitFactor` in
   price rows; the dedicated endpoints are not on the free plan.
7. **Nine unexplained dividend amounts** before 2007
   ([below](#before-2016-against-dolthub)). None is one of hypothesis 3's five
   assets in 2006–2015.
8. **Keep Tiingo values out of this public repository.** The pricing page limits
   the data to internal use with no display or sharing. This note gives counts,
   dates and differences, not Tiingo price levels or dividend amounts. Tests
   should use synthetic rows.

## Comparison

| | Tiingo end-of-day, free "Starter" | DoltHub `post-no-preference/stocks` | Stooq | Alpha Vantage, free key | Yahoo Finance |
| --- | --- | --- | --- | --- | --- |
| Access | Free token | Public SQL API, no key | CSV URL now returns a browser-verification page | Free key | No key |
| Closes | Raw `close` and adjusted `adjClose` | Raw (checked against samples) | Not observed | `TIME_SERIES_DAILY` raw; adjusted endpoint is premium | Not fetched |
| Splits and dividends | `splitFactor` and `divCash` on the ex-date in price rows; the separate endpoints, which carry pay dates, answered 403 | Ex-date and amount only; splits table starts 2014-03-28 | Not observed | Not checked | Not fetched |
| Price start for the seven ETFs | 1993 (SPY) to 2006 (DBC) | 2011-01-03 for all seven | Not observed | Free output is the latest 100 bars | Not fetched |
| Licence for private research | Internal and personal use; storage allowed (owner decision above) | CC BY-SA 4.0 declared in the database | Redistribution needs consent (search excerpt); terms page returned no text | Terms PDF not readable | Terms forbid automated collection without permission |
| Rate limits | 50 requests/hour, 1,000/day, 500 symbols/month, 1 GB/month | None published that I found; wide queries time out | Unpublished daily limit (secondary report) | 25 requests/day | Not checked |
| Verdict | **Chosen** | Second source for samples only | Not usable | Not usable | Not usable |

## Tiingo

### Interface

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

The [pricing page](https://www.tiingo.com/about/pricing) says: "Internal use
means you may only use the data for your own personal use and you may not
display or share the data with another person or organization."

### Requests

Nine requests in the first pass kept only status codes: prices answered for
January 2007, and `corporate-actions/spy/distributions` and
`corporate-actions/xlk/splits` answered 403. After the owner's decision, 30
more requests all answered 200: metadata for 15 ETFs, full histories to
2026-12-04 for the seven below, and histories from 2016 for the other eight
sector ETFs. The responses (16.8 MB) are kept privately in
`~/.local/state/mantik-k4-tiingo-20261205/`, not in Git.

### First dates

| ETF | First price row | Sessions before 2008-01-02 | First dividend row |
| --- | --- | --- | --- |
| SPY | 1993-01-29 | 3,759 | 1993-03-19 |
| XLK | 1998-12-22 | 2,269 | 1999-12-17 |
| EFA | 2001-08-17 | 1,600 | 2001-10-02 |
| IEF | 2002-07-26 | 1,368 | 2002-09-03 |
| VNQ | 2004-09-29 | 820 | 2004-12-22 |
| GLD | 2004-11-18 | 784 | none (the fund has paid none) |
| DBC | 2006-02-03 | 480 | 2006-12-18 |

Metadata gives 1998-12-22 for XLB, XLE, XLF, XLI, XLP, XLU, XLV and XLY too.

### Row checks

- SPY's 8,521 rows, 1993-01-29 to 2026-12-04, match a rule-based NYSE calendar
  exactly (regular holidays and the unscheduled closures). From 2016 they match
  the retained Alpaca calendar (2,746 sessions to 2026-12-03). The rule-based
  calendar is mine, not a retained exchange calendar.
- The other six ETFs have a row on every SPY session since their first, and no
  others.
- No duplicate dates, non-positive prices, opens or closes outside the day's
  range, or rows repeating the previous one. One row has zero volume: EFA
  2001-08-20.
- The only split before 2016 among the seven is EFA's on 2005-06-09.

## Closes against Alpaca, from 2016

Alpaca SIP daily pages for SPY, EFA, IEF, VNQ, DBC and GLD come from the #162
backfill journal (to 2026-12-03). XLK and the other sector ETFs come from the
journals under `~/.local/state/mantik-j3b-20261202/` (to 2026-11-30). The two
retained SPY copies have the same close on all 2,743 shared sessions. Every
session on one side has a row on the other.

| ETF | Sessions | Equal | Differ by up to $0.01 | Over $0.01, up to $0.05 | Over $0.05 | Largest gap |
| --- | --- | --- | --- | --- | --- | --- |
| SPY | 2,746 | 1,484 | 318 | 535 | 409 | $7.13, 2020-03-12 |
| EFA | 2,746 | 2,503 | 112 | 126 | 5 | $0.96, 2020-03-16 |
| IEF | 2,746 | 2,720 | 12 | 14 | 0 | at most $0.05 |
| VNQ | 2,746 | 2,518 | 80 | 122 | 26 | $6.51, 2020-03-16 |
| DBC | 2,746 | 2,730 | 12 | 4 | 0 | at most $0.05 |
| GLD | 2,746 | 2,510 | 74 | 135 | 27 | $4.08, 2020-03-16 |
| XLK | 2,743 | 2,599 | 47 | 72 | 25 | $2.13, 2020-03-18 |
| Seven | 19,219 | 17,064 | 655 | 1,008 | 492 | |

The 492 gaps over $0.05 by year: 17 in 2016, 46 in 2017, 104 in 2018, 97 in
2019, 173 in 2020, 50 in 2021, 5 in 2022, none in 2023–2026. Outside March
2020 the largest is $0.58 (SPY 2020-06-30). Adding the other eight sector ETFs
gives fifteen funds and 41,163 symbol-days: 37,347 equal, 1,312 up to $0.01,
1,853 over $0.01 and up to $0.05, and 651 over $0.05.

### The same sample, three sources

SPY and the nine sector ETFs on the five windows first compared with DoltHub,
500 symbol-days:

| Pair | Equal | Differ by up to $0.01 | Over $0.01, up to $0.05 | Over $0.05 |
| --- | --- | --- | --- | --- |
| Alpaca and DoltHub | 431 | 11 | 25 | 33 |
| Alpaca and Tiingo | 418 | 24 | 25 | 33 |
| Tiingo and DoltHub | 480 | 20 | 0 | 0 |

| Window | Alpaca–Tiingo over $0.05 | Tiingo–DoltHub equal |
| --- | --- | --- |
| 2016-01-04 to 01-15 | 0 | 90 of 100 |
| 2016-09-12 to 09-23 | 3 | 90 of 100 |
| 2020-03-09 to 03-20 | 30 | 100 of 100 |
| 2025-12-01 to 12-12 | 0 | 100 of 100 |
| 2026-11-16 to 11-30 | 0 | 100 of 100 |

### March 2020 (#181)

- **Tiingo agrees with DoltHub, not Alpaca.** On all 33 symbol-days where
  Alpaca and DoltHub differ by more than $0.05, 30 of them in March 2020,
  Tiingo equals DoltHub exactly. That includes SPY 2020-03-12 ($7.13).
- Over all of March 2020 (22 sessions, SPY and nine sectors plus EFA, IEF, VNQ,
  DBC and GLD, 330 symbol-days), Alpaca and Tiingo are equal on 235, differ by
  up to $0.01 on 10, by $0.01–0.05 on 27 and by more on 58. SPY differs by more
  than $0.05 on 17 of the 22 sessions.
- The gap is mainly in the close. On the 651 symbol-days from 2016 with a close
  gap over $0.05, Alpaca and Tiingo have the same open on 572, high on 555 and
  low on 562. Alpaca's close lies inside Tiingo's low–high range on all 651,
  and Tiingo's volume is no higher than Alpaca's on 645.

Two sources against one does not show which close is official. Tiingo and
DoltHub may share an upstream: they are not identical (20 sample days differ by
up to $0.01), but I have not shown that they are independent. No exchange or
licensed close was consulted, and the cause is not established. #181 stays
open.

## Actions against Alpaca, from 2016

For SPY, EFA, IEF, VNQ, DBC and GLD, the #162 backfill retained 242 Alpaca cash
dividends. Tiingo has a `divCash` on 245 ex-dates from 2016-01-01 to
2026-12-03. Of 241 shared ex-dates, 234 amounts are equal, 6 differ by at most
$0.000005 and 1 by at most $0.0005. Neither source has a split for these six.

| ETF | Alpaca records | Tiingo ex-dates | Shared |
| --- | --- | --- | --- |
| SPY | 41 | 43 | 41 |
| EFA | 22 | 22 | 22 |
| IEF | 129 | 131 | 129 |
| VNQ | 43 | 43 | 43 |
| DBC | 7 | 6 | 6 |
| GLD | 0 | 0 | 0 |

The suspected Alpaca defects, with DoltHub as a third look:

| Case | Alpaca | Tiingo | DoltHub |
| --- | --- | --- | --- |
| SPY, March 2016 | no record | one dividend, ex 2016-03-18 | same ex-date |
| SPY, June 2018 | no record | one dividend, ex 2018-06-15 | same ex-date |
| IEF, August 2016 | no record | one dividend, ex 2016-08-01 | same ex-date |
| DBC, December 2018 | two records of one amount, ex 12-24 and 12-26 | only 12-24; nothing on 12-26 | only 12-24 |

So Alpaca appears to omit three dividends and to list one DBC dividend twice.
These affect a 2016-onward gate whatever #160 does, and should be resolved
before #164. I did not run the gate's action review over 2018, so I do not know
whether it would count the DBC dividend twice.

The fourth Tiingo-only ex-date, IEF 2026-12-01, is probably not a defect:
Alpaca pages are queried by process date, IEF's recent records are processed
three days or more after the ex-date, and the retained pages end on
2026-12-03.

For XLK and the other sectors only two Alpaca action windows are retained, so
the rest of 2016–2026 was not compared:

- **2016-09-05 to 09-30:** all eleven symbol and ex-date pairs match, ten with
  equal amounts, XLK included. The exception is XLF 2016-09-19, where Tiingo's
  cash is far larger than Alpaca's 0.139146 and close to DoltHub's 4.44356. The
  likely reason is that both record the XLRE share distribution as cash; these
  records do not prove it. Alpaca also lists XLF 2016-09-16 twice, once with a
  pay date; Tiingo has it once.
- **2025-11-20 to 12-15:** all five 2-for-1 splits of 2025-12-05 (XLB, XLE,
  XLK, XLU, XLY) match in date and ratio.

## Before 2016, against DoltHub

This is the period #160 would load.

- **Closes, 2011–2015:** five weeks, one in each year (starting 2011-08-08,
  2012-06-11, 2013-06-17, 2014-10-13 and 2015-08-24), seven ETFs, 175
  symbol-days: 167 equal, 3 differ by up to $0.01, 3 by $0.01–0.05 and 2 by
  more (SPY 2015-08-26, $0.22, and 08-27, $0.11).
- **Dividend ex-dates:** all 368 Tiingo ex-dates before 2016 for the seven are
  in DoltHub. DoltHub has five more: three zero-amount SPY rows (1994-09-19,
  2000-09-14, 2000-12-27) and EFA and IEF on 2003-12-16.
- **Dividend amounts:** 354 agree within $0.0005. Five EFA amounts from
  2001–2004 are three times DoltHub's, which fits Tiingo giving the amount per
  share as paid before the 2005 split and DoltHub adjusting for it. Nine are
  unexplained: SPY 1993-12-17, 1995-12-15 and 1996-12-20; IEF 2003-07-01,
  08-01, 09-02, 10-01 and 12-01; XLK 2006-09-15.
- **Hypothesis 3's assets, 2006–2015:** for SPY, EFA, IEF, VNQ and DBC all 221
  ex-dates match and all amounts agree within $0.0005.
- **Splits:** DoltHub lists none for the seven before 2016 and its table starts
  in 2014, so EFA's 2005 split has no second record.

## Proposed publication rule

`tiingo-eod-daily-2015-ny-v1`, to be reviewed with #160:

1. The bar for session D counts as available at **20:15 America/New_York on
   D**, half days included. This is after Tiingo's documented 20:00 end of
   corrections and equals `alpaca-sip-daily-2015-ny-v1`, so the clock does not
   change at 2016.
2. As for the Alpaca rule: first retained revision only; an earlier receipt
   stays; a receipt before 16:00 New York on D, or a later correction, is
   refused. Stored bars and receipt times do not change.
3. Use raw fields only (`open`, `high`, `low`, `close`, `volume`, `divCash`,
   `splitFactor`). `adj*` values change when later actions happen.
4. A dividend or split counts as known at 09:30 New York on its ex-date, as
   under `alpaca-action-ex-date-open-v1`.
5. Tiingo gives no pay dates. The owner approved an assumed date on 2026-12-05
   (#182, `ex-date-median-pay-lag-v1`): ex-date plus the asset's median lag in
   exchange sessions, taken from retained records that list both dates and read
   at the gate's read clock. An asset with no such records refuses the gate.
6. A bar dated outside the declared exchange calendar, or a session in it
   without a bar, fails coverage.

This is an assumption about when a close was public, not proof of when the
vendor first held today's value. Later corrections were not studied.

## DoltHub `post-no-preference/stocks`

Queried through
`https://www.dolthub.com/api/v1alpha1/post-no-preference/stocks/master?q=<SQL>`.
Tables are `ohlcv` (date, symbol, open, high, low, close, volume), `dividend`
(symbol, ex-date, amount), `split` (symbol, ex-date, factors) and `symbol`.

The `dolt_docs` table holds a CC BY-SA 4.0 licence and an agent guide. I found
no statement of where the data comes from; the repository page and DoltHub's
terms page returned no readable text. A licence declared by an uploader does
not show that the uploader held the rights.

It is not usable as the primary source:

| ETF | First price | First dividend record |
| --- | --- | --- |
| SPY | 2011-01-03 | 1993-03-19 |
| XLK | 2011-01-03 | 1999-12-17 |
| IEF | 2011-01-03 | 2002-09-03 |
| GLD | 2011-01-03 | none |
| EFA | 2011-01-03 | 2001-10-02 |
| VNQ | 2011-01-03 | 2004-12-22 |
| DBC | 2011-01-03 | 2006-12-18 |

On every weekday from 2011-01-03 to 2015-12-31, I asked which of the seven had
a row, without reading prices:

- **Rows on eight days the market was closed:** 2011-04-22, 2012-10-30,
  2013-01-21, 2013-02-18, 2013-03-29, 2013-07-04, 2014-09-01 and 2014-11-27.
  I read three of them (2011-04-22, 2013-07-04, 2014-11-27) for SPY, IEF and
  DBC: each repeats the previous session's close and volume.
- **SPY has no row on 2011-10-18 or 2015-06-30**, while the other six do.

The newest rows were not same-day: at 20:01 New York on 2026-12-04, all seven
had 2026-12-03 and none had 2026-12-04.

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

## What was read and kept

- Retained Alpaca files were only read. The #162 bars database was not started
  (its journal holds the same pages), and no Alpaca request was made.
- Tiingo and DoltHub responses, the comparison scripts and their output are in
  the private directory above.
- Price levels shown during this work, to compare sources only and after
  hypothesis 3's design was frozen: DoltHub and retained Alpaca rows on the
  sample dates and largest gaps, for the five hypothesis 3 assets among others;
  Tiingo and DoltHub closes on the pre-2016 disagreements (SPY, August 2015);
  and the disputed dividend amounts.

## Sources

- [Tiingo end-of-day documentation](https://www.tiingo.com/documentation/end-of-day),
  [pricing](https://www.tiingo.com/about/pricing),
  [API overview](https://www.tiingo.com/documentation/general/overview),
  [dividends](https://www.tiingo.com/documentation/corporate-actions/dividends),
  [splits](https://www.tiingo.com/documentation/corporate-actions/splits),
  [Terms of Use](https://app.tiingo.com/tos/) (read by the owner)
- [DoltHub database](https://www.dolthub.com/repositories/post-no-preference/stocks)
- [Alpha Vantage documentation](https://www.alphavantage.co/documentation/) and
  [premium page](https://www.alphavantage.co/premium/)
- [Yahoo Terms of Service](https://legal.yahoo.com/us/en/yahoo/terms/otos/index.html)
- [Stooq terms](https://stooq.com/terms.html) (search excerpt only)
