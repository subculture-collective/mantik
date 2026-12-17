# Reviewing one paper position

`internal/positionreview.Review` evaluates a snapshot at a supplied time.
It has no model, allocator, clock, storage or venue client. It cannot place
an order, reserve cash, grant exposure or change the independent safety
workers. A recommendation carries no qualification or performance credit.

## Inputs for replay

Keep the original plan version and thesis reference with the position. The
version must identify the exact market, side, stop, optional target,
exit deadline, evidence age limits and discretionary terms. Zero
`TargetMicros` leaves the profit target unset. Preserve the proposal's
absolute `ExitBy` when supplied. A positive `MaxHolding` can also limit
time from the first fill. At least one deadline is required. Supply the same plan by
value on every review. A partial fill never resets the first fill time.

Use the same units for cumulative fills, pending exits, trims and results.
One stock share is `StockUnitsPerShare` (1,000,000,000) units. For example,
a fill of 0.125 shares contributes 125,000,000 units. Kalshi uses whole
contracts. Reject unrepresentable quantities before review. Count only
the outstanding **unfilled** part of working exits in `PendingExit`. Never
count an unfilled entry. The most a review can newly close is
`Entered - Exited - PendingExit`. Negative or inconsistent balances, a
mismatched plan, invalid fill times and an empty position yield
`unavailable`. The caller owns fill reconciliation, durable evidence and
the binding between the plan version and its original terms.

Each bid or signal needs a source ID and an observation strictly after the
first fill. The observation must be available by review time and cannot
postdate its availability. Age runs from observation, including the exact
maximum age. The bid must match the plan's market and side. A signal must
match both the original thesis and the plan version. Its state records the
result of checking that thesis against evidence. Free-form model text is
not a signal.

## Decisions in order

1. Keep a previously triggered protection until the position closes. For
   simultaneous new triggers, the first applicable reason wins in this order.
   - `holding_deadline` at the earliest applicable deadline or later.
   - `stop_loss` at or below the stop bid.
   - `profit_target` at or above the target bid.
   - `thesis_invalidated` on a current `invalidated` signal.
2. Carry the returned `Protection` into the next snapshot's `Triggered`
   field. A due exit remains visible even if all units are pending or no
   current bid exists. In either case the action is `unavailable` with zero
   quantity. With a current bid and uncovered units, protection calls for
   `exit` of those units. A later price recovery cannot clear the trigger.
3. Otherwise require a current bid and a current signal. Missing, stale,
   future or unrecognized evidence yields `unavailable`. A `weakened`
   thesis calls for `reduce` up to the plan's cumulative trim quantity.
   Subtract completed and pending exits from the trim and cap it at the
   uncovered units. Hold if already covered. Abstain if the plan omits
   a positive trim size.
4. An `intact` thesis calls for `hold` unless the bid reaches the optional
   allocation threshold and no exit is outstanding. The threshold must
   exceed the stop and stay below any configured target. Zero disables it. The resulting
   `request_allocation` always carries **zero units**. Any increase requires
   a fresh portfolio decision and the usual independent safety checks.

For example, if a synthetic position has eight units bought, one unit
sold and two still offered, five units remain free. A four-unit cumulative
trim calls for one more unit. A stop calls for five. Once the outstanding
exits cover all seven held units, another review requests zero.

## Venue limits

Prices are integer microdollars. The reviewer consumes a bid supplied by
the caller and never constructs one from a last trade, midpoint or opposite
outcome. Withhold the bid if the venue cannot provide a usable observation.
A bid alone makes no promise about depth, fill price or execution.

- `stock` accepts fractional long shares and positive whole-cent bids
  (10,000 microdollars per cent). The
  [stock safety path](owned-allocation-comparisons.md#protective-exits)
  retains its own timers, quote ordering, execution and replacement rules.
- `kalshi` accepts whole `yes` or `no` contracts and the held outcome's own
  bid strictly between zero and one dollar. The
  [simulator](kalshi-simulation.md#fill-policy) checks market status,
  close time, depth, fees and settlement. A settled payout is never a bid.

Run `GOMAXPROCS=4 mise exec -- go test ./internal/positionreview` for
synthetic replay, trigger precedence, evidence and quantity checks.
