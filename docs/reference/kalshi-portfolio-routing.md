# Fund a Kalshi simulation from the paper portfolio

The [portfolio service](../runbooks/portfolio-service.md) can invoke this API
when explicitly configured. It defaults to off. A shadow review still defers post-only observations. The simulator
uses retained records and has no venue order client. Its fills and payouts
stay outside the stock benchmark and earn no qualification credit.

## Review and authorize one entry

1. Supply the selected [portfolio binding](portfolio-capital.md), policy,
   commitment owners and other competing candidates. Use a single promoted
   Kalshi sleeve with no automatic recipe and no trial ownership. Supply the
   recipe, its retained single-buy decision, proposal terms, position plan
   and pretrade cost. The cost must name the opportunity and original book
   SHA-256, cover the recipe fee bound exactly and be available by review.
2. Call `service.PrepareKalshiEntry` with the review clock. It reads
   `ReadReservedPortfolio`, replays the decision with the original as-of
   evidence, checks the recipe and book caps and daily loss brakes, then
   runs the [allocator](portfolio-allocation.md). An existing intent or
   holding in that market blocks another entry. The exit deadline must
   fall at or before market close.
3. Retain the review inputs and returned funding record. Its
   `ApprovalSHA256()` binds the selected books, version, source hashes,
   native decision, allocation and position plan. The digest identifies
   a decision. The caller is responsible for approving it. A separate
   `service.RouteKalshiEntry` call requires that exact digest, original
   review clock and a trusted current clock. It rebuilds the funding record
   and rejects changes or expiry. The entry ID derives from the finalized
   position binding. The binding keeps the original proposal and records
   the funded size separately in `KalshiContracts`. The native journal
   also records the recipe order ID.

Both sides use whole contracts. The selected ask is one dollar less the
opposite bid. The entire request must fit the displayed depth after the
simulator's earlier consumption. A taker uses that ask as its limit. A
post-only maker must bid strictly below it. The allocator keeps the actual
ask as evidence, uses the maker limit for cost and conservatively counts
both kinds against shared depth. A smaller allocation retains the full
fee allowance. The simulator reserves the funded contracts times the
limit plus that allowance.

## Follow the journals

Position review binds before the [reservation](portfolio-capital.md#reserving-paper-capital).
A fresh check precedes dispatch. If it fails, the router attempts to cancel
the undispatched claim. After dispatch, a missing append receipt or a
version conflict leaves the claim charged. Never replay dispatch from a
receipt. Inspect both journals and reconcile the ambiguity before any
further action. A visible native order replaces the claim in the next
reserved snapshot, even if its execution filled nothing.

The [paper cycle](kalshi-book.md#the-cycle) maintains orders on the
recipe-free sleeve. Takers require a strictly later book before expiry.
The simulator refuses a fill below the entry floor or above the funded
fee or cost bounds. It releases unfilled taker quantity. A maker waits
behind displayed size and fills only from prints. Print-time fees and
the remaining reserve must fit the original commitment. Cancellation or
expiry releases only the remaining reserve. Position review consumes the
retained fills, including the last matching print and its availability
clock for a maker. Only a scored official result settles inventory and
releases deployed cost. A settlement is separate from a protective sale.

## Deliver a protective sale

Call `service.DeliverKalshiReductions` with the retained position binding
and a trusted current clock. On restart, use `PositionBindings` to discover
Kalshi bindings. This call runs one pass without a scheduler, model, allocator
or venue client. It can sell during an entry pause. The pause stays in effect.

1. Replay the owner book and position history together. Expiry, triggered
   protection or a pending reduction cancels the original entry's resting
   balance, even without a usable price. Only fills count as inventory.
2. Reconcile a scored official result before selling. An unscored result
   leaves the holding unresolved. Otherwise check the held side and all
   outstanding requests against the sleeve's remaining inventory.
3. Use the original request ID, clock, quantity and limit. The simulator
   requires a strictly later book within the plan's maximum quote age.
   Missing or stale depth leaves the request pending. A valid book with
   no executable depth ends the taker with zero fills.
4. Replay the sale and release the unfilled balance. For a funded entry,
   supply a new bid observed at or after execution to `ReviewPaperPosition`
   before retrying any uncovered quantity. Protection stays triggered.
   A new request needs another later book.

If an append fails or its receipt is lost, repeat the pass from storage.
A competing book change invalidates the write. An existing execution,
including a zero-fill taker, consumes its ID permanently. Settlement ends
remaining requests without recording a sale.

Run `mise exec -- go test ./internal/kalshi ./internal/service` for synthetic
replay. The disposable PostgreSQL suite includes
`TestPostgresContractsKalshiPortfolioRoute`.
