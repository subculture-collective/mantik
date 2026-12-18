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

## Durable paper reviews

`service.ReviewPaperPosition` records one opportunity in
`mantik_position_reviews` (schema 151). This internal API starts no worker,
submits no orders and grants no permission to trade. It has no dependency
on a model, outcome evaluation or a running allocator.

1. Before reservation, supply version zero and a tick at the proposal
   decision time. The service repeats the [proposal check](trade-proposals.md)
   and freezes the decision, book, sleeve, allocation reference and plan.
   The market, held side, thesis, stop and absolute deadline must agree.
   The entry client ID commits to these terms. A caller cannot attach an
   inferred plan to an old trade. An allocation reference binds evidence
   only. The normal entry path still owns funding and admission.
2. Supply the number of committed records on each subsequent call. The
   service locks the same book row as its writers and replays the journal
   against the book. A tick can supply a new held-side quote, an updated
   thesis signal, or just a clock for new fills, releases and due deadlines.
   The service retains the last quote and signal with their original clocks.
   A stale bid cannot price an exit. A deadline still triggers without one.
3. On restart, `ReconcilePaperPositions` discovers bindings and checks
   for missed effects and timers at the supplied time. A repeated idle pass
   writes nothing. `NextReview` is the earlier of the absolute deadline
   and the first fill plus the holding limit. Zero means there is no timer
   left. A triggered position still needs price and fill events until closed.
4. Read the journal with `ReviewPosition` and a nil reviewer after a lost
   response. Each accepted reduction has a deterministic client ID and
   appears in the same row as the review. Count it against pending quantity
   immediately, including before a reservation is visible. Use the original
   ID for recovery. Only an authenticated fill or terminal record consumes
   or releases its balance. A request is neither a venue acknowledgement
   nor proof of execution.

Stock evidence comes from the capped book's reserved and bound client IDs.
The review checks the original allocation, sleeve, strategy, symbol, exact
quantity and entry terms. It uses the sleeve's available shares and
`account.CheckReservedOrder` for a reduce-only sell. Provide marks for
other holdings when needed by that check. A refusal records `Deferred`
without adding pending quantity. A fresh event can retry protection.

For Kalshi, the service replays the paper book and checks the selected
sleeve's owned contracts with the simulator's sale guard. Taker execution
ends the unfilled balance even when it filled no contracts. For a
[funded maker entry](kalshi-portfolio-routing.md), only a matched print
recorded by the simulator adds inventory. A resting intent, complementary
outcome or settlement cannot stand in for a fill. Exits use takers.

A new price may lead to `request_allocation` with zero units. Any new
exposure needs a separate approved entry. Closure cannot reopen the
original opportunity. Existing supervisors, trading permissions, observation
windows and qualification rules stay unchanged.

Run `GOMAXPROCS=4 mise exec -- go test ./internal/service -run 'Test(PositionReviewBooks|ReviewRejectsChangedTermsAndUnrelatedEffects|ReviewThesisAndPendingProtection)'`
for synthetic replay. `make test-integration` runs the book lifecycle against
disposable PostgreSQL.
