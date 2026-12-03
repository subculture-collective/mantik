# Strategy gates, sizing and order risk

Wave 9 (#72–#74) joins retained research decisions to the capped paper-book
order path. The opt-in [incubation runner](incubation.md) uses this admission
and execution path; neither component grants qualification.

## Recorded gate decisions

`backtest.DeclareGate` freezes the base strategy identity, named neighbours,
session calendar, purge/embargo design, balance, benchmark series and reviewed
source assertions before registry execution. Schema 122 keeps declarations and
final decisions append-only. Exact retries preserve their original clocks;
changed retries conflict. Migration replay retains existing books and trials.
Store results are detached from retained history, including conflict and
decision-validation error results.
The declaration also binds assets, engine version, account type, leverage mode
and exact base/stress costs. Undeclared deposits or larger test capital cannot
make a current-size gate pass. Incubation must use the gate's account type.
Each variant's full minimum trade plan is frozen with the declaration and must
match every retained fold. The reviewed default settlement-calendar identity
must also match. A malformed retained config yields a failed integrity check
and a complete failed report rather than leaving the declaration undecided.

`EvaluateGate` reads the complete family once, including failed and unfinished
starts in search multiplicity. Expected attempts must match the declaration,
version, data identity and exact fold manifests. The report lists each failed
check and preserves numerical values or unavailable reasons. Policy
`backtest-gate-v1` requires the list below. `backtest-gate-v2` (#148) has the
same checks and thresholds but deflates the Sharpe ratio differently. v1 uses
N = every registry start in the family (folds × candidates × train, test and
stress roles). v2 uses N = the number of distinct strategy configurations
started in the family, including failed and unfinished ones, because folds and
cost-stress runs of one configuration are not extra selections. Both register,
retain and report every start as `SearchTotal`. A recorded v1 decision keeps
its meaning; choose the policy when declaring, never after seeing a result.

- at least two complete folds of twenty or more OOS sessions;
- all predeclared training, test and cost-stress attempts complete;
- verified historical coverage and availability;
- positive costed excess over cash and the declared benchmark;
- DSR at least 0.95;
- CSCV probability at most 0.20 when enough comparable configurations exist;
- at least two-thirds of predeclared neighbour OOS tests beat cash;
- the predeclared minimum trade plan fits the current book balance.

A declaration with `MaxDailyReturn` (every walk-forward declaration since #156)
adds an integrity check to every attempt, under either policy:
`fold_N/<candidate>/<role>/daily_return_bound` fails when any retained one-day
return is beyond the bound in either direction, and its reason names the first
such session, its return and how many sessions were beyond. A declaration
without the field, as every gate recorded before #156 is, gets no such check
and evaluates as before. Each base-candidate test diagnostic also copies that
trial's retained run diagnostics (see
[Run diagnostics](#run-diagnostics)) when the trial has them.

Each stress component must be no more favourable than base. PBO with fewer than
four comparable configurations is explicitly unavailable and skipped, never
reported as zero. Other missing statistics fail the gate. A pass records stage
`incubation`; a failure records stage `idea`. A model-driven spec is a distinct
content-addressed version and takes `forward_only` incubation without a
historical performance gate. A lifecycle probe spec (`"probe": true`) takes
status `probe` with evidence class `operational_probe`: it runs no trials,
makes no performance claim and can never pass, be declared forward or qualify
(see [Lifecycle probe](incubation.md#lifecycle-probe)). None of these statuses
is qualification.

Deterministic decisions retain the registry family's evidence class. Every
attempt contributing to that family must be `historical_market_unqualified`;
any `synthetic_fixture` attempt fails the `evidence_class` check even when
coverage and availability were asserted. Synthetic evidence cannot grant
operational admission. Models record `forward_only` explicitly. Both the public
client and transactional order boundary reject synthetic or older unclassified
decisions with `gate_evidence_ineligible`; existing positions can still use
bounded flat exits. Older unclassified decisions stay readable and immutable
and require a new reviewed gate before new exposure.

The local CLI uses an explicitly selected database environment variable:

```sh
mise exec -- go run ./cmd/mantik strategy-gate --action declare --input /tmp/mantik-gate-declaration.json --database-env MANTIK_GATECHECK_DATABASE_URL
mise exec -- go run ./cmd/mantik strategy-gate --action evaluate --id wave9-trend --database-env MANTIK_GATECHECK_DATABASE_URL
mise exec -- go run ./cmd/mantik strategy-gate --id wave9-trend --database-env MANTIK_GATECHECK_DATABASE_URL
```

The declaration is an operator-reviewed experiment, not a strategy-supplied
admission. `declare` still accepts caller-asserted coverage and availability;
`walk-forward` computes them instead. A digest binds bytes; it does not attest coverage or source truth.
The CLI does not accept a caller-authored final pass. A declared experiment
cannot be substituted for the later prospective qualification record.

## Walk-forward from retained backfill bars

`strategy-gate --action walk-forward` declares a gate and registers all its
walk-forward attempts on bars retained by [`bars-backfill`](daily-backfill.md).
Then run `--action evaluate` to record the decision.

```sh
mise exec -- go run ./cmd/mantik strategy-gate --action walk-forward --input /tmp/mantik-walk-forward.json --database-env MANTIK_GATE_DATABASE_URL --bars-database-env MANTIK_BACKFILL_DATABASE_URL --actions-journal /absolute/private/alpaca-journal
mise exec -- go run ./cmd/mantik strategy-gate --action evaluate --id spy-long-flat --database-env MANTIK_GATE_DATABASE_URL
```

`--bars-database-env` is optional; without it, bars are read from the gate
database. `--actions-journal` is required for `walk-forward` and refused
otherwise. It names the private Alpaca journal that holds the
[retained corporate-action snapshots](alpaca-corporate-action-snapshots.md);
the command reads every snapshot available at `as_of` and changes nothing in
the journal. The input JSON names `id`, `family`, `experiment_id`,
`base_candidate`, `account`, `balance`, `benchmark` (`cash` or `spy`),
`benchmark_asset`, `unlevered`, `assets` (stored asset IDs), `as_of`,
`publication_rule`, `action_process_lag_days`, `max_daily_return`, `calendar`,
`train`, `test`, `purge`, `embargo`, `base_cost`, `stress_cost` and at least
three `candidates`. `action_exclusions` is optional. Each candidate has a
`name`, exactly one `library` or `expression` recipe, and a frozen `minimum`
trade plan. An empty `minimum.StrategyID` is filled from the compiled recipe.
An optional `policy` names `backtest-gate-v1` (the default) or
`backtest-gate-v2`. Unknown fields are refused, including the hand-declared
`actions` map that inputs carried before #156.

The derived actions reach the engine as well as the adjusted bars. The engine
marks holdings at raw prices, so it splits held shares on a split's ex-date and
credits cash dividends. A read lists only the actions known at its clock. Gates
run before 2026-12-03 did not pass the actions to the engine: a held position
lost value on a forward split and no dividend was credited. Their decisions keep
their recorded meaning; the sector-momentum gate of 2026-12-02 is the one
recorded run with a split inside a test fold. It also declared only five splits
and no dividends by hand.

The command reads each asset's bars as they were stored at `as_of`, then:

1. **Bar coverage.** Every declared session must have exactly one bar for
   every declared asset and the benchmark asset. A missing bar, a repeated bar,
   or a bar dated inside the calendar's range on a date the calendar omits
   fails the check. Bars outside the calendar's first and last session are not
   used.
2. **Publication rule.** Only `alpaca-sip-daily-2015-ny-v1` exists: the bar for
   session D counts as available at 20:15 America/New_York on D, half days
   included. A bar whose retained receipt is later takes the rule clock as its
   publication, observation and availability time. An earlier receipt stays,
   because it is already proof. A receipt before 16:00 New York on D might be a
   partial bar and is refused, even on a half day. A correction (revision 2 or
   later) is refused, because its publication time is unknown. The result is
   never earlier than the session close.
3. **Corporate-action coverage.** Each gate asset's splits and cash dividends
   with an ex-date in the calendar come from the retained Alpaca snapshots,
   never from the input (see below). Any coverage reason refuses the gate.
4. **Benchmark self-check.** The engine holding the benchmark asset must track
   the benchmark reference series (see below).

If any check fails, the command stops before declaring anything, so no attempt
enters the family. A corporate-action refusal lists the first ten problems,
each prefixed with the asset's ticker. Otherwise the declaration records the
computed `Coverage`,
`Availability: true`, `PublicationRule`, `ActionCoverage` (the method name),
`ExcludedActions` and `MaxDailyReturn`. Its `DataSHA256` hashes the rule, read
clock, calendar, original stored bars, the coverage method and lag, the derived
actions and the exclusions. The output also lists the bar coverage counts, how
many bars took the rule clock or kept their receipt, each asset's action
coverage, the self-check figures and any failed attempt. The command refuses to
run again once the experiment has registered attempts; evaluate it instead.

### Corporate-action coverage

Method `alpaca-calendar-action-coverage-v1` (`marketdata.CalendarActions`)
applies the Alpaca rules of the
[corporate-action window coverage](corporate-window-coverage.md) method to the
whole calendar, one asset and its ticker at a time. It does not reconcile
Polygon or an issuer document: those windows are at most 366 days and service
custody holds 32 sources, which does not fit an 11-year, multi-asset calendar.

- **Process span.** Alpaca filters by process date, which for a cash dividend
  is its pay date, and for a split can fall shortly before its ex-date.
  `action_process_lag_days` (0 to 120) bounds that distance in either
  direction. The counted snapshots must tile
  `[first session - lag, last session + lag]` with no gap; otherwise the reason
  is `alpaca_process_span_gap:<dates>`, `alpaca_process_span_incomplete:<dates>`
  or `alpaca_source_missing`. A used record whose own process date is farther
  from its ex-date than the lag is `process_lag_exceeded:<id>`: it shows the
  span is too short for actions like it near the calendar's ends.
- **Counted snapshots.** A snapshot counts only when it names the ticker,
  overlaps the span, was acquired through the journal (a manual recording
  does not count) after its own span closed, is a single terminal page, and
  was available by `as_of`. Others are counted in `ignored_captures` and
  contribute nothing.
- **Records.** Records that name the ticker with an ex-date in the calendar
  are used; name changes are skipped. A source ID keeps its latest available
  version; two different versions available at the same time are a reason.
  `cash_dividends` need a pay date (`dividend_without_pay_date:<id>`
  otherwise) and are unsupported with a `sub_type`, `foreign: true` or a
  currency other than USD. Splits use `old_rate` and `new_rate`. Any other
  kind that names the ticker, such as a spin-off or stock dividend, is
  `alpaca_unsupported_action_kind:<kind>:<id>`.
- **Duplicates.** The same action (kind, ex-date and amount or ratio) under a
  second source ID is dropped and listed in `duplicates`, so it is applied
  once.
- **Exclusions.** `action_exclusions` lists `{asset_id, source_id, reason}`
  entries the owner reviewed. A matched record is left out and recorded in the
  declaration's `ExcludedActions` with its reason. An exclusion without a
  reason, one that matches no used record, or one for an asset outside the
  gate is itself a reason. A rule cannot tell every misreported record: Alpaca
  reported XLF's 2016-09-19 distribution of XLRE shares as a cash dividend of
  0.139146, which is a share ratio. Excluding it leaves that day's price drop
  uncompensated; the one-day return bound below is then the check that sees it.
- **Knowledge clock.** Each derived action is treated as known from 00:00 New
  York on its ex-date. The responses were fetched years later; an action is
  announced before it goes ex, so this clock is never earlier than the market
  knew it.

### Benchmark self-check

Method `engine-hold-vs-reference-v1` runs the engine, not as a registered
trial, holding the benchmark asset over the whole calendar: target weight 1 at
every decision, unlevered, at the declared account, balance and base cost. The
reference is the declared SPY series, the close-to-close returns of the
benchmark's adjusted closes. The first decision fills at the next session's
open. That entry session carries the overnight gap and the entry cost, so the
comparison starts on the session after it.

After entry the engine stays fully invested, so the remaining differences are:
an earned dividend held as an unpaid receivable until its pay date, while the
reference reinvests it at the ex-date close; the cost of reinvesting it once
paid; and rounding. Each moves a session's return by far less than 10 bps.
Over the calendar, each dividend's pay-date timing can add a few basis points.
The check therefore requires:

- every compared session's return within **10 bps** of the reference;
- the compounded growth within **10 bps × (1 + dividends after entry)** of the
  reference's.

A missed split moves one session by tens of percent. A missed or doubled
dividend moves its ex-date by its yield, about 30 to 50 bps a quarter for SPY.
An engine given no actions, as gate runs were before #152, fails on the
benchmark's first split or dividend after entry. The output records the entry date, compared sessions, dividends, the
largest daily gap and its date, the compounded tracking difference and both
tolerances.

### One-day return bound and run diagnostics

`max_daily_return` is a positive decimal, such as `0.25`, declared before any
result is seen. It becomes the declaration's `MaxDailyReturn` and the
`daily_return_bound` integrity check on every attempt described under
[Recorded gate decisions](#recorded-gate-decisions).

<a id="run-diagnostics"></a>Every completed engine trial retains its run
diagnostics with its outcome (see
[Daily strategy trial registry](strategy-trials.md#run-diagnostics)): the worst
day and its date, turnover, average gross, days fully in cash, buys clipped by
unsettled cash and the cost paid. Retained earlier trials have none.

Prices are adjusted once with the actions known at `as_of`. That changes price
levels in earlier history, not the returns a strategy sees. Membership is the
declared assets that have a completed bar before the read, marked possibly
survivor-biased. Each run now ends at 23:59 New York on its last session, so a
bar published at 20:15 counts for that session. A decision at 16:30 New York on
D sees bars through D-1.

The rule is an owner-reviewed assumption, not a measured fact. Receipts can only
bound availability from above. Retained captures from 2026-11-16 to 2026-11-30
show the Nov 13 SPY bar unchanged on Nov 16 from 11:07 to 13:00 New York, and the
Nov 27 half-day bar received on Nov 30 at 09:30. At 11:07 on Nov 16 the same
endpoint also returned a partial bar for that day. No retained capture falls
between a close and 20:15, so none confirms the 20:15 clock itself.

## One sizing authority

`cappedbook.Client.Rebalance` applies due deposits and reads stored gate
admissions. The distributor uses the book's marked equity; broker buying power
never enters its inputs. Initial qualified-sleeve budgets share 65% by inverse
daily volatility, capped at 20% per sleeve. The fixed incubation pool is 5%;
model-driven/forward-only versions are capped at 1% each. Idle budget remains
cash. The 70% gross target is not a reason to exceed a hard limit or force an
order. Production qualified admission awaits #92; this wave's public client
admits only stored incubation/forward-only decisions.

Targets are complete sleeve-relative signed weights. They contain no order
quantity, budget or risk-control fields. The distributor creates fractional
quantities truncated at nine decimal places, a $1 minimum opening order and
5%-of-equity per-position sizing. It subtracts possible fees before sizing.
Insufficient minimum capital produces a `minimum_balance` wait; pending orders
produce `pending_orders`. Underfunding can still produce flattening exits.
After a deposit, the next rebalance recalculates every eligible sleeve from
current equity. Deposits are unallocated capital flows until then.
Rebalances must include every retained sleeve with holdings or pending orders.
A strategy version keeps one stable sleeve identity, even after an inactive
sleeve is omitted. The order check counts the entire book against the fixed
incubation pool and per-model-version cap; omitted or offsetting holdings cannot
create extra capacity. A `KeepPositions` signal reuses the last complete
target weights when capital is redistributed, so deposits and roster changes
can resize it without asking the strategy for an extra signal.

The retained distribution binds order ID, strategy, sleeve, side, quantity,
limit, fee and clock. `Client.Submit` accepts only an exact retained order.
An exact rebalance retry returns its original distribution by replaying the
journal prefix through that request, even after a later rebalance at the same
or a later clock. The current journal remains unchanged.
Retry recovery compares the retained effective request, marks and clock before
consulting research. A subsequent trial cannot block reading that response;
changed retries still conflict. New rebalances and order reservations enforce
family freshness transactionally alongside new trial starts.
Quantity changes and raw orders fail before a broker POST. Independent pending
orders cannot net or release capacity, and a sleeve waits for reconciliation
before replacing an outstanding target. The existing journaled broker adapter
continues to fence ambiguous submission retries.
Opening quantities use the greater of mark and executable limit, with a
conservative reserve for adverse price gaps. Mark-priced sizing cannot produce
an order that immediately breaches its own risk cap. Reducing orders retain a
reduce-only flag and cannot become flips if holdings change before admission.

## Persistent risk brake

The capped-book event stream retains risk observations and owner controls.
Admission checks execute with the book version lock, then the latest brake is
checked again before POST, including retries of already-reserved orders.
Displayed `Risk.At` identifies the last persisted observation; new submissions,
rebalances and portfolio reconciliation update it with complete current marks.
New rebalances and reservations validate gate freshness in the same transaction
as persistence. PostgreSQL takes sorted family advisory locks shared with new
trial starts; memory uses its store mutex. A newly started attempt cannot slip
between a search-total check and admission. Already retained explicit flat
targets remain executable when a research family becomes stale.

Hard refusal codes include `risk_gross_limit` (100%), `risk_position_limit`
(5%), `risk_sleeve_limit` (20%) and `risk_cash_reserve` (20%). The unitized loss
series removes recorded deposits: 5% drawdown warns, 10% pauses, 15% hard halts,
and 3% daily loss pauses. `risk_kill_switch`, `risk_strategy_breaker` and
`risk_reduce_only` report explicit controls. Daily boundaries use New York
civil dates. Pauses persist until an explicit resume; current loss conditions
can immediately pause again.

Reductions remain available under emergency controls, subject to the account's
funding and settlement rules. A reduction cannot cross zero or reuse stock
already reserved by another reduction. Exits do not clear a halt. Insolvency
sets a persistent halt while preserving the ability to size flattening exits.

Only an explicit `owner_clear_halt` control clears a hard halt. It requires
positive observed equity and resets the recorded loss baseline. Ordinary
resume, deposits, price recovery, a new day and process restart do not reset it.
Controls are owner commands, separate from the strategy interface. The
[`book` terminal command](owner-book-controls.md) requires the configured owner
service bearer session, an explicit journal version and a concrete confirmation
pin. Direct database possession does not authenticate an owner. `capped-risk`
allows inspection and protective `observe` only; it refuses owner mutations.
Reconciliation and bad-submission halts use distinct journal identities after
an owner clear; an old halt ID cannot prevent a later discrepancy from halting
the book again. Public portfolio reservations use the same owned-fill recovery,
partial-fill reconciliation and terminal release path as earlier ledger orders.

```sh
mise exec -- go run ./cmd/mantik capped-risk --id book --at 2026-11-16T15:00:00Z --marks /tmp/mantik-current-marks.json --database-env MANTIK_GATECHECK_DATABASE_URL
mise exec -- go run ./cmd/mantik book --id book
```

Schema 121's older low-level accounting commands stay replayable. They are not
the public strategy submission path. Existing unassigned holdings require
operator reconciliation rather than invented strategy attribution. The older
threshold-specific allocation system and the manual paper-adapter diagnostics
retain their own ownership contracts. New strategy workers must use the capped
client; the opt-in [real-quote incubation runner](incubation.md) now provides
that integration. The first protected real-quote position remains #107.

## Real-price gate check and limits

`scripts/gatecheck` runs all four pinned base recipes and two declared gross
neighbours each, retaining every training/test/stress attempt in disposable
PostgreSQL. It reads the hashed Wave 5 SPY input and explicitly assigns synthetic
historical clocks and one-ETF membership in a separate replay fixture. The
original input and its acquisition clocks are not changed. The 520-session
check is a real-price gate rejection exercise, not large-cap strategy coverage.
Coverage and historical availability checks fail; no fixture earns incubation.
It shares the gate source, benchmark, candidate and trial code with
`strategy-gate --action walk-forward`, but keeps its synthetic clocks.

The command takes the database URL only from the named environment variable:

```sh
mise exec -- go run ./scripts/gatecheck -input /tmp/mantik-wave5-close/spy-input.json -sha256 3ca211509049e6dae320f73e6bafc178cd59aa808be53e4e102500f57dceee4f -prefix wave9 -database-env MANTIK_GATECHECK_DATABASE_URL
```

Reports and original observations remain outside Git. The issue report records
the tested source, input/report hashes, decision reasons and fresh-process CLI
readbacks. Full stock-universe coverage and prospective evidence remain separate
requirements for future admission and qualification.
The checker also exports every family start, daily return and outcome and
verifies that its hash matches the decision's retained family snapshot before
the disposable database is removed.

## Minimum-capital evidence

The [frozen-snapshot minimum reporter](strategy-minimum-capital.md) derives
complete recipe baskets from reviewed current sources, sizes fractional orders
through the distributor and checks their joint account/risk reservations. It
reports exact cent boundaries separately from the four original failed gates.
These conditional minima do not grant admission or establish interval-wide
historical coverage.

## Rollback

Stop the new caller and retain its gate rows and capped-book commands. Do not
delete or rewrite admissions, reservations, fills, controls or halt history.
Older binaries do not understand the new journal command kinds, so do not run
one against a book that has received these commands. Restore the tested binary
or reconcile with the current reader; a failed downgrade must not invent cash.

## Daily review and owner retirement

[Daily oversight](daily-strategy-review.md) scales an admitted sleeve on a strictly
later rebalance decision, without changing its immutable version or qualification.
The distributor leaves released capacity in cash and retains pending exposure.
Owner `retire_strategy` is a durable terminal risk control, separate from
`pause_strategy`; resume and loss-baseline reset cannot clear it. Existing
submission checks reject new risk while allowing protective reductions.
