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
`Entered - Exited - Settled - PendingExit`. Only Kalshi uses `Settled`. Negative or inconsistent balances, a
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

## Native thesis reassessment

`service.protectPortfolioTheses` is an opt-in extension of the normal
protection pass. It reads only retained records and cannot authorize an entry,
increase an allocation or change the frozen plan. Its conclusions are added
only when their evidence is newer than the latest fill and than every earlier
signal in the position journal. Repeated evidence is ignored, so it cannot
block a later fresh stop quote.

For a stock position, the pass considers only a newer finalized paper decision
that replays under the same receiver, strategy ID, strategy version and symbol
as the retained entry. A current `entry_candidate` affirms the thesis. A
replayed `price_at_or_below_stop` conclusion invalidates it. Silence,
unrelated decisions, stale source data and ordinary abstentions carry no
position instruction.

For a Kalshi longshot, the pass reruns the registered rule from a retained
market, order-book and event snapshot. It temporarily removes the held market
from its local sleeve view to avoid confusing `position_held` with a thesis
result. The same side is intact, an opposite-side recommendation invalidates
the thesis, and `no_longshot` weakens it for the plan's existing cumulative
trim rule. Missing data, stale data, a closed market, a one-sided book and a
fee margin that merely changed are not exit signals. The journal records the
retained source hashes, rather than a new clock-generated identity.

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

