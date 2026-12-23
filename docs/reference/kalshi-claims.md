# Jobless-claims forecasts and calibration

Issue #419 forecasts Kalshi's weekly initial jobless claims markets
(`KXJOBLESSCLAIMS`), the economic series the owner approved on 2026-12-13
(decision 6, #400). The source, its terms and the publication rule are in
[the research note](../research/kalshi-economic-source.md). The worker places
no orders and sizes nothing. The model is an **unqualified baseline**:
calibration measures it, and nothing here shows an edge over Kalshi's price.

## What Kalshi lists

Each Thursday's event has about 11 markets, each "at least N seasonally
adjusted initial jobless claims for the week ending <Saturday>", with N 5,000
apart. A market opens at the previous release and closes at 08:29 New York,
one minute before DOL's 08:30 release. Kalshi settles on the advance figure in
that release; later revisions do not count.

Only `greater_or_equal` markets are supported. The threshold comes from the
market's numeric `floor_strike` and must match the "at least N" in its rules;
the week comes from the rules text and must be a Saturday before the close.
Other strike types and series are refused.

## Sources and the publication rule

Every value is dated under `dol-claims-advance-thursday-0830-ny-v1`:

| Kind | Source | Dated |
| --- | --- | --- |
| `advance` | Kalshi's settled claims markets (`GET /markets?series_ticker=KXJOBLESSCLAIMS&status=settled`, closed in the last 35 days). The figure is each market's `expiration_value`, which is DOL's advance figure. | Released one minute after the market closed, which must be 08:30 New York. A close that does not lead to 08:30 New York is refused, so a moved release is never dated by a guess. A refused event, or one whose rules do not say "seasonally adjusted" (Kalshi's markets before 2026-12-03), is skipped with a warning in the log, and the other weeks are still stored. |
| `dol_revised` | DOL's national weekly claims report r539cy (`POST https://oui.doleta.gov/unemploy/wkclaims/report.asp`, XML, the five calendar years before the current one through the current one) | When Mantik read it. These are DOL's current, revised figures, not first prints. |

Every market of a week must carry the same advance figure, and each market's
yes or no must agree with it; otherwise the read fails. One advance figure is
stored per week; a later read naming another figure for a stored week is
refused. A DOL figure is stored again only when it differs from the latest
stored figure for its week, so a revision adds a row and never replaces one.
Weeks DOL has not published yet are skipped.

Rule 4 of the note says the advance figure should be checked against the
retained DOL release. `dol.gov` answers 403 to requests from the production server, so that
check is not automated; the advance figure is Kalshi's.

## Model

`claims-advance-random-walk-v1` models the log of the week's advance figure
as normal:

```text
mean  = ln(prior week's advance figure)
sigma = max(0.02, sample standard deviation of weekly log changes)
```

The changes are those of DOL's series over the latest run of up to 104
consecutive weeks before the market's week, as stored before the forecast.
Fewer than 52 changes refuses the forecast. The 0.02 floor is a declared
parameter, not a fitted one. DOL rounds the figure to the nearest thousand, so
"at least N" is the chance that the unrounded figure is at least N − 500.

A forecast uses only values stored before it: the prior week's advance figure
must have been released and read before the forecast time. If it is not
recorded yet, the market waits (it is not a failure). The prediction payload
keeps the inputs (prior week and figure, the spread and its weeks, the
threshold) and names each response it read by URL and SHA-256; the original
bytes are in the journal.

On DOL's series as read on 2026-12-13 (weeks to 2026-11-14), the spread was
0.043. The source-history replay over its last 156 weeks scored a Brier score
of 0.096 over 1,716 thresholds, and its buckets were close to their observed
frequencies. That is revised data, not what the model would have scored live.

## Storage

