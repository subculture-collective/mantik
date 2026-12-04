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
| `top` | 1–1,000 | Select the `top` highest-scoring assets and give each score 1, instead of using the scores as weights. Ties go to the lower asset ID; assets without a score are not ranked. `long_only` has no effect on the selection. |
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
nonfinite intermediate values stay unavailable. Rankings exclude unavailable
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
