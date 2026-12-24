# Retained Kalshi paper settlement check

`scripts/kalshicheck` joins the existing public weather forecast collector,
recorded-depth notional book, official binary settlement validator and outcome
calibration. It makes public GET requests only. It has no venue credentials,
order endpoint, Alpaca connection or SPY return field.

This is an **explicit one-contract diagnostic taker trade** in a separate $100
notional book. The unchanged maker policy runs first and abstains when its
20-settled-market calibration bucket is unavailable. The diagnostic is not a
maker fill, calibrated strategy decision or automatic taker fallback. No limit
or evidence threshold is lowered to manufacture a strategy trade.

## Commands and custody

- `-action start` requires a new absolute private `-root`, supported next-day
  `-ticker`, explicit `-side yes|no` and dollar `-limit`. Original public
  responses are fsynced before parsing. The forecast is retained before close,
  the operator order clock follows that receipt and event-fee capture, and the
  modeled taker execution consumes a strictly later actual book capture.
  Exactly one contract must fill; an uncrossed limit or empty executable depth
  returns `diagnostic_requires_one_filled_contract` and cannot produce an
  accepted opening or completed settlement report.
- The immutable `input.json` includes the complete original forecast receipt,
  normalized/raw market and order-book records, series/event fee evidence,
  order and execution clock. It is bounded to 8 MiB. Forecast content IDs
  retain their original compact JSON bytes; pretty-printing a nested RawMessage
  would invalidate them. Exact original HTTP bytes remain in `captures/`.
- Local admission keeps attempted bytes under `prediction-attempt.json` and
  publishes `prediction.json` only after durability and cutoff checks. A cutoff
  crossed during publication removes only the newly published link, retaining
  the non-admitted attempt. Failed admission never supplies an executable input.
- `-action show` requires the exact `-input-sha256`. Without a database flag it
  is fully offline: it reconstructs a fresh book from the immutable source
  records and replays the original order once. It does not fetch a new quote,
  create another order, or overwrite the input.
- `-action admit -database-env` mirrors that original forecast into a named,
  explicitly isolated PostgreSQL database **at the current server admission
  clock**, while the market remains open. Its canonical receipt is retained
  separately. It does not pretend the earlier local diagnostic had SQL
  admission at that time. No default development/production URL is selected.
- `-action settle` requires the input pin. It accepts only Kalshi's final
  binary result for the original ticker, never a NOAA observation or inferred
  result. It replays the original fill and settles the separate book, then
  scores the original forecast. Repeating the same retained settlement cannot
  pay again. A changed result fails its source checks.
- With the explicit database flag, settlement additionally requires the
  canonical prediction to exist already. It will not insert a missing late
  prediction. It retains the official outcome through the existing immutable
  weather tables and emits the actual canonical calibration readback. SQL
  retry returns the original settlement observation rather than a later poll.

Local financial replay and canonical PostgreSQL admission are separate
receipts. An offline read emits a deterministic financial report. An explicit
database read also reports that store's current calibration cutoff. There is
no new schema, migration, daemon or indefinitely running worker.

Reports include original prediction ID, maker abstention, source-bound fill and
fees, remaining inventory, official settlement and Brier/bucket calibration.
They carry `prospective_market_unqualified`, `QualificationCredit: false`, and
`IncludedInSPY: false`. Hashes bind retained bytes, not independent authenticity.
One settled forecast measures one result; it cannot satisfy a 20-sample bucket
or qualify the model.

## November 16, 2026 check: settled November 18, scored November 27

The retained contract is `KXHIGHCHI-26NOV17-B57.5`. The actual pre-close forecast
was retained at 01:01:36 UTC on November 17 (November 16 in Chicago). A separate
later order-book observation at 01:01:36.907765 UTC modeled one YES contract at
$0.73 with $0.0138 conservative fees. The $100 notional book has $99.2562 cash,
one contract and no payout. No venue order or actual venue fill occurred.
Maker output is `calibration_unavailable`, with no maker intent.

The same original forecast was subsequently admitted into a **new isolated**
PostgreSQL 17.11 database at 01:22:08.886699 UTC. Its canonical calibration
contains one pending prediction and no settled score. Both original local and
later SQL receipt clocks are retained. The private dump was readable, and the
owned loopback-only container is stopped with its volume and dump retained.

Kalshi's captured close is November 18 at 07:00 UTC (01:00 Chicago); expected
expiration is November 18 at 20:00 UTC (14:00 Chicago), with a later possible
maximum. The first development attempt exposed JSON indentation
changing a forecast's content ID; that failed attempt remains retained and
supplies no accepted fill or calibration credit.