Schema 149 adds three append-only tables: `mantik_kalshi_claims_fetches` (one
row per retained response: source, URL, SHA-256, observation time),
`mantik_kalshi_claims_values` and `mantik_kalshi_claims_predictions`.
Predictions follow the weather rule: PostgreSQL assigns `recorded_at` and
enforces `as_of <= recorded_at < close_time`; an exact retry returns the
original receipt, and conflicting contents are refused. Updates, deletes and
truncation are blocked on all three. Official results go to the general
results table, `mantik_kalshi_results` (schema 143).

## The claims worker

`mantik serve --kalshi-claims --kalshi-claims-journal=<dir>` runs the worker.
The journal is a dedicated absolute private directory (mode 0700) that keeps
every Kalshi and DOL response, with the posted form, before it is read. The
worker uses no credentials.

Every hour it:

1. Reads Kalshi's claims markets settled in the last 35 days and stores new
   advance figures.
2. Reads DOL's report when the last DOL read is 24 hours old.
3. Lists the open claims markets and forecasts each one that has no stored
   prediction. Each market is forecast once, normally in the first cycle after
   it opens on Thursday; calibration scores the earliest prediction per
   market.
4. For each forecast market that closed in the last 30 days and has no stored
   result, reads Kalshi's official result into the general results table.

A failed step does not stop the others. After a failed cycle the worker tries
again in 15 minutes, then 30, then every hour.

`mantik readiness --scope kalshi_claims` and `/v1/readiness/kalshi_claims`
report the `kalshi_claims` capability:

| Status | Code | When |
| --- | --- | --- |
| `not_configured` | `kalshi_claims_not_configured` | The service runs without `--kalshi-claims` |
| `ready` | `kalshi_claims_running` | The last cycle ran in the last 3 hours, and at most one cycle in a row failed |
| `degraded` | `kalshi_claims_not_started` | No cycle has finished since the start |
| `degraded` | `kalshi_claims_failing` | Its last 2 cycles failed |
| `degraded` | `kalshi_claims_stalled` | No cycle finished in the last 3 hours |

The evidence reference names the last market forecast or resulted, as
`kalshi_market:<ticker>`.

## Calibration

`GET /v1/kalshi/claims/calibration` reports two calibrations side by side.
They are never pooled. It reads stored records only, works with the worker
off, and refuses query parameters.

- `forecasts`: Mantik's own forecasts. For each market, the earliest stored
  prediction is scored against Kalshi's official result: counts of
  predictions, settled, pending and unscored (voided or not yes or no), the
  mean Brier score and ten fixed probability buckets, as for weather.
- `source_history`: the model replayed over DOL's own series as stored now.
  Each of the latest 156 weeks with a full spread window is forecast from the
  week before, at 11 thresholds 5,000 apart around the prior figure, as Kalshi
  lists them. `revised` is true: DOL's series holds revised figures, so this
  shows the model's shape, not a live score.

With about 11 markets a week, a calibration bucket of Mantik's own forecasts
reaches 20 settled markets in a few weeks.

## What a recipe would need

No recipe trades this series yet. A recipe such as a claims maker would need:
the forecast as its fair value, read through the cycle's snapshot like the
weather forecasts are; its minimum settled-forecast count per bucket before it
quotes; caps per event, since an event's markets all settle on one figure;
stale-data limits tied to the Thursday release (no quote after the prior
figure is a week old); and a no-quote window around 08:30 New York. It would
also need the collection worker to collect `KXJOBLESSCLAIMS` (`--kalshi-series`)
so the cycle has books and trade prints.

## Rollout and rollback

Add `--kalshi-claims --kalshi-claims-journal=/live/kalshi-claims-journal` to
the service and create that directory with mode 0700. Keep the three new tables
with the results table in backups. The migration is additive; an older binary
refuses schema 149. Rollback needs a compatible binary or a restored database,
not deletion of evidence.

Verification uses loopback fakes for Kalshi and DOL and disposable PostgreSQL
contracts. These are synthetic checks, not measured calibration on settled
markets.
