# Paper trade proposals

`tradeproposal.Evaluate(at, proposal, evidence, quote)` decides whether a
strategy's entry is still open for consideration at `at`. The decision keeps
the four inputs by value, a status and the first reason. Replaying those
inputs requires no clock, model, price history or assessed return.

An `eligible` result grants no capital, admission, qualification or execution
authority. This package has no connection to accounts, providers or storage.
It leaves existing gates, trials and protective exits unchanged.

## What the caller supplies

Use version `paper-trade-proposal-v1`. Pin the opportunity ID, strategy ID
and version, venue, instrument and side. The strategy evidence must match
that entire identity and the proposal's evidence ID, and explicitly support
entry. The quote must match the venue, instrument and side. The caller owns
source retention, immutable IDs and selection of the latest known terms.
The check cannot detect a newer quote that the caller omitted.

Use integer microdollars per unit ($1 = 1,000,000) and a positive quantity
of at most 1,000,000 units. `Quantity.Units` holds the whole part and
`Quantity.Nanos` holds billionths of a share from 0 through 999,999,999.
For example, 0.125 shares uses zero units and 125,000,000 nanos.
Kalshi requires whole contracts with zero nanos. The caller supplies a tradable market, the bid and
ask on the selected side, and whole units displayed at that ask.

| Venue | Side | Unit | Valid price |
| --- | --- | --- | --- |
| `alpaca_paper` | `buy` | share | 1 through 100,000,000 whole cents, multiplied by 10,000 |
| `kalshi_sim` | `yes` or `no` | contract of that outcome | 1 through 999,999 microdollars |

For Kalshi, derive the ask from the opposite outcome's bid as described in
[Kalshi simulation](kalshi-simulation.md). Stock proposals use the fractional precision of
the [capital distributor](portfolio-gates-and-risk.md) and cent prices.
The separate [whole-share fill simulator](paper-fill-method.md) cannot
accept fractional orders. The allocator must check minimum order value
and broker eligibility before funding.
A [post-only Kalshi proposal](kalshi-portfolio-routing.md) uses
`MaxPriceMicros` as its bid. It must stay strictly below the ask.
The entire request must fit at the displayed ask. This check does not
simulate fees, slippage, partial fills or later liquidity.

## When the opportunity expires

Entry starts at `ProposedAt` and ends just before `ExpiresAt`. Both evidence
and quote need an observation time and an availability time in that order,
with equality allowed. Evidence must have been available by proposal time.
The quote can refresh through the decision instant. Measure age from
observation, even for delayed deliveries. Both age limits must be positive.
An observation exactly at its age limit still qualifies.

The plan names the thesis and sets a bid threshold below the minimum
entry price. A bid at or below the threshold invalidates the entry. The
plan also sets a mandatory exit deadline after the entry window closes.
The check records these rules for later review and cannot enforce an exit.

| Status | Meaning |
| --- | --- |
| `eligible` | `actionable` requires an ask within both inclusive bounds or a valid post-only bid, plus all other checks. |
| `expired` | `entry_expired` applies at the exact deadline and later, even with a fresh quote. |
| `rejected` | The proposal or evidence conflicts with the rules. Examples include `unsupported_side`, `invalid_exit_plan`, `evidence_identity_conflict`, `thesis_invalidated` and `price_outside_bounds`. |
| `unavailable` | The check lacks usable inputs. Examples include `future_evidence`, `stale_quote`, `market_unavailable` and `insufficient_depth`. |

For example, a synthetic NO proposal capped at 420,124 microdollars can
pass at that ask one nanosecond before expiry. An ask of 420,125 fails the
price check. At expiry even the original ask cannot revive the proposal.

Run `mise exec -- go test ./internal/tradeproposal` for synthetic stock,
YES and NO replays. These fixtures supply no performance evidence.