Kalshi finalized the market as **YES** at 13:06:54 UTC on November 18
(settlement value $1.00). The settlement ran on November 27 because the
scheduled November 18 run did not start; it used the same sealed input and
database and made no new forecast or order. The book now holds $100.2562 cash
after a $1.00 payout, with no inventory or maker reservation. Local and
canonical calibration agree: one settled, none pending, Brier 0.6766 (the
forecast gave the bracket 17.7%). A repeated settle, offline replay and SQL
readback added no payout, settlement row or capture. Evidence is in
`~/.local/state/mantik-epic56-settle-20261127/`. This is one
diagnostic taker result, not a maker fill, accuracy measure or qualification.

Retained root:
`~/.local/state/mantik-epic51-56-20261116/weather-chi-nov17-v2/`.
Its immutable input pin is
`05af8c573d3379e96ba390a54e21c2c427e3edd3bac0853dc3cd743a7e81a314`.

```sh
root=~/.local/state/mantik-epic51-56-20261116/weather-chi-nov17-v2
mise exec -- go run ./scripts/kalshicheck -action show -root "$root" \
  -input-sha256 05af8c573d3379e96ba390a54e21c2c427e3edd3bac0853dc3cd743a7e81a314
```

See [weather source/admission rules](kalshi-weather.md),
[notional execution](kalshi-simulation.md), and
[the unchanged maker policy](kalshi-maker.md). Synthetic tests cover YES/NO
settlement, source tampering, no-later-book rejection, replay without duplicate
payout, content-address preservation and publication crossing the close clock.

## Matched forecast scores

`GET /v1/kalshi/paired-scores` uses the service clock and retained data
only. It lists both daily high versions and the advance claims model
separately. No query parameters are accepted.

For each version and ticker, take the first forecast the store admitted
before close. Break timestamp ties by prediction ID. Choose before
checking price availability or outcomes. A later forecast with a better
book cannot replace the first. Use the contemporaneous YES midpoint.
Use official exchange results observed and recorded by the cutoff. For
weather, accept a retained weather settlement if the general result
is absent. A void general result remains unscored.

`Matched` out of `Predictions` gives coverage. `Missing` counts the first
exclusion per ticker. Check unresolved results, voids, settlement clocks
and event identities before inspecting price gaps. A weather market that
is not collected takes its event from its ticker. Within each event,
average the squared errors on the same matched thresholds for both
forecasts. Then average event means equally within each model version.
`Events` counts distinct event IDs. Weather stations on the same date
can still be correlated.

`Difference` subtracts market Brier from model Brier. Null means no
pairs. A negative value alone gives no trading authority. `Days` counts
the UTC dates the scored markets closed on. `DailyT` is the t of the same
difference averaged by day, each day weighted equally. It is null with
fewer than two days or no spread between them. The revised
DOL replay has no simultaneous exchange quote and is never pooled here.

A read-only cross-check at 2026-12-14 07:30 UTC found 12 weather v1,
132 weather v2 and 11 claims forecasts. None had a recorded settlement.
All 155 therefore belong in pending, with zero paired events and null
scores. Eleven claims tickers had some prior book and no weather ticker
did. A prior book alone does not establish freshness or two-sided depth.

### Beating the market

A strategy may quote from a forecast model only while the model has beaten
the market's price (owner decision, 2026-12-23). That needs at least 20
scored days and a `DailyT` of -1.73 or lower, the one-sided 5% level at 20
days. Days count, not events, because every city shares one day's weather.
A model with no comparison has not beaten the market.

- [Trial admission](forward-trials.md#kalshi-trials) skips the recipe until
  then, so its window does not open.
- The [cycle](kalshi-book.md#the-cycle) checks again each time it runs. It
  stops every rehearsal, trial and promoted sleeve whose model does not pass
  with `forecast_not_beating_market`, and withdraws what rests. What the
  sleeve holds still settles. The sleeve quotes again once the model passes.
  If the comparison cannot be read, the sleeve stops and the cycle reports
  the error.

This is a filter, not proof of an edge. It is checked again and again, so a
model no better than the market can pass by luck, and a better forecast can
still lose to fees and poor fills. The forward trial decides that.

On 2026-12-23 neither daily high model passed. For Chicago and New York the
model scored 0.158 and the market 0.067 over 12 events. For the 22 other
cities an offline check gave 0.167 against 0.118 over 132 events.
