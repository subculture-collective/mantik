# One-contract markout replay v1

From this directory, with a read-only PostgreSQL connection configured,
run the [December review](../../docs/research/edge-review-2026-12.md)
sample. Python 3.11 or later needs no extra packages.

```sh
python3 -m unittest
set -o pipefail
psql -XqAt -v ON_ERROR_STOP=1 -v start=2026-12-01T00:00Z -v entries_through=2026-12-14T07:30Z -v cutoff=2026-12-14T07:30Z -f sample.sql | python3 replay.py
```

Both creation and receipt must fall by the cutoff. Filtering only on
creation adds 18 Chicago prints. Use the latest book aged 0–15 minutes
and first book 15–30 minutes later. Require two positive sides with a
positive spread. Compare the taker's paid price with the opposite bid's
complement. The two sides' marks use the same midpoint, after their own
entry fees. Favorite means the taker paid at least 90¢.

For each snapshot and side imagine one contract resting behind displayed
quantity until the next snapshot or 15 minutes, whichever comes first.
Only distinct, strictly later prints at the touch consume that queue.
Ignore cancellations and trades through the price. This narrower proxy
cannot establish priority, latency or actual fills. It uses no stored
simulation fills. Require market and event terms observed by print time,
apply overrides, and round one-contract fees up to $0.0001 with no rebate.
For an exit require a full contract displayed at the bid and apply the
then-current taker fee. Settlement uses the official binary outcome only.

## Reconciliation

All amounts are cents per contract. Counts in parentheses are observations.
Matched prints in each series covered **one event**, December 14 for each city and December
17 for claims. Independent replication is unavailable.

| Series | Prints | Passive touch | Taker touch | Favorite | Queue crossed | Queue midpoint | Bid exit |
|---|---:|---:|---:|---:|---:|---:|---:|
| Chicago | 4,689 | +0.047 (266) | −1.145 (266) | −0.682 (10) | 18 | −0.861 (18) | −2.667 (17) |
| New York | 7,091 | +0.217 (571) | −1.369 (571) | −0.591 (50) | 31 | −0.100 (25) | −1.966 (25) |
| Claims | 116 | +1.625 (4) | −2.958 (4) | unavailable | 0 | unavailable | unavailable |

Chicago excluded 4,221 prints without a usable prior book, 198 off the
touch and four without a later midpoint. New York excluded 5,882, 568
and 70 respectively. Claims excluded 112 for the prior book. Six New
York queue crossings lacked a later midpoint. One Chicago exit lacked
depth. No eligible position had a settled return. Prices at the bid are
hypothetical and cannot qualify a strategy.

## Frozen follow-up

Use January 1 through March 31, 2027 UTC for entries, with receipt and outcome
cutoff April 8 00:00 UTC. Allow the final half hour of March for
exits only by excluding entries after 23:30 UTC on March 31. Keep the
same windows, queue and fee rules. Use `replay.py --by-event` and weight event means equally within series. Include settled favorite purchases even if no later midpoint was observed.
Require at least 30 independent event dates per series with complete
exits for passive marks and 30 with settled favorite purchases for the
favorite hypothesis. Below either minimum report insufficient evidence
for that hypothesis. Reject spread capture if average net bid exit is
nonpositive and favorite value if average net payout less entry and fee
is nonpositive. A positive diagnostic still needs independent paper tests.