For [funded stock entries](stock-supervisor.md#cancellation-and-covered-sales),
a stop bid or invalidated thesis observed after the decision can trigger
cancellation before any fill. The reviewer retains the trigger with zero
inventory. A late activity can arrive out of execution order. Receipt
times stay ordered and the holding clock starts at the earliest fill.
The supervisor delivers retained requests separately from review.

For Kalshi, the service replays the paper book and checks the selected
sleeve's owned contracts with the simulator's sale guard. Taker execution
ends the unfilled balance even when it filled no contracts. For a
[funded maker entry](kalshi-portfolio-routing.md), only a matched print
recorded by the simulator adds inventory. A resting intent, complementary
outcome or settlement cannot stand in for a fill. Exits use takers.
[DeliverKalshiReductions](kalshi-portfolio-routing.md#deliver-a-protective-sale)
delivers retained requests separately. On settlement the review records the
official source, clears pending exits and counts all remaining contracts in
`Settled`. Only sales increase `Exited`. Budget feedback excludes positions
closed by settlement.

A new price may lead to `request_allocation` with zero units. Any new
exposure needs a separate approved entry. Closure cannot reopen the
original opportunity. Existing supervisors, trading permissions, observation
windows and qualification rules stay unchanged.

Run `GOMAXPROCS=4 mise exec -- go test ./internal/service -run 'Test(PositionReviewBooks|ReviewRejectsChangedTermsAndUnrelatedEffects|ReviewThesisAndPendingProtection)'`
for synthetic replay. `make test-integration` runs the book lifecycle against
disposable PostgreSQL.

## Reviewing future entry budgets

`service.ReviewPaperBudget` is a read-only replay for one strategy version,
venue, book and sleeve. Supply the review clock, a frozen `FeedbackPolicy`,
the detached owner book, the complete position histories and the original
[allocation rows](portfolio-allocation.md) keyed by each binding's allocation
reference. The caller retains these inputs and owns their completeness,
authenticity and the original policy declaration. The function starts no
worker and writes no decisions.

The policy needs an ID, declaration time, scope, current and reduced entry
caps, minimum closed count, two drawdown thresholds and two streak lengths.
All counts and amounts must be positive. The reduced cap must be smaller
than the current cap and retirement must require a larger drawdown than
reduction. There are no default thresholds. Only decisions at or after the
declaration enter the replay. Keep the same declaration and full history
for each review so a later recovery cannot erase a previous restriction.

### Evidence and results

The replay cuts both journals at the supplied clock. It checks each
in-scope review against the native fills and the original funded quantity,
decision, quote, fees and sizing arithmetic. It does not repeat the ranking
or prove the allocation's origin. A missing allocation, duplicate opportunity,
inconsistent review or missing fill cost fails the review without a usable
recommendation. A recorded zero fee is valid. The allocator's fee bound
never substitutes for the actual charge.

Each row reports elapsed time from first fill to last closing fill, or to
the review clock while open. Fees include both sides. Entry fees join the
average cost of inventory. A partial sale realizes its proceeds less its
own fees and proportional cost. A fresh held-side bid observed at or after
the latest fill marks only the remaining units, less their remaining cost.
A missing or stale bid leaves the mark absent. A mark assumes no future
sale fee. Results round down once to whole USD millionths. Total fees must
be exactly representable in those units.

Only a reviewed flat position enters the strategy total. A fill awaiting
review, an open position's partial result or mark, a deposit and an unrelated
trade earn no credit. The supported paths are long cash stocks and simulated
Kalshi taker fills. A settlement or maker fill cannot stand in for a reviewed
sale. The existing SPY comparison stays stock-only and separate from this
calculation. Neither venue earns qualification credit.

### Decision rules

Replay closes in order of the review that first recorded closure, breaking
ties by opportunity ID. Drawdown is the drop from the highest cumulative
closed net result, starting at zero. It does not measure intraday equity.
Each threshold includes equality. Apply the strongest rule reached so far.

1. Retire at the retirement drawdown. The future entry cap stays zero.
2. Suspend after the declared number of consecutive net losses. The future
   entry cap stays zero even after a recovery.
3. Reduce to the declared smaller cap at the lower drawdown threshold.
4. Otherwise keep the original ceiling. Report `insufficient_evidence`
   until the minimum number of closes, then `hold`.

A flat result breaks both streaks. After reduction or suspension, reaching
the minimum sample, recovering to the peak and recording the required
consecutive net wins together flag a recovery review. That flag restores
no capacity. Retirement is terminal. Every recommendation applies only to
future entries. It cannot authorize a trade, change a prior decision,
restrict reductions or affect independent protection.

Run `mise exec -- go test ./internal/portfolio ./internal/service -run 'Test(FundedUnits|PaperBudgetNativeReplay|BudgetFeedbackRules)'`
for the synthetic replays. They provide no investment evidence.

## Operator history

In the [terminal](terminal-app.md#portfolio--position-history) or
[web app](web-app.md#portfolio--position-history), open **Portfolio › Position
history**. Filter by opportunity. Each row opens one retained record and
shows the same plan and last reviewed outcome. Times in the detail are UTC.
Match an exit request to a fill or order ending by its order reference.
A request records intent only. An order ending releases unfilled quantity.
Only fills and official settlements change the reviewed position. A settled
position shows zero open contracts and links the settlement to its source hash.

The service reads both native journals and replays finalized reviews through
the read time. A partial exit shows net realized on the sold quantity, fees
paid on all fills, remaining average cost, and open and pending units
separately. Open costs that need fractions of a microdollar are approximate. Pending exits still
carry risk. A closed loss requires a reviewed flat position and negative net.
An expired window with no fills is a missed entry. A later book effect awaiting
review makes current exposure unknown. Missing costs withhold net results.
A stale or pre-fill bid leaves the mark unavailable. The timestamp above the
table identifies the last read if a refresh fails.

### Retained inputs

`GET /v1/position-history` requires the service token and accepts no query
parameters. It uses the [private overview document](web-app.md#private-evidence)
and the bound stock account and promoted Kalshi sleeve. It excludes forward
trials. The handler takes no broker or model input and never advances reviews,
requests orders or changes budgets.

The optional top-level `PositionAllocations` object maps allocation IDs to
original `portfolio.Allocation` values in Go JSON format. Use the same
allocation IDs as the position bindings. The service checks the decision and
funded quantity against the reviewed fills. Missing or inconsistent funding
leaves the original decision unavailable. A deferred, zero-cost
`entry_expired` decision can also appear under its own ID without a position.
The service checks expiry at the recorded decision time. It also reads expired
rows from the overview's `Allocation.Plan` when that plan matches the current
books. A stale overview plan cannot hide independent journal history.

Keep only reviewed display identifiers in this document and in proposal,
plan, quote and signal references. The view includes those references and
fill source digests. It hashes native order identifiers, filters funding
reasons and omits account keys, raw source bodies and model text. Both
clients use the same synthetic HTTP fixture in their tests. To refresh it
after changing the view, run
`UPDATE_WEB_FIXTURES=1 mise exec -- go test ./internal/service -run '^TestPositionHistory$'`.
