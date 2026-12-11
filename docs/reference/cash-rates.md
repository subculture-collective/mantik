# Dated cash rates

Mantik retains a dated 3-month Treasury bill rate (#157). Walk-forward gates
build their cash reference from it, and the engine pays it on idle cash.
Before this, the cash reference was all zeros and idle cash earned nothing, so
"excess over cash" only meant a positive return.

## Source and terms

The series is `RIFSGFSM03_N.B` from the Federal Reserve Board's H.15 Selected
Interest Rates release: the 3-month Treasury bill secondary-market rate,
discount basis, in percent per year, at business-day frequency. The Board's
DDP-FRED crosswalk (updated 2026-07-06) maps it to FRED's `DTB3`, so it is the
series `DTB3` copies. Until #198 Mantik fetched it from FRED; see
[DTB3 before #198](#dtb3-before-198).

Terms, read on 2026-12-06 from <https://www.federalreserve.gov/disclaimer.htm>:
"Unless otherwise indicated, information on Board's website is in the public
domain and may be copied and distributed without permission. Please cite to
the Board as the source of the information." Cite it as *Board of Governors of
the Federal Reserve System, H.15 Selected Interest Rates, 3-month Treasury
bill secondary market rate, discount basis (RIFSGFSM03_N.B),
https://www.federalreserve.gov/releases/h15/*. On the H.15 release page read
the same day, footnotes mark the Treasury constant-maturity rows "Source: U.S.
Treasury"; the Treasury bill secondary-market rows carry no such note.

Mantik downloads the release's XML file, not a single series:

- The Board's Data Download Program (DDP) retired "Build Your Package", its
  only way to download one series, on 2026-11-12. Its preformatted packages
  and bookmarked URLs stop working on 2027-03-31, and its pages are removed on
  2027-07-01. None of the remaining H.15 packages holds the daily bill rate.
- The Board's DDP retirement FAQ
  (<https://www.federalreserve.gov/data/ddp-retirement-frequently-asked-questions.htm>,
  read 2026-12-06) says "XML files for each release will remain available on
  the landing page of the release" and "the XML files are overwritten as the
  release updates, so the XML always reflects the current/latest version of
  the release and all available data observations; archived versions from
  previous dates will not be available."
- The H.15 file is <https://www.federalreserve.gov/releases/h15/data/FRB_h15_xml.zip>.
  On 2026-12-06 it was 4,291,867 bytes, last modified 2026-12-04 21:15:29 GMT
  (16:15 New York). It holds `H15_data.xml` (70,949,593 bytes uncompressed,
  every H.15 series and observation) and four schema and code-list files.
  These facts come from the HTTP headers and the ZIP's directory; no
  observation was read.

The retained file is the whole release. Besides the bill rate it holds the
Treasury's constant maturities and the release's discontinued series. The
file retained on 2026-12-06 held 263 series. Its third-party series all end
in 2016: Moody's Aaa and Baa yields (`RIMLPAAAR_N`, `RIMLPBAAR_N`), swap
rates (`RIFLDIY*`) and eurodollar deposit rates (`RILSPDEPM*`). The Board's
public-domain statement may not cover them. The owner chose to keep the
whole file anyway (decision 26). Mantik parses only `RIFSGFSM03_N.B`.

No account or key is used. Requests send the generic User-Agent
`Go-http-client/1.1 mantik-research/0.1` and no name or contact address. One
backfill is a single GET of about 4.3 MB; do not loop it. No paid feed is
used.

Release timing, from <https://www.federalreserve.gov/releases/h15/> on
2026-12-06: "The release is posted daily Monday through Friday at 4:15pm. The
release is not posted on holidays or in the event that the Board is closed."
The release dated 2026-12-04 carried rates through 2026-12-03.

## Fetch and retention

```sh
mise exec -- go run ./cmd/mantik rates-backfill --database-url "$MANTIK_BACKFILL_DATABASE_URL"
```

`--series` defaults to `RIFSGFSM03_N.B`, the only Board series with a reviewed
rule. `--series DTB3` is refused: Mantik no longer fetches from FRED.

`rates-backfill` sends one GET and retains, in one transaction:

- the ZIP byte for byte, its SHA-256, the request URL and the receipt time
  (`mantik_cash_rate_responses`);
- one row for every dated rate of the series in the file, naming the response
  it was parsed from (`mantik_cash_rates`).

It retains the whole series rather than a date range. The file always holds
the whole history, and the store writes nothing for a body it already holds,
so with a range a second backfill of the same file would skip the dates the
first one left out.

The ZIP must hold one `H15_data.xml`, an SDMX compact message. The series must
appear once, with frequency `9` (business day), instrument `TB` (Treasury
bills, secondary market), maturity `M3` (3-month) and unit multiplier `1`, and
its dates must increase. Status `A` carries a rate. `ND` (no data) and `NA`
(not available) mark a date with no observation, such as a holiday, and are
skipped, as FRED's `.` was. Any other status, or a value that is not a plain
percent, refuses the whole file before a write. Other series in the file are
not parsed.

Migration 0133 admits the Board's dotted identifiers and response bodies up to
16 MiB; the release file is larger than the earlier 4 MiB limit.

Rows never change; triggers refuse updates and deletes, and the database checks
each body against its hash. Retaining the same body again writes nothing, so
the first receipt stays the proof. A changed value for a date becomes the next
revision and must be received later than the one it replaces, so a read as of
an earlier clock keeps its answer. `CashRatesAsOf(series, t)` returns, for each
date, the latest revision received by `t`. Retained data stays in the database,
never in Git.

## Availability rule

Rule `frb-h15-tb3-second-weekday-1700-ny-v1`: the rate dated D counts as known
at **17:00 America/New_York on the second weekday after D**.

It has the same clock and refusals as `fred-dtb3-second-weekday-1700-ny-v1`,
the rule for `DTB3`. That is deliberate: `DTB3` copies this series, so where
the Board's values equal the retained `DTB3` values, a gate's cash input is
unchanged and only its provenance moves from FRED to the Board.

Why this rule:

- H.15 is posted at 16:15 New York on business days and carries the previous
  business day's rates: the release dated 2026-12-04 carried rates through
  2026-12-03. So the rate for D normally appears at about 16:15 on the next
  business day.
- H.15 is not posted on holidays or when the Board is closed, and some Federal
  Reserve holidays are stock market trading days (Columbus Day, Veterans Day).
  Counting a second weekday covers one such closure after D without a holiday
  calendar.
- The cost is a stale rate: a reader sees a rate one to four days older than
  the newest posted one. T-bill rates move a few basis points a week, so the
  effect on returns is negligible.

Known limit: two Board closures in a row after D, such as a holiday next to
another closure, can make a rate count as known one weekday before it was
posted. The Board's H.15 notices record such pairs: no update on Thursday
2009-12-24 (closed that afternoon) and Friday 2009-12-25, and weather closures
on 2010-02-08 and 2010-02-09 and on 2012-10-29 and 2012-10-30. The FRED rule
had the same limit. Gate decisions read at 16:30 New York, so if the Board
posts at its usual 16:15 on the day it reopens, those reads do not see the
rate early; other reads between the rule clock and the posting do.

It is an owner-reviewable assumption, not a measured fact, in the same way as
the daily-bar rule. Reads apply it to first revisions retained as of the gate's
read clock:

- A receipt later than the rule clock takes the rule clock. A backfill fetched
  today proves nothing about the past, so this is what dates historical rates.
- An earlier receipt is already proof and stays.
- A receipt before 16:00 New York on the first weekday after D precedes any
  H.15 posting and is refused.
- A correction (revision 2 or later) is refused, because its publication time
  is unknown.

A read never sees a rate before its clock. `KnownAt(t)` returns the
newest-dated rate known at `t` and refuses when none is known, or when that
rate is more than 10 calendar days older than `t`, which would hide a gap in
the retained series.

## Accrual

Cash earns simple interest, ACT/360, at the money-market yield of the rate
known when the previous session decided (16:30 New York):

    return(session i) = y(known at decision of session i-1) / 100
                        × calendar days from session i-1 to session i / 360

The first session earns nothing. A Friday-to-Monday step earns three days.

The rate is quoted on a discount basis: a bill with discount rate d and 91 days
to maturity costs 1 − 91·d/360 and pays 1. Since #158 the rate is converted to
the bill's money-market yield before it accrues (`marketdata.MoneyMarketYield`):

    y = 360·d / (360 − 91·d)      (d and y as fractions)

For example, d = 5.00% gives y = 36000/7109 ≈ 5.0640%. Accruing the discount
rate itself, as engine v5 did, understated the bill's return by about 10–15
basis points a year at 4–5% rates, which slightly inflated a strategy's excess
over cash.

## The engine pays idle cash

There were two choices: pay idle cash the rate in the engine, or hold a T-bill
ETF such as BIL or SGOV as the flat asset. Mantik pays the rate in the engine
(engine version `daily-equity-receivables-v6`; v5 paid the unconverted
discount rate):

- A long-only book declared at gross 0.7 or 0.9 always holds 10–30% in cash.
  A flat asset cannot reach that residual, so it would still earn zero and the
  gate would still reward market exposure.
- With the engine paying the same accrual as the cash reference, a flat book
  has zero excess return, up to the engine's rounding at 12 decimal places. That is the baseline gate v3 (#158) needs
  for "total return in excess of a dated T-bill rate".
- A flat asset would change every strategy's targets, add trading costs and
  ETF fees, and need its own bars and actions in every gate.
- Programme hypothesis 3 (PR #171, approved by the owner) assumes idle cash
  earns the dated rate.

Before each session's open, positive settled cash (cash excluding unsettled
sale proceeds and the market value of any shorts) is credited with the accrual above, as settled cash. The day
records it as `cash_interest`, and the result and trial settings record
`cash_rate` as `<series>/<rule>`. Margin debits are not charged interest; that
needs its own policy. A run without rates earns nothing, exactly as v4 did.

Whether the Alpaca paper or live account pays interest on cash has not been
checked. If it pays less than the T-bill rate, the engine overstates idle-cash
returns by the difference. Check this before a forward window compares paper
results with backtests.

## Gates

A walk-forward input names its cash series, such as
`"cash_series": "RIFSGFSM03_N.B"`; `"DTB3"` still reads the retained FRED rows.
The command reads the retained rates as of `as_of`, applies the series' rule
to those dated from 31 days before the first session through the last, and
refuses if the series has no reviewed rule, a rate breaks the rule, or a
session has no known rate. The declaration's cash reference is
`dated-<series>-cash`, such as `dated-RIFSGFSM03_N.B-cash`, and the rates and
their clocks are part of `DataSHA256`. Every attempt's engine pays the same
rates. The output reports `cash_series`, `cash_rule`, `cash_rates` and
`cash_rule_clocks`.

Strategy definitions can read the same series with the expression op
[`cash_rate`](strategy-specs.md#cash-rate) (#205). When a candidate does, the
gate keeps enough of the series before the first session to serve its
longest window, and those rates join `DataSHA256` like the rest.

The synthetic accounting fixture in `scripts/gatecheck` keeps the zero-rate
scenario.

## Read API for gate v3

In `internal/marketdata`:

- `ReadCashRates(store, series, asOf)` reads a retained series and applies its
  rule, giving a `CashRates` view.
- `CashRates.KnownAt(t)` returns the rate a reader at `t` could use.
- `CashRates.Accrual(from, to, known)` is the cash return between two session
  dates at the rate known at `known`.
- `CashRates.SessionReturns(dates, engine.DecisionClock)` gives the per-session
  cash returns that the engine pays and the gate references.
- `CashRates.ExcessReturns(dates, returns, engine.DecisionClock)` subtracts
  them from daily total returns.

Gate v3 (`backtest-gate-v3`, see [Strategy gates](portfolio-gates-and-risk.md#backtest-gate-v3-pooled-alpha))
subtracts these session returns from both the strategy's and the declared
benchmark's daily total returns.

## DTB3 before #198

From #157 (PR #175) until #198, `rates-backfill` fetched FRED's `DTB3` with
the keyless graph CSV (`/graph/fredgraph.csv?id=DTB3&cosd=…&coed=…`), and
reads applied `fred-dtb3-second-weekday-1700-ny-v1`. Gate runs and engine
results from that time name `DTB3` as their cash series and
`DTB3/fred-dtb3-second-weekday-1700-ny-v1` as their `cash_rate`.

Mantik stopped fetching it because FRED's full terms
(<https://fred.stlouisfed.org/legal/>, read 2026-12-06) list "Store, cache,
or archive any portion of the FRED® Services or FRED® Content" among the uses
that need the St. Louis Fed's prior written consent. An earlier reading, dated
2026-12-04, relied on the series label "Public Domain: Citation requested",
which does not settle whether storing is allowed. On 2026-12-06 the owner
chose to take the rate from the Board instead (#198).

What stays:

- The rule, the retained `DTB3` responses and rows, and every read path, so
  earlier gate runs can be read and checked again. `rates-backfill` refuses
  `--series DTB3`.
- The programme registry named `DTB3` until hypothesis 8 was registered
  (version 5), when it switched to `RIFSGFSM03_N.B`. The Board's history was
  retained on 2026-12-06 and compared with the stored `DTB3` rows: every one
  of the 8,483 `DTB3` dates (1993-01-04 to 2026-12-01) has an equal H.15
  rate, and neither series has a date the other lacks in that range.
- The stored `DTB3` copies stay (decision 26).
