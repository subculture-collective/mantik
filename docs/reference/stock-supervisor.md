# Main paper stock supervisor

`service.StockSupervisor` stages one funded buy in a balance-funded cash
book. The [service worker](../runbooks/portfolio-service.md) has no default account. The zero value
cannot submit. Nothing in this change enables an account, grants permission
to trade, changes the ledger rehearsal or earns qualification credit.

## Before submission

1. Supply the explicit [portfolio binding](portfolio-capital.md), owner
   store, trusted clock and the journaled Alpaca paper trader. The adapter
   has a fixed paper endpoint. A forward trial cannot share this book,
   broker account, strategy or sleeve.
2. The trusted `Current` reader supplies the complete
   [shadow review](portfolio-allocation.md#shadow-reviews) window, the
   selected opportunity, its pinned strategy, the exchange session and
   the position plan. Build stock deliveries with `ShadowStock` from a
   replayed finalized decision. Keep the evaluation time fixed and include
   newly available quotes and costs on every read.
3. `Prepare` reads both books and all outstanding claims through
   `ReadReservedPortfolio`. It ranks the batch again and binds the funded
   quantity to the original thesis and exit rules. The proposal retains
   the requested quantity. The position stores the funded quantity in
   billionths of a share so the allocation can be replayed after a reduction.
   The buy limit is the approved ask. The claim includes the fee bound.
   Inexact microdollar costs and unsupported price ticks cannot
   be submitted.
4. A separate owner must approve the exact SHA-256 returned by `Prepare`.
   The digest covers the snapshot, policy, timing, comparison, session,
   position and journal. Only an explicitly enabled supervisor with an
   independent `Authorize` check can call `Route` successfully. The check
   must reject missing, changed or revoked approvals. This package supplies
   no approval source.

`Route` binds the position, reconciles the native book, then records the
shared reserve and dispatch. A changed book requires fresh sizing. The
capped client applies its own cash and risk checks and retains the native
reservation before the adapter writes its intent. Just before POST, the
supervisor checks permission again, repeats the comparison and verifies
the two journals, ownership, risk controls, regular hours, session close,
depth, price and clocks. Any change to approved terms requires a new
decision. A duplicate or a timeout never authorizes another POST.

## Recovery

Recover the original binding from `PositionBindings`. Reopen the same
Alpaca journal and call `Sync` with current valuation marks. Recovery
works with entry routing disabled and without the proposal reader or
approval source. It uses the capped book's order and fill lookups and
passes recorded effects to `ReviewPaperPosition`. Repeat after incomplete
fill pages. Only venue activities establish filled quantity. The native
book carries the unfilled balance and unused fees exactly once until a
terminal result reconciles.

An undispatched claim can be cancelled or expired through the
[reservation API](portfolio-capital.md#reserving-paper-capital). A dispatch
without a native order remains unresolved and holds its capital. Inspect
the journals before taking any further action. The entry deadline gates
submission. A day limit can remain open past that deadline.

For a funded stock order, an authenticated fill at or after expiry, below
the proposal floor, or after a previous partial exit left the position flat
records the exposure and triggers `entry_outside_plan`. The reviewer keeps
this obligation until closure. A fresh bid observed at or after the fill
allows a covered reduction request. No second entry is authorized.
Earlier bindings keep their existing replay rules.

## Cancellation and covered sales

Call `Protect` with the retained binding, current marks and a trusted bid
reader. The protective worker needs the original dispatch record,
native book and paper journal. It can run with `Enabled` false and without
`Current`, `Authorize`, a model or an allocation run.

1. Pass new observations to [position review](position-review.md). A
   stop bid or invalidated thesis after the decision can stop a working
   buy even before its first fill. A review recorded during entry
   preparation also blocks the final buy check.
2. At expiry or on a protective trigger, `Protect` asks the venue to cancel
   the remaining buy by its original identity. It checks orders and fills
   even after a failed DELETE. A nil bid reader allows this step. Retry
   incomplete activity pages and unresolved cancellations. A successful
   DELETE alone releases nothing. A fill before expiry can remain under
   its original plan. An invalidation survives a racing fill and restart.
3. Supply a fresh held-side bid to the reviewer for uncovered shares.
   `Protect` delivers at most one retained request per call, using its
   client ID, quantity and day limit. The reservation time can advance
   after restart. The adapter checks the paper account, tradable equity
   and available long shares. Immediately before POST the supervisor
   reads the bid again, checks its age and that it still covers the limit, and repeats the
   ownership, book, sleeve and independent risk checks. A refused check
   fences the unsent ID. Reconcile and review a fresh bid to retry.
4. After an ambiguous POST, reopen the same journal and repeat `Protect`
   or `Sync`. An old 404 alone cannot release a supervisor order. Only
   confirmed fills reduce inventory. A working partial sale reserves its
   remainder. Once a terminal result reconciles, review may issue a new
   ID for only the unsold shares. Continue until the book records closure.

Run `mise exec -- go test ./internal/service ./internal/alpaca` for
synthetic and loopback checks. `mise exec -- make test-integration` runs
the PostgreSQL recovery contract against disposable storage.

## Approved cash screen

For [stressed stock sizing](managed-capital.md#sizing-the-main-stock-screen),
the supervisor binds the approved stock, strategy and symbol limits to
the reservation and checks them again before submission. Several strategies
may share a sleeve. The book rebuilds each strategy's exposure from its own
orders and fills. The reserve stays outside the stock allocation. Cash,
settlement, account ownership, independent stops and the kill switch still
apply. Ordinary reservations retain the existing incubation checks.
