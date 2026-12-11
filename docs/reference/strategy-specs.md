# Typed strategy specifications

`internal/strategy/spec` compiles a reviewed expression tree into the same
`strategy.Strategy` interface used by the daily engine. A definition contains
one numeric `score` tree or one reviewed `library` recipe, a name, gross limit,
long-only choice and whether to restrict ranks to the point-in-time universe.
It cannot name functions, run code, acquire data, read clocks or place orders.

Example, holding positive one-month momentum names in the declared universe:

```json
{
  "name": "positive-month-return",
  "gross": 0.7,
  "long_only": true,
  "universe": true,
  "score": {
    "op": "return",
    "window": 21,
    "args": [{"op": "field", "field": "close"}]
  }
}
```

## Cadence, selection and fixed weights

Four optional fields change when and how an expression re-targets. Each is
left out of the definition's JSON when unset, so definitions written before
they existed keep their hashes and strategy IDs.

| Field | Values | Effect |
| --- | --- | --- |
| `cadence` | `daily` (the default; stored as unset), `weekly`, `monthly` | Re-target only on the first decision of each ISO week or calendar month of the decision date, the same rule as library recipes. Other decisions hold positions (`KeepPositions`). A held asset that has left the view forces a re-target. |
| `top` | 1–1,000, needs `long_only` | Select the `top` highest-scoring assets and give each score 1, instead of using the scores as weights. Ties go to the lower asset ID; assets without a score are not ranked. It holds only long positions, so it needs `long_only: true`. |
| `rank_band` | 1–1,000, needs `top` | An asset selected at the previous re-target stays selected while it ranks within `top + rank_band`. The other places go to the best-ranked remaining assets. |
| `fixed_weight` | (0, `gross`] | Each asset's target is its score times `fixed_weight`, with no normalisation across assets. The rest of the book stays in cash. If the absolute targets would exceed `gross`, all of them are scaled down to `gross`. |

A definition with a cadence or rank band carries its state in the decision:
the period of its last re-target and, with a rank band, the assets it
selected. Library definitions cannot use these fields.

Example, the five-asset trend filter of programme hypothesis 3: one fifth of
equity in each asset whose close is above its 210-session mean, re-targeted
monthly, the rest in cash:

```json
{
  "name": "trend5-sma210",
  "gross": 1,
  "long_only": true,
  "universe": false,
  "cadence": "monthly",
  "fixed_weight": 0.2,
  "score": {"op": "where", "args": [
    {"op": "gt", "args": [
      {"op": "field", "field": "close"},
      {"op": "mean", "window": 210, "args": [{"op": "field", "field": "close"}]}]},
    {"op": "const", "value": 1},
    {"op": "const", "value": 0}]}
}
```

`Parse` rejects unknown JSON fields, trailing content and inputs over 64 KiB.
`Compile` rejects unknown operators, wrong arity/fields/types, cyclic trees,
forward/zero lags, invalid windows, nonfinite or excessive constants and
excessive cost. Compilation copies the tree. `Spec()` also returns independent
metadata, preventing caller edits from changing the executable definition.

## Reviewed vocabulary

