# Natural Kalshi observation protocol

This protocol predeclares the observation and settlement windows for #523.
It evaluates retained natural observations only. It creates no forecast,
order, paper-book command, collection deployment or trading authority.

## Windows and scope

| Item | Value |
| --- | --- |
| Protocol declared | 2026-12-17 UTC |
| Observation window | 2026-12-18T00:00:00Z through 2027-01-16T00:00:00Z, end exclusive |
| Settlement observation cutoff | 2027-02-16T00:00:00Z, end exclusive |
| Included forecast families | `weather-high-v1`, `weather-high-v2`, `claims-advance-random-walk-v1` |
| Excluded material | Historical DOL replay, diagnostic settlement check, synthetic fixtures, future model versions, and forecasts created at or after the observation end |

The 31-day settlement interval is separate from the forecast window. It
allows final venue results already due from window forecasts to be observed
without admitting forecasts made after January 16. A result not retained by the
cutoff remains pending. A later result may be recorded operationally, but does
not change this report.

Weather and claims results remain separate. Thresholds from the same event are
correlated, so they are scored as one equally weighted event rather than as
independent observations. A model version is never pooled with another
version.

## Eligibility and frozen inputs

For each ticker and model version, select the earliest prediction whose
recorded timestamp is within the observation window and before that market's
close. Select it before looking at its benchmark or result. If timestamps tie,
use the stored prediction ID. Do not replace it with a later forecast.

Use only the retained benchmark alongside that selected forecast. It is
eligible when its status is `fresh`, its observation time is no later than the
forecast's `as_of` clock, it has a two-sided book, and the retained age is at
most 15 minutes. Missing, stale, one-sided, post-forecast, or malformed
benchmarks are recorded as exclusions. A later book, trade print, market
revision, fee observation, or result cannot repair an excluded forecast.

Use an official Kalshi final binary result retained by the settlement cutoff.
Void, cancelled, non-binary, contradictory, missing, and prematurely observed
results are unscored. Record each exclusion's first applicable reason. Preserve
the original response hashes, prediction IDs, model versions, forecast clocks,
benchmark clocks, result clocks, and market and event identities in the report.

## Forecast-skill report

For every included family, report:

- predictions selected, distinct events, matched events, pending events,
  unscored events, and benchmark exclusions by reason;
- model Brier score, market-midpoint Brier score, and model-minus-market Brier
  difference for the same matched thresholds only;
- an event-weighted uncertainty interval for that difference using a
  predeclared nonparametric bootstrap over distinct event IDs, with 10,000
  resamples and a two-sided 95% percentile interval; and
- sparse-sample status whenever fewer than two matched events make the
  uncertainty interval unavailable.

Within an event, average each side's squared errors over its matched thresholds.
Then calculate the family result from the equally weighted event means. A
negative difference shows only relative forecast error in this window. It
does not establish tradability or authorize a strategy.

## Execution-economics report

Use only trades, books, event fee terms, and market metadata retained during
the observation window. Report weather and claims separately. For each market,
evaluate both sides independently where the retained data permits it.

For a maker simulation, use a book snapshot at or before the decision clock,
the queue ahead visible in that snapshot, later retained trades, and the fee
terms retained at the matching trade. Do not infer cancellations ahead of the
order or a rebate. For a taker simulation, consume only displayed depth from a
strictly later retained book and apply the event fee terms. Record no-fill,
partial-fill, missing-depth, stale-book, post-clock, and unavailable-fee
outcomes separately.

Compare the simulated entry price, spread, fees, and adverse selection against
the next eligible retained midpoint and, where a final result is eligible,
against settlement. Mark-to-midpoint diagnostics and settlement outcomes must
remain separate from one another. Report simulated P&L only as execution
diagnostic output. It does not count as paper-trading performance or forward
qualification evidence.

## Reproduction and decision rule

At the settlement cutoff, run the paired-score report twice against the same
as-of cutoff and require identical selected prediction IDs, matched event IDs,
counts, and values. Run the executable-economics report twice from the same
retained inputs and require identical result identities and reasons.

Do not decide that another experiment is justified from this protocol alone.
The report supplies evidence for #524 only when its coverage, uncertainty, and
execution results are reviewed with the stock observation report and the
frozen corporate-action work. Empty or sparse samples are valid outcomes and
must be reported as unavailable rather than treated as a pass or failure.

## Run the offline report

The weather labels above map to the stored model versions
`daily-high-normal-v1` and `daily-high-normal-v2`. Claims uses its stored name.
The report reads one JSON document from stdin. Try the synthetic fixture first.

```sh
mise exec -- go run ./cmd/kalshi-observations < internal/kalshi/testdata/observations.json
```

At cutoff, use a frozen, natural-only archive with a read-only PostgreSQL
service named `mantik_archive`. Keep the input and output outside Git.
The [export query](kalshi-observations.sql) reads both prediction tables,
market and book revisions, event terms, trades and official results.
It also checks weather settlement payloads. Both result tables must have
observation and recording times strictly before the cutoff. Never include a DOL replay or a diagnostic database. The
origin label records the operator's choice and cannot prove provenance.

```sh
umask 077
psql -XqAt -v ON_ERROR_STOP=1 'service=mantik_archive' -f docs/research/kalshi-observations.sql > /tmp/mantik-523-input.json
mise exec -- go run ./cmd/kalshi-observations < /tmp/mantik-523-input.json > /tmp/mantik-523-report.json
```

The command decodes and evaluates the frozen input twice and requires
byte-identical output. Each version lists selected forecasts in ticker order.
An event with any valid settlement counts as settled. Among the rest, any
pending threshold makes the event pending. Missing event metadata appears
in the exclusion counts and contributes no invented event ID.
`CalibrationEligible` identifies a forecast with an event and valid binary
outcome for retrospective calibration, independent of benchmark availability.
It grants no strategy eligibility. The bootstrap uses sorted event IDs,
PCG seeds 523 and 507 and nearest ranks 250 and 9,750. A sparse family
has a null interval. An empty matched set also has null scores.

Each forecast probes two contracts per side at the best displayed price.
The maker joins the last pre-decision bid including its displayed queue,
uses the existing print-through rule and cancels any remainder at the first
fill. The taker crosses only the first later snapshot at its best ask.
Both use a 15-minute snapshot tolerance. The next two-sided midpoint within
15 minutes after fill supplies the mark. Prices, spreads, fees and simulated
P&L use microdollars. Positive adverse selection means entry exceeded the
next midpoint. Missing marks and settlements yield null P&L. Only filled and
partial-fill rows have priced execution outcomes. Counts separate missing
evidence from no matching print. The simulation cannot establish actual
queue priority, fill probability or paper performance.
