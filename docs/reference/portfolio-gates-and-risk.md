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
`backtest-gate-v3` (#158) replaces the per-fold statistics with one pooled
alpha test; see [backtest-gate-v3](#backtest-gate-v3-pooled-alpha). The list
below is v1 and v2. `forward-trial-v1` runs no backtest: only
[forward-trial admission](forward-trials.md) records it, always as
`forward_only`, and the backtest evaluator refuses it.

- at least two complete folds of twenty or more OOS sessions;
- all predeclared training, test and cost-stress attempts complete;
- verified historical coverage and availability;
- positive costed excess over cash and the declared benchmark;
- DSR at least 0.95;
- CSCV probability at most 0.20 when enough comparable configurations exist;
- at least two-thirds of predeclared neighbour OOS tests beat cash;
- the predeclared minimum trade plan fits the current book balance.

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
mise exec -- go run ./cmd/mantik strategy-gate --action walk-forward --input /tmp/mantik-walk-forward.json --database-env MANTIK_GATE_DATABASE_URL --bars-database-env MANTIK_BACKFILL_DATABASE_URL --actions-journal /path/to/alpaca-journal
mise exec -- go run ./cmd/mantik strategy-gate --action evaluate --id spy-long-flat --database-env MANTIK_GATE_DATABASE_URL
```

`--bars-database-env` is optional; without it, bars are read from the gate
database. `--actions-journal` is required: it names the existing Alpaca
journal whose retained [corporate-action pages](alpaca-corporate-action-snapshots.md)
supply the splits and dividends. The input JSON names `id`, `family`,
`experiment_id`, `base_candidate`, `account`, `balance`, `benchmark` (`cash`
or `spy`), `benchmark_asset`, `unlevered`, `assets` (stored asset IDs),
`as_of`, `publication_rule`, `cash_series` (a retained cash-rate series such
as `RIFSGFSM03_N.B`, or `DTB3` for rows retained before #198; see [Dated cash rates](cash-rates.md)), `calendar`, `daily_return_bound`, `train`,
`test`, `purge`, `embargo`, `base_cost`, `stress_cost` and at least three
`candidates`. Since #156 the input has no `actions` field; inputs that still
carry one are refused as unknown. Each candidate has a `name`, exactly one `library` or
`expression` recipe, and a frozen `minimum` trade plan. An empty
`minimum.StrategyID` is filled from the compiled recipe. An optional `policy`
names `backtest-gate-v1` (the default) or `backtest-gate-v2`. A
`backtest-gate-v3` gate is refused here, because a hand-typed K and family
would let a failed hypothesis be tested again at an easier level; run it with
[`programme --action run`](research-programme.md). Unknown fields are refused.

Both commands also refuse these gates before any trial is registered:

- A gate that can short on margin (`account` `margin`, not `unlevered`, and
  any candidate that is the `trend` recipe or an expression without
  `long_only`) needs a `borrow_rates` entry for every asset and a
  `financing_rate`. Without them the engine would charge its shorts nothing.
- A gate with an asset in `delistings` that leaves before the last session.
  Terminal returns are not applied yet, and the missing bars would fail the
  gate only after its trials ran.
- A gate whose candidate reads option chains, unless `option_records` holds a
  record for every asset that is known by the first decision.

The actions reach the engine as well as the adjusted bars. The engine
marks holdings at raw prices, so it splits held shares on a split's ex-date and
credits cash dividends. A read lists only the actions known at its clock. Gates
run before 2026-12-03 did not pass the actions to the engine: a held position
lost value on a forward split and no dividend was credited. Their decisions keep
their recorded meaning; the sector-momentum gate of 2026-12-02 is the one
recorded run with a split inside a test fold.

The command reads each asset's bars as they were stored at `as_of`, then:

1. **Coverage.** Every declared session must have exactly one bar for every
   declared asset and the benchmark asset. A missing bar, a repeated bar, or a
   bar dated inside the calendar's range on a date the calendar omits fails the
   check. Bars outside the
   calendar's first and last session are not used.
2. **Publication rule.** `alpaca-sip-daily-2015-ny-v1` reads Alpaca bars, and
   `tiingo-eod-daily-2015-ny-v1` (#160) reads Tiingo end-of-day rows and takes
   the actions from them too; see [Tiingo end-of-day history](tiingo-daily.md).
   Both use the same clock. Under the Alpaca rule the bar for
   session D counts as available at 20:15 America/New_York on D, half days
   included. A bar whose retained receipt is later takes the rule clock as its
   publication, observation and availability time. An earlier receipt stays,
   because it is already proof. A receipt before 16:00 New York on D might be a
   partial bar and is refused, even on a half day. A correction (revision 2 or
   later) is refused, because its publication time is unknown. The result is
   never earlier than the session close.

3. **Action coverage** (`backtest.GateActions`; under the Tiingo rule
   `backtest.TiingoGateActions`, described in
   [Tiingo end-of-day history](tiingo-daily.md#gates-on-tiingo-bars)). Splits and cash dividends
   come only from the retained provider pages received by `as_of`, read for
   every ticker the asset's bars carry. A calendar session is covered when it
   lies in the process-date window of a complete page chain: a first page
   followed, through its continuation tokens, by a terminal page. The same
   provider record on several pages becomes one action at its earliest
   receipt; when a source ID has several versions, the latest received one
   applies and the others are listed as `superseded_by_later_receipt`. A
   cash dividend without a pay date gets an assumed one (see the pay-date
   rule below). A dividend without a pay date for an asset that has no record
   to assume one from (`dividend_without_pay_date`), an in-kind distribution
   such as a stock dividend, spin-off or merger (`in_kind_distribution`) or
   an unreadable record (`invalid_record`) refuses the gate when its ex-date
   is inside the calendar or unreadable, and is listed as excluded otherwise.
   Any uncovered session or refused record refuses the gate.
4. **Action clock** (`alpaca-action-ex-date-open-v1`). An action received
   after its ex-date counts as known at 09:30 New York on the ex-date; an
   earlier receipt keeps its own clock. Without the rule, an action captured
   in 2026 would be invisible to a 2019 run and the book would not split its
   shares. Like the publication rule, it is an assumption, not a measured
   fact. The owner accepted it on 2026-12-04. Pages are queried by process date, which is not the ex-date, so a
   covered calendar is the strongest claim the retained pages support; it does
   not prove the provider listed every action.

   **Pay-date rule** (`ex-date-median-pay-lag-v1`, owner decision of
   2026-12-05, #182). Alpaca lists some cash dividends, such as many from
   2016–2019, without a pay date. Such a dividend is paid on its ex-date plus
   the asset's median lag between ex-date and pay date, counted in NYSE
   sessions (weekdays without exchange holidays or the unscheduled closures;
   see [`internal/exchangecalendar`](../../internal/exchangecalendar/calendar.go),
   checked from 1993). The median comes from the asset's retained cash dividends
   that list both dates, read at `as_of`, wherever their ex-dates fall. With
   an even count it takes the longer of the two middle lags, so the assumed
   cash never arrives before the middle of the record. The rule changes only
   when the cash arrives, never the amount. The review lists each such
   dividend under `assumed_pay_date` with its assumed date, and the lag used
   under `pay_lag` (rule, sessions and the number of records it came from).
   Both fields are absent when nothing was assumed, so a gate without such a
   dividend keeps the same measurement bytes and data digest. Like the action
   clock, it is an assumption, not a measured fact.
5. **Benchmark self-check** (`backtest.TrackBenchmark`). The engine holds the
   benchmark asset at full weight on an unlevered book with the declared
   balance, account and base cost. From the first close with a position to the
   last session, its growth must match the declared benchmark reference within
   the cost it paid as a share of the balance plus a slack of 0.5%. The slack
   covers dividends, which the engine pays as cash on the pay date while the
   adjusted-close reference reinvests them on the ex-date. Over decades, or
   after a large special dividend, that wait alone can exceed the slack. A run
   with such a gap is compared again with a reference that also holds each
   dividend as cash until it is paid, and the tracking result records the share
   of the gap that this explains as `dividend_wait`. A failure means the book
   and the reference measure the asset differently, as gate runs before #152
   did.

If any check fails, the command stops before declaring anything, so no
attempt enters the family. Otherwise the declaration records the computed
`Coverage` (every bar and every action covered), `Availability: true`,
`PublicationRule`, `DailyReturnBound` and `Measurement`: the action review
per asset (pages, splits and dividends in the calendar, duplicates, rule
clocks, excluded and refused records, assumed pay dates and the lag used)
and the benchmark tracking result. Its
`DataSHA256` hashes the rule, read clock, calendar, original stored bars and
the derived actions and the dated cash rates with their clocks. The cash
reference is the dated T-bill accrual, which the engine also pays on idle
cash; gates declared before #157 used a zero-rate cash scenario. The output also lists the coverage counts, how many bars
took the rule clock or kept their receipt, the measurement and any failed
attempt. Since #160 it also names the `bar_source`, `action_source` and
`pay_date_rule`, and for Tiingo bars counts the `single_source` bars before
2011-01-03. The command refuses to run again once the experiment has registered
attempts; evaluate it instead.

When a candidate reads an [RTDSM series](strategy-specs.md#economic-data-rtdsm-vintages),
the command reads from the backfill store, at the declared read clock, every
vintage of that series known at a decision clock from the first decision
session to the last session. The first decision session is `Calendar[0]`, or
`Calendar[warmup]` under backtest-gate-v3. It refuses the gate when that first
decision comes before the rule knows any vintage of the series (PCPI's first
vintage, 1998-11, is known from 1998-12-01), and when any needed vintage was
not retained by the read clock. The vintages join `DataSHA256`, and
`Measurement.Macro` records, per series, the rule, the first and last vintage,
the vintage count and the SHA-256 of each retained workbook response they came
from. Gates whose candidates read no RTDSM series keep their digest and
measurement bytes.

When a candidate reads [`cash_rate`](strategy-specs.md#cash-rate), the
strategies read the same rule-applied cash series the engine pays, served by
each rate's clock. The command starts that series early enough that the first
decision session already knows as many rates as the largest window reads (252
for `mean(cash_rate, 252)`), instead of 31 days before the first session.
Because the series is already part of `DataSHA256`, the digest covers every
rate a decision can read, and `cash_rates` in the output counts the longer
series. The command refuses the gate when the retained series holds too few
rates before the first decision, and when the last session's decision knows no
rate within 10 days. Gates whose candidates read no cash rate keep the 31-day lead and their
digest.

### Evaluation checks added in #156

Evaluation adds these checks only for a declaration that carries the new
fields, so v1 and v2 declarations made earlier replay to the same decision
(`TestGateV1AndV2DecisionsReplayUnchanged` holds them to a golden file):

- `source_actions` and `benchmark_self_check` restate the frozen measurement.
- `fold_N/<candidate>/<role>/daily_return_bound` fails any train, test or
  stress run with a one-day return whose magnitude exceeds
  `daily_return_bound`. Its reason names the first such date, for example
  `one_day_return_beyond_declared_bound_on_2025-12-05`. A split the book did
  not apply shows up this way.

Each registered run keeps its diagnostics with its outcome; see
[strategy trials](strategy-trials.md).

### backtest-gate-v3: pooled alpha

Owner decision 1 of 2026-12-03 sets what a v3 pass certifies: alpha over a
benchmark declared in advance, on one pooled record of total returns over the
dated T-bill rate, at 5% across the programme's hypothesis budget. v1 and v2
declarations keep their tags and decisions; the golden replay test still holds
them.

**Declaration.** Only `programme --action run` declares a v3 gate. It builds
the walk-forward input from the [programme registry](research-programme.md):

```json
"policy": "backtest-gate-v3",
"benchmark": "declared",
"pooled": {
  "warmup": 210,
  "lag": 5,
  "k": 8,
  "benchmark": {
    "name": "equal-weight-five",
    "components": [{"asset": "<SPY id>", "weight": "0.2"}, {"asset": "<EFA id>", "weight": "0.2"}],
    "rebalance": "monthly"
  }
}
```

- `warmup` is the number of calendar sessions read only as history. Every
  session after it is scored; at least 252 must remain.
- `lag` is the Newey-West lag in sessions, from 0 to 252.
- `k` is the programme's hypothesis budget, from the registry. The test's
  level is 0.05/K.
- `benchmark` lists 1 to 32 distinct retained assets with positive decimal
  weights that sum to exactly 1. `rebalance` is `monthly` (weights reset at
  the close before each calendar month's first session, matching the
  expression `cadence: monthly` rule) or `none` (buy and hold). One component
  with weight 1 is a single-asset benchmark. The components are read, checked
  for coverage and actions, and bound into `DataSHA256` like the strategy's
  assets.

The command builds the benchmark's daily total return from the components'
adjusted closes (`backtest.CompositeReturns`) and stores it in the
declaration's `SPY` reference under the benchmark's name. It runs the
[benchmark self-check](#walk-forward-from-retained-backfill-bars) on every
component and records them in `Measurement.Components`. It requires dated
cash (`cash_series`). The benchmark is fixed before any trial runs; nothing in
the evaluator chooses or switches it on realised beta. `strategy-gate`
refuses v3 for both `declare` and `walk-forward`, so a v3 benchmark, cash
series or K is never typed in. `evaluate` still reads every retained v3 gate.

The declaration also records `Power`, computed before any trial runs from
the scored session count N and K, with the normal approximation:

    power(AR) = Φ(AR · √(N/252) − z(1 − 0.05/K))

AR is the true appraisal ratio: annual alpha over annual residual volatility.
`appraisal_0_3` and `appraisal_1_0` are the power at AR = 0.3 and 1.0. At
K = 8 the critical value is z(0.99375) = 2.4977. N = 4,763 (2008-2026) gives
11.6% and 96.8%; N = 2,520 (ten years) gives 6.1% and 74.7%. Evaluation
refuses a declaration whose power record does not match its N and K.

v3 scores fixed, pre-declared rules. Every library and expression candidate
is one. Train/test splitting would apply only to a fitted candidate, and none
exists, so a v3 declaration of a runtime-model or probe spec is refused.

**Runs.** Each candidate runs twice through the engine from
`Calendar[warmup]` to the last session, with the warm-up sessions visible as
history: `<experiment>-<candidate>-pooled` at base cost and
`<experiment>-<candidate>-stress` at stress cost. The run layout is
`pooled-v1`, and each run's config binds the warm-up and a manifest of its
scored sessions.

**Test.** For a run with daily total returns s_t, the benchmark's b_t and the
cash return c_t, regress y_t = s_t − c_t on x_t = b_t − c_t with an intercept.
The Newey-West (Bartlett) covariance with the declared lag L gives the
intercept's standard error:

    S = Σ_t e_t² z_t z_tᵀ + Σ_{l=1..L} (1 − l/(L+1)) Σ_{t>l} e_t e_{t−l} (z_t z_{t−l}ᵀ + z_{t−l} z_tᵀ)
    V = n/(n−2) · (ZᵀZ)⁻¹ S (ZᵀZ)⁻¹,   t = α / √V₀₀,   z_t = (1, x_t)

The one significance test is one-sided: the base candidate's base-cost t must
be at least z(1 − 0.05/K).

**Checks.** Every check is a hard AND:

- `evidence_class`, `source_coverage`, `source_actions`,
  `benchmark_self_check` (every component), `minimum_plan_clock/<candidate>`
  and `point_in_time`, as in v1 and v2;
- for each candidate and role (`pooled`, `stress`):
  `<candidate>/<role>/completed`, `/declaration` (version, data identity,
  warm-up and scored sessions), `/engine_settings`, `/minimum_plan`,
  `/dates` (every post-warm-up session retained) and `/daily_return_bound`;
  `<candidate>/stress/harsher_cost`; a run whose config cannot be read fails
  `/config_integrity`, and one whose cash or benchmark return is missing
  fails `/statistics_integrity`;
- `pooled_alpha`: the base candidate's base-cost alpha t is at least the
  critical value;
- `cost_stress`: the base candidate's alpha at stress cost is above zero;
- `neighbour_sensitivity`: every neighbour's alpha at base cost is above
  zero, the sign a passing base alpha has;
- `minimum`: the base candidate's frozen minimum trade plan fits the
  incubation budget, 5% of the declared balance. A new gate that would fail
  this check is refused before any trial is registered.

The cost and neighbour rules are robustness checks on the point estimate, not
further significance tests. Requiring a significant t at stress cost or for
each neighbour would test the same hypothesis several times at the full
level. That spends the alpha budget more than once and cuts power below the
declared figures. A sign check still fails an edge that costs or a nearby
parameter erase. Under v1 two-thirds of the neighbour fold tests had to beat
cash; v3 has one record per neighbour, so every neighbour must agree. These
rules were chosen before any v3 run on real data.

**Diagnostics.** Each run with a usable record gets a diagnostic with its
annualised alpha (252 × the intercept), beta, t and session count, and its
compound excess over cash and over the benchmark. The base run is also split
into calendar years, each with its own alpha, beta and t. These sub-periods
take the place of folds and are reported only, never checked. DSR and PBO are
not computed under v3.

**Null test.** `TestPooledAlphaFalsePassRateIsNearTheDeclaredLevel`
simulates 20,000 strategies with zero true alpha over 2,520 sessions: beta
0.8, benchmark volatility that doubles for 50 sessions of every 250, AR(1)
residuals with coefficient 0.05, lag 5. The false-pass rate was 5.4% at
K = 1 (level 5%) and 0.675% at K = 8 (level 0.625%). With residual
autocorrelation of 0.2 and the same lag over 1,000 sessions, the rate rises to
5.5–6% and 0.7–1.0%, because the Bartlett kernel underestimates the variance.
Choose a lag that covers the residuals' dependence.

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
Coverage is computed with `backtest.GateActions`: the input has no retained
provider pages, so action coverage is incomplete.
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
