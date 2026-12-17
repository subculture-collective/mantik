# Shared paper capital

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
