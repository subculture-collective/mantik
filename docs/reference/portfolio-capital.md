# Shared paper capital

## Account-relative stock limits

`PortfolioSizing` is an opt-in stock-only reduction of an already approved
portfolio policy. It reads a fresh Alpaca paper-account status and applies the
smaller of the owner stock ceiling, an equity percentage and a cash percentage.
It then reduces explicitly declared stock-only strategy limits and every stock
instrument limit. Percentages are basis points and cannot increase an owner
limit.

Cash and reported buying power, including non-marginable capacity and
effective capacity when present, can lower that ceiling further. The reported
multiplier must be valid. The calculation never multiplies equity or borrows.
The allocator applies the new stock group limit to existing commitments and
competing proposals together. Alpaca cash cannot fund Kalshi. The owner’s
shared groups and cross-venue strategy limits keep their original values.
The retained review includes the reduced limits. Before dispatch the service
reads the broker again and stops if the resulting limits have changed.

## Reconcile the two books

`portfolio.Reconcile` checks a declared USD budget against one stock statement
and one simulated Kalshi statement. The budget limits combined commitments.
Each venue pays for its own entries from its own settled cash. Neither venue
can borrow, transfer cash or use the other's collateral.

## Inputs

The caller supplies the evaluation time, budget ID, positive authorized amount,
protected reserve, both venue limits and a positive maximum statement age.
A zero venue limit leaves no room for entries there. The reserve can cover the
whole budget. All amounts are nonnegative integer millionths of a US dollar
(10,000 per cent). Supply exact values only. The calculator performs no price
conversion or rounding.

Each statement identifies a distinct paper account and gives one currency and
observation time for the balance and **all** its commitments. This time records
when the book was observed, even for positions opened much earlier. Both
statements must fall within the inclusive interval from `at - MaxAge` to `at`.
Use an explicit balance and an empty commitment slice for a cash-only book.
A missing balance or nil slice fails reconciliation.

The caller must supply a complete, coherent observation. This calculation
cannot authenticate a source, detect a consistently falsified balance or
verify account bindings. Keep unavailable or inexact observations out of the
calculation. A zero amount asserts a known zero.

## Accounting checks

Each commitment has a unique ID across both books. Report one row per original
reservation, including after a partial fill. The following equalities must
hold exactly.

| Scope | Equality |
| --- | --- |
| Reservation | Original amount = pending remainder + open cost + released amount |
| Venue | Settled cash = available cash + other cash locks + pending remainders |
| Venue | Net capital = settled cash + unsettled cash + open cost |
| Portfolio | Authorized + deficit = reserve + deployed + pending + uncommitted |

For an allocation ledger reservation, pending is the current reserved amount,
deployed is filled cost less closed cost, and released includes both unfilled
releases and closed cost. Keep uncertain reservations pending. A fill moves
cost from pending to deployed. Closing a position removes its cost, while the
venue records actual proceeds and adjusts net capital for realized results.
Unsettled proceeds cannot fund entries. Buying power and margin appear in the
balance for inspection only.

Invalid identities, duplicate claims, stale or future observations, mixed
currencies, inconsistent amounts and arithmetic overflow return an error and
an empty snapshot. An overrun with consistent evidence remains visible as a
deficit. A portfolio deficit blocks increases on both venues. A venue deficit
exhausts that venue's capacity. Protective exits require no new budget and
must stay independent of this calculation.

## Checking an increase

Each venue's capacity is the least of available settled cash, unused venue
limit and uncommitted portfolio budget, floored at zero. These two capacities
overlap. Pass **both** gross increases together to `Snapshot.Fits`. Never add
the capacities or subtract planned exits. A successful check reserves nothing.
A later decision needs a new snapshot reflecting any intervening commitments.

The synthetic replay starts each book with $1 and declares $1 total with a
10¢ reserve. A stock reservation for 60¢ leaves 30¢ across both venues. After
a 20¢ fill the book holds 20¢ deployed and 40¢ pending. After the full fill it
holds 60¢ deployed. At each step 10¢ for stocks plus 20¢ for Kalshi fits.
Taking 30¢ on each venue fails.

Run `GOMAXPROCS=4 mise exec -- go test ./internal/portfolio` to replay the
example and boundary cases. The package has no live readers, storage writes,
policy defaults or routing authority. The example provides no qualification
or performance evidence.

## Reading retained paper books

`service.ReadPortfolioSnapshot` reads the latest capped stock journal and
Kalshi command log. The caller supplies a trusted read clock and a
`PortfolioBinding` with the budget, policy version, stock book ID, expected
Alpaca paper account ID, simulated Kalshi book ID and sleeve ID. No account
is selected automatically. Both ledgers use USD. The Kalshi book is its
own settlement account. The policy version identifies the supplied terms.
This reader does not look up an approval or persist a policy.

This internal read has no broker client or write methods. Keep its result
private because the binding contains account identifiers. On success it
returns both statements, cumulative fees, source versions, SHA-256 hashes
of the retained states and the reconciled capital. The readback hash covers
the whole result with its own `SHA256` field empty, including the read time
and policy. Changing the policy changes this hash even if neither book moves.
Replay with the same retained states, policy and clock to compare identities.

