# Dated cash rates

Mantik retains a dated 3-month Treasury bill rate (#157). Walk-forward gates
build their cash reference from it, and the engine pays it on idle cash.
Before this, the cash reference was all zeros and idle cash earned nothing, so
"excess over cash" only meant a positive return.

## Source and terms

The series is FRED's `DTB3`: the 3-Month Treasury Bill Secondary Market Rate,
Discount Basis, in percent per year, daily. Its source is the Federal Reserve
Board's H.15 Selected Interest Rates release.

Terms, read on 2026-12-04 from <https://fred.stlouisfed.org/legal/> and the
series page:

- `DTB3` is labelled **Public Domain: Citation requested**. FRED's terms allow
  such series for internal commercial use and in reports, with attribution to
  the source and to FRED. Suggested citation: *Board of Governors of the
  Federal Reserve System (US), 3-Month Treasury Bill Secondary Market Rate,
  Discount Basis [DTB3], retrieved from FRED, Federal Reserve Bank of St.
  Louis; https://fred.stlouisfed.org/series/DTB3.*
- The terms forbid data mining or scraping that is disruptive or harms the
  service, implying that the Federal Reserve Bank of St. Louis endorses a
  product, and redistributing the data as a substitute for FRED. One backfill
  is a single GET; do not loop it.
- Mantik uses the keyless graph CSV download
  (`/graph/fredgraph.csv?id=DTB3&cosd=…&coed=…`), not the FRED API. The API
  needs a registered key and the notice "This product uses the FRED® API but is
  not endorsed or certified by the Federal Reserve Bank of St. Louis." No key
  exists, is read or is sent. If Mantik ever switches to the API, the key must
  come from a private file or environment variable and never appear in the
  retained request URL; the store already refuses a URL containing `api_key=`,
  `token=`, `secret=` or `password=`.
- The FRED summary also says its content is for personal, non-commercial use
  unless the full terms allow more. Mantik's use is internal research. Review
  the terms again before any live (2.0) use or before publishing results that
  show the series.

No paid feed is used.

On 2026-12-04 Kvant's resolver did not resolve `fred.stlouisfed.org`; a
manual GET worked through a public DNS-over-HTTPS resolver. Check DNS before a
backfill.

## Fetch and retention

```sh
mise exec -- go run ./cmd/mantik rates-backfill --database-url "$MANTIK_BACKFILL_DATABASE_URL" --series DTB3 --start 2015-12-01 --end 2026-12-01
```

`rates-backfill` sends one GET and retains, in one transaction:

- the response body byte for byte, its SHA-256, the request URL and the
  receipt time (`mantik_cash_rate_responses`);
- one row per dated rate, naming the response it was parsed from
  (`mantik_cash_rates`).

The CSV must have the header `observation_date,DTB3` and dates in order inside
the requested range. An empty or `.` value is a date with no observation, such
as a holiday, and is skipped. Anything else is refused before a write.

Rows never change; triggers refuse updates and deletes, and the database checks
each body against its hash. Retaining the same body again writes nothing, so
the first receipt stays the proof. A changed value for a date becomes the next
revision and must be received later than the one it replaces, so a read as of
an earlier clock keeps its answer. `CashRatesAsOf(series, t)` returns, for each
date, the latest revision received by `t`. Retained data stays in the database,
never in Git.

## Availability rule

Rule `fred-dtb3-second-weekday-1700-ny-v1`: the rate dated D counts as known
at **17:00 America/New_York on the second weekday after D**.

Why this rule:

- H.15 is posted at 16:15 on business days and carries the previous business
  day's rates. The release page of 2026-12-03 shows rates through Dec 2, and
  FRED's DTB3 page shows "Updated: Dec 3, 2026 3:16 PM CST" with the Dec 2
  value. So the rate for D normally appears at about 16:15 on the next business
  day.
- H.15 is not posted on Federal Reserve holidays, some of which are stock
  market trading days (Columbus Day, Veterans Day). Counting a second weekday
  covers one such holiday after D without a Fed holiday calendar.
- The cost is a stale rate: a reader sees a rate one to four days older than
  the newest posted one. T-bill rates move a few basis points a week, so the
  effect on returns is negligible.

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

`DTB3` is quoted on a discount basis: a bill with discount rate d and 91 days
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
sale proceeds) is credited with the accrual above, as settled cash. The day
records it as `cash_interest`, and the result and trial settings record
`cash_rate` as `<series>/<rule>`. Margin debits are not charged interest; that
needs its own policy. A run without rates earns nothing, exactly as v4 did.

Whether the Alpaca paper or live account pays interest on cash has not been
checked. If it pays less than the T-bill rate, the engine overstates idle-cash
returns by the difference. Check this before a forward window compares paper
results with backtests.

## Gates

A walk-forward input names `"cash_series": "DTB3"`. The command reads the
retained rates as of `as_of`, applies the rule to those dated from 31 days
before the first session through the last, and refuses if the series has no
reviewed rule, a rate breaks the rule, or a session has no known rate. The
declaration's cash reference is `dated-DTB3-cash`, and the rates and their
clocks are part of `DataSHA256`. Every attempt's engine pays the same rates.
The output reports `cash_series`, `cash_rule`, `cash_rates` and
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