| Operator | Inputs | Output and semantics |
| --- | --- | --- |
| `const` | finite `value`, absolute value ≤ 1,000,000 | Numeric constant. |
| `field` | `field`: open, high, low, close, volume | Adjusted view value at the indexed session. |
| `lag` | one numeric argument, positive `window` | That argument from earlier sessions only. |
| `return` | one numeric argument, positive `window` | Current / lagged value − 1; zero denominator is unavailable. |
| `mean`, `std` | one numeric argument, window ≥ 2 | Rolling mean/population deviation, including current session. |
| `rank` | one numeric argument | Cross-sectional average rank divided by available count, within eligible configured assets. |
| `abs`, `sign` | one numeric argument | Absolute value or −1/0/1. |
| `add`, `sub`, `mul`, `div` | two numeric arguments | Arithmetic; division by zero is unavailable. |
| `gt`, `lt` | two numeric arguments | Boolean comparison. |
| `where` | boolean condition, two numeric branches | Only the selected branch is evaluated. |
| `option_iv`, `option_delta` | no arguments | Mean of available estimates in that underlying's declared indicative chain. |
| `next_session` | `field`: `trading_day_of_month` or `trading_day_of_month_from_end` | The trading day of its calendar month of the session the decision fills in, counted from the start or from the end (1 is the first or the last session). From the exchange calendar; see [trading calendar](#trading-calendar). |
| `macro` | `field`: `EMPLOY`, `IPT` or `PCPI` | The series' latest observation in the RTDSM vintage known at the decision time. History offsets count months within that one vintage. See [economic data](#economic-data-rtdsm-vintages). |
| `cash_rate` | no arguments or field | The newest rate of the run's cash-rate series known at the decision time, in percent per year as published. History offsets count observations. A read the series cannot serve refuses the decision. See [cash rate](#cash-rate). |

The root must be numeric. Option terms read the current snapshot only; applying
history offsets to them produces unavailable values, not a fabricated historical
chain. A library definition delegates to the reviewed library's scheduling,
side, universe and turnover policy; its gross must match the library config.
It cannot also contain an expression or override the library's side/universe.

The vocabulary starts from qlib's `Ref`, `Mean`, `Std`, `Rank` and Alpha158 price
features. Semantics and scope are explicit Mantik choices; arbitrary qlib strings,
Python execution and the full Alpha158 feature set are not accepted.
Reference: [`microsoft/qlib`, MIT, commit `54355232463878d2eebb91fe0ee5fa7fa1f5976c`,
`qlib/data/ops.py`](https://github.com/microsoft/qlib/blob/54355232463878d2eebb91fe0ee5fa7fa1f5976c/qlib/data/ops.py).

## Trading calendar

`next_session` reads the NYSE calendar in
[`internal/exchangecalendar`](../../internal/exchangecalendar/calendar.go), not
the bars. Its session is the first exchange session whose 09:30 New York open
is after the decision time. That is the session at whose open the engine fills
the decision: for the engine's 16:30 decision on session D, the next session.
A history offset counts exchange sessions back from it, so
`lag(next_session, 1)` is session D itself. Values are the same for every
asset.

| Field | Value |
| --- | --- |
| `trading_day_of_month` | 1 on the month's first session, 2 on its second, and so on |
| `trading_day_of_month_from_end` | 1 on the month's last session, 2 on the one before, and so on |

**Why this is not lookahead.** The exchange publishes its holiday schedule
years ahead, so on any session it is already known whether the next session
is the month's last or the next month's first. No field reads a price, a
volume or whether a bar exists. A decision sees the same values whatever its
bars say, including under the 20:15 publication rule, where a 16:30 decision
on D sees bars only through D-1.

**Unscheduled closures.** Closures for a national day of mourning, a storm or
September 2001 were not known years ahead. The calendar counts each one only
from its own date, though most were announced one to six days earlier. A
decision before that date describes the session the calendar then expected;
the engine fills it at the next session that opens. From 1993 this matters
twice for a turn-of-month rule:

- On 2012-10-25 and 26 the calendar expected October 29 and 30 to open.
  Hurricane Sandy closed the exchange on both days, which made October 26 the
  month's second-to-last session and October 31 its last. A rule holding the
  last session missed October 31; one holding the last two also missed
  October 26.
- On 1994-04-26 the calendar expected the 27th, then the month's third session
  from the end. The exchange closed that day for President Nixon's funeral, as
  announced a few days before. A rule holding the last two sessions missed
  April 28. A rule holding only the last session did not, because it decided
  again on the 28th, once the closure had happened.

For rules holding the last one or two sessions and the first two or three,
no other decision from 1993 to 2026 differs from one made with the closures
known in advance.

The calendar is checked from 1993-01-01 against published yearly session
counts and SPY's 8,521 sessions from 1993-01-29 to 2026-12-04. Earlier dates
are unavailable. A definition that uses `next_session` binds the calendar's
version (`nyse-sessions-v1`) into its strategy version, so a corrected
calendar gives a new strategy ID. Definitions without it keep their IDs.

### Which returns a position earns

The engine decides at 16:30 New York on session D and fills at the next
session's open. A target therefore first earns that next session's
open-to-open return: from its open to its close, then overnight to the
following open, where the next decision fills. A rule that wants to hold a
session's trading hours selects it with `next_session`.

Example: hold the asset on the last trading day of the month and the first
three of the next, and nothing otherwise (Lakonishok and Smidt's
turn-of-month window, days −1 to +3):

```json
{
  "name": "turn-of-month",
  "gross": 1,
  "long_only": true,
  "score": {"op": "where", "args": [
    {"op": "lt", "args": [
      {"op": "next_session", "field": "trading_day_of_month_from_end"},
      {"op": "const", "value": 1.5}]},
    {"op": "const", "value": 1},
    {"op": "where", "args": [
      {"op": "lt", "args": [
        {"op": "next_session", "field": "trading_day_of_month"},
        {"op": "const", "value": 3.5}]},
      {"op": "const", "value": 1},
      {"op": "const", "value": 0}]}]}
}
```

It buys on the second-to-last session's decision, filling at the open of day
−1, and sells on day +3's decision, filling at the open of day +4. It earns
SPY's move from the open of day −1 to the open of day +4. Lakonishok and Smidt
measured close to close: from the close of day −2 to the close of day +3. Both
cover the trading hours of the same four sessions and the three nights
between them. The engine's window leaves out the night before day −1 and adds
the night after day +3. The engine cannot fill at a close, so this one-night
shift is the closest it gets. The tests in
[`calendar_test.go`](../../internal/strategy/spec/calendar_test.go) check the
held sessions, the fills and the open-to-open return on synthetic bars.

## Economic data (RTDSM vintages)

`macro` reads one of the [RTDSM](rtdsm.md) series accepted by owner decision
22, as retained by `rtdsm-fetch`:

```json
{"op": "macro", "field": "PCPI"}
```

At each decision the view holds, for each series the definition reads, the one
vintage known at the decision time under
`philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`: a vintage dated month M
is known from 09:30 New York on the first NYSE session of month M+1. So the
engine's 16:30 decision on that session sees vintage M, and every decision
before it sees vintage M−1.

- Offset 0 is the vintage's latest observation, normally month M−1.
- Offset k is the observation k months earlier in the same vintage. `lag`,
  `return`, `mean` and `std` over a `macro` node therefore count months, and
  growth such as `return(macro PCPI, 12)` is computed within one vintage. A
  revision changes a past month's value only from its own vintage's clock.
- A month the vintage does not hold is unavailable, and so is every value of a
  series before the rule knows its first vintage. As with bars, an
  unavailable score gives no target.
- The value is the same for every asset.

A subtree that reads only `macro` series and constants adds nothing to the bar
warm-up, because its windows count months. A subtree that mixes bars and
`macro` keeps the bar lookback of its bar arguments: in `lag(div(macro PCPI,
close), 2)` the offset 2 reads the close two sessions back and the PCPI
observation two months back. Month lookback has the same 504 limit as bar
lookback, and the same 252 window limit applies.

A definition that reads `macro` declares the data kind
`rtdsm_vintage_employ`, `rtdsm_vintage_ipt` or `rtdsm_vintage_pcpi` for each
series it reads. The source must implement `strategy.MacroSource`; see
[strategy interface](strategy-interface.md#the-view). The definition binds the
rule ID into its strategy as the parameter `rtdsm_rule`, so a changed rule
gives a new strategy ID. The rule ID is longer than the 64 characters a
version may hold, so it is bound as a parameter, which the ID hashes in the
same way. Definitions without `macro` keep their IDs.

Example, the programme's inflation-regime rule: hold SPY in full unless
PCPI's 12-month growth is above its value 12 months earlier, re-targeted
monthly:

```json
{
  "name": "inflation-regime",
  "gross": 1,
  "long_only": false,
  "universe": false,
  "cadence": "monthly",
  "fixed_weight": 1,
  "score": {"op": "where", "args": [
    {"op": "gt", "args": [
      {"op": "return", "window": 12, "args": [{"op": "macro", "field": "PCPI"}]},
      {"op": "lag", "window": 12, "args": [
        {"op": "return", "window": 12, "args": [{"op": "macro", "field": "PCPI"}]}]}]},
    {"op": "const", "value": 0},
    {"op": "const", "value": 1}]}
}
```

Its warm-up is one bar. It reads PCPI observations 0 to 24 months back in
the vintage. The tests in
[`macro_test.go`](../../internal/strategy/spec/macro_test.go) use synthetic
vintages only. They check that a value is unseen before its vintage's clock
and seen from it, that offsets count months in one vintage, that mixed bar
and `macro` expressions evaluate, and that this example runs in the engine.

## Cash rate

`cash_rate` reads the run's [dated cash-rate series](cash-rates.md), the one
the engine pays on idle cash:

```json
{"op": "cash_rate"}
```

It takes no field. The run declares the series and its availability rule (a
walk-forward gate's `cash_series`), and the definition reads whichever series
and rule the run declares.

- Offset 0 is the newest-dated rate whose availability clock is at or before
  the decision time. Under the second-weekday rule, which the Board's
  `RIFSGFSM03_N.B` (`frb-h15-tb3-second-weekday-1700-ny-v1`) and the earlier
  `DTB3` (`fred-dtb3-second-weekday-1700-ny-v1`) share, the 16:30 decision on a
  Thursday reads the rate dated the Monday before at offset 0.
- Offset k is the k-th earlier rate known at the decision. Offsets count
  observations, not sessions or days: a date without a rate, such as a Federal
  Reserve holiday on which stocks trade, is skipped. `mean(cash_rate, 252)`
  averages the latest 252 observations.
- The value is the rate in percent per year as published and retained. For
  both series that is the discount rate, not the money-market yield the engine
  accrues: a retained `4.25` reads as 4.25.
- Every asset reads the same value.

A read refuses the decision, with an error that wraps
`marketdata.ErrCashRate`, when the series has no rate known at the decision,
when the newest known rate is more than 10 days older than the decision
(`marketdata.MaxCashRateAge`), or when the expression reads further back
than the known rates go. It never shortens a window or falls back to an older
rate. A refused read fails the run, unlike missing bars, which give no target:
for a rule whose one state is holding cash, no target would put it in that
state because of a gap in the data. A `where` branch that is not selected is
not read.

A subtree that reads only `cash_rate` and constants adds nothing to the bar
warm-up, because its windows count observations. Observation lookback has the
same 504 limit as bar lookback, and the same 252 window limit applies.
Outside a window `cash_rate` combines with other values, as in
`where(gt(close, cash_rate), 1, 0)`. A window (`lag`, `return`, `mean` or
`std`) over a subtree that reads `cash_rate` and any other data (bars, the
calendar, option data or `macro`) is refused. Bar sessions and rate
observations are both daily but follow different holiday calendars, so one
offset would pair a session with a rate of a different date. Windows over
bars and `macro` keep the rule above.

A definition that reads `cash_rate` declares the data kind
`cash_rates_dated`. The source must implement `strategy.CashRateSource`; see
[strategy interface](strategy-interface.md#the-view). The definition binds no
series or rule into its strategy ID: the run declares them, and a gate's
`DataSHA256` covers every rate a decision can read (see
[strategy gates](portfolio-gates-and-risk.md)). Definitions without
`cash_rate` keep their IDs.

Example, the shape of programme hypothesis 8 (#205): hold SPY in full unless
the rate is above its mean over the latest 252 observations, and otherwise
hold nothing, so the sleeve's cash earns the rate:

```json
{
  "name": "tbill-filter",
  "gross": 1,
  "long_only": false,
  "universe": false,
  "fixed_weight": 1,
  "score": {"op": "where", "args": [
    {"op": "gt", "args": [
      {"op": "cash_rate"},
      {"op": "mean", "window": 252, "args": [{"op": "cash_rate"}]}]},
    {"op": "const", "value": 0},
    {"op": "const", "value": 1}]}
}
```

Its warm-up is one bar, and each decision reads 252 observations
(`Compiled.CashRateObservations`). The tests in
[`cash_test.go`](../../internal/strategy/spec/cash_test.go) use synthetic
rates with an invented series and rule. They check the decision clock, that
offsets skip dates without a rate, that the value is the published percent,
the refusals, and that this example runs in the engine.

## Bounds and missing data

Maximums: 64 nodes, depth 12, window 252 sessions, total inferred lookback 504
sessions, and 200,000 evaluation steps. Compilation also checks a per-asset
work estimate against 200,000 divided by the number of assets the strategy
will see. `Compile` and `Parse` assume the 1,000-asset maximum, which allows
200 units per asset. `CompileFor(definition, assets)` uses the run's actual
count: walk-forward gates pass their declared asset count, and incubation
passes its listed assets unless the definition reads the universe. A
`mean(close, 200)` costs 400 units, so it compiles for up to 500 assets but not
under `Compile`. The count is not part of the strategy's identity; `Decide`
refuses any view whose asset count times the per-asset cost exceeds 200,000.
Runtime counting includes cached lookups and cross-sectional operations.
Each rank node/offset evaluates and sorts the cross-section once, assigns
average ranks to ties, and caches every asset's result (including unavailable
values). This supports ordinary ranks over the full 1,000-asset view without
repeated quadratic scans; the 200,000-step budget remains enforced.

Warm-up is inferred from the expression. Evaluation copies only the required
recent bars. The builder rejects future source observations, action clocks,
universe references and chain clocks. Missing, invalid, zero-denominator or
nonfinite intermediate values stay unavailable; only a `cash_rate` read that
the series cannot serve refuses instead. Rankings exclude unavailable
values. LongOnly clips negative scores to zero; otherwise scores can be signed.
Without `top` or `fixed_weight`, finite scores normalize to the declared
absolute gross, with weights truncated toward zero at 12 decimals. Fixed
weights read the score, weight and gross at their shortest decimal form and
use exact arithmetic, so a declared `0.3` gives exactly `0.300000000000`. No available nonzero scores means zero targets.

Operator version `typed-expr-v2` records this rank evaluation behavior.
`Spec.ID()` includes the complete normalized definition's SHA-256, operator
version, inferred warm-up and required data kinds. Library-backed definitions
also bind the library code version. Changing a literal, operator, window,
policy or library parameter changes the identity. Identical inputs run through
the ordinary engine and use its next-session fills and account rules.

`go test ./internal/strategy/spec ./internal/engine` checks typed evaluation,
missing data, parser/type/work bounds, cycles, immutable identities, a compiled
strategy running in the engine, and the no-rebalance contract.
`TestExistingDefinitionIDsAreUnchanged` pins the IDs of definitions written
before the optional fields, including the recorded sector momentum base
candidate, and checks that each new field changes the ID when set. These are
mechanics tests, not backtest-gate decisions or qualification evidence.