Treat any error as unavailable. A failed read has no capital or readback
hash. A cash balance of zero is a separate, valid result. The stock state
must remain unchanged across the Kalshi read. The two reads do not lock
either book for a later reservation. Recheck the source versions, policy,
ownership and freshness before using a decision.

### Which funds count

- The stock source must be a dedicated `account_balance` cash book.
  The reader checks its broker account, rejects incubation and qualification
  events and excludes books registered to stock or Kalshi forward trials.
  A scheduled deposit or an owner receipt book cannot serve as this source.
  When a main book shares an Alpaca paper account, set `SharedParent`
  on both its stock configuration and the portfolio binding. The portfolio
  counts only the child's cash and commitments. Before submission the
  [stock supervisor](../runbooks/portfolio-service.md#share-an-alpaca-paper-account)
  also verifies the parent, combined inventory and cash at the broker.
  The caller must still verify the intended account role before binding it.
- A held stock or pending order needs a retained mark no older than the
  shorter of the budget's maximum age and one minute. The stock journal
  determines settled cash. Buying power, margin and the broker dashboard
  supply no capital. A stock halt, pause, kill switch or reduce-only state
  locks the remaining free cash.
- Stock orders reserve only the unfilled buy quantity at its limit plus
  remaining fee allowances on open orders. A pending sale releases no
  position cost. An actual sale releases the corresponding fraction of
  average entry cost, including entry fees. Net sale proceeds stay
  unavailable until the capped book settles them.
- The Kalshi source must contain one explicitly bound promoted sleeve
  without an automated recipe. Reject trial, rehearsal and mixed books.
  Unallocated cash stays locked. A paused book also locks its free cash.
  Active maker reserves remain outstanding until the journal releases them.
  Kalshi reports remaining reservations by order and filled cost by market
  and side. These are disjoint amounts. For a partially filled order, only
  its unfilled remainder contributes to pending cash. The position includes
  the cost of its filled contracts and entry fees. The simulator supplies actual fills, fees, netting and official settlement
  cash. No forecast, midpoint or estimated payout enters available funds.
- Each statement uses integer microdollars. Stock opening cash, original
  reservations and fees must fit exactly. Fractional fills can land between
  microdollars. The adapter uses the exact replay balances before display
  formatting. It rounds cash and settled cash down, and each outstanding
  claim and its pending portion up. The remainder of the rounded claim
  represents deployed cost. This keeps a partial fill at the limit within
  its original reservation. Paid fees already reduce cash.
- For shared Alpaca accounts the supervisor sums both exact cash balances
  and upcoming deposits, then rounds the required broker cash up once.
  The parent contributes no spendable funds. Neither calculation changes
  the journal, order quantity or execution price.

For a synthetic example, give each book $100, allocate $75 to the Kalshi
sleeve and declare a single $100 budget with a $10 reserve. A pending buy
of half a share at $40 with a $0.15 fee reserve leaves $69.85 across
both venues. Pausing Kalshi locks its remaining $75 while the stock book
can still use up to $69.85.

Run `mise exec -- go test ./internal/service ./internal/portfolio` to
exercise the synthetic journals and shared budget checks. This read grants
no admission, trading authority, reservation or qualification credit.

### Reserving paper capital

Use `service.ReadReservedPortfolio` for sizing when claims are in use.
`ReadPortfolioSnapshot` alone sees only the two native books. A reserved
read also charges each outstanding claim against available venue cash and
the shared budget. Its two statements can be passed to the
[allocator](portfolio-allocation.md). Supply exposure attribution for each
pending commitment, including `claim-` followed by its approval SHA-256.

1. For one finalized opportunity, call `service.ApplyPortfolioReservation`
   with `reserve`, the readback's reservation version, timestamp and hash,
   the approval hash, venue, unique native order ID, gross cost including
   fees in microdollars and exclusive entry deadline. The caller authenticates
   the approval, binds the order terms and supplies a trusted clock.
2. The writer locks the portfolio and both books, checks the original
   snapshot and tests the proposed balance again at the current time.
   A stale version, changed evidence, expired entry or insufficient cash
   rejects the append. Read again before reserving another opportunity.
   The first append fixes the policy, budget and book identities. Neither
   book can back a second portfolio. Policy changes require a separate
   migration.
3. Before any submission, record `dispatch` with the current version and
   opportunity ID. Only undispatched claims accept `cancel` or, at or
   after the deadline, `expire`. A timeout after dispatch leaves the full
   amount held, even after expiry. If a native order never appears, the
   hold remains unresolved.
4. Once the bound book records the matching buy with an order time from
   dispatch up to the exclusive deadline, its journal accounts for the
   order. A partial fill leaves the unfilled remainder pending. Terminal
   release, fees and settlement follow the native book rules above. The
   original claim no longer adds a second charge.

Each command needs a unique ID. An exact retry returns the original
receipt and grants no permission to submit again. Reusing an ID with
changed terms fails. Each approval hash, order ID and opportunity can be
used only once, even after cancellation. Reopening PostgreSQL replays the append-only records
against the retained books. No worker, broker call or new entry authority
is enabled by this API.

Run `mise exec -- make test-integration` for the disposable PostgreSQL
test. Two independent connections compete for the last dollar, one for
stocks and one for Kalshi. After both close, a new pool must still see
one claim and zero remaining capacity.
