# December 14 stock pair preflight

Both `skip_month_v1` and `weekly_reversal_v1` remain unresolved under
[#486](https://github.com/subculture-collective/mantik/issues/486).
There is no basket receipt, submitted proposal, history score or forward
trial for this pair. The two-test budget remains unspent.

## Retained observations

The December 11 scan, observed December 12 at 02:29:28 UTC, used
`market-scan-v1`. The journal contained one asset snapshot, 864 daily
bar responses and 13 share-action responses. It contained no distribution
responses. The [basket command](../reference/stock-recipes.md) rejected
the scan before selection because it requires v2.

The verified asset manifest reproduced 13,243 listed instruments. Counting
distinct dates on raw bars available by the scan cutoff from December 10,
2025 through December 11, 2026 gave the following coverage before eligibility
checks.

| Dates present | Instruments |
| --- | ---: |
| All 253 | 10,667 |
| 1 through 252 | 2,574 |
| None | 2 |

MAYS, RDIB and BRID each had 252 dates ending December 10, 2026. A missing
bar alone cannot distinguish no trades from incomplete collection.
The roster lacks explicit security types and listing dates. The 111 names
in the ranked lists cannot replace that roster. Later reference snapshots
cannot establish what was known at the scan cutoff.

## Decision

Keep both rules fixed. Wait for a complete v2 scan, dated security types
and listing dates, and the underlying bar and action coverage. Retain the
original input and receipt before preparing the five-year snapshot. Do
not infer listing dates from the first available bar or manufacture cash
distribution coverage. Report both outcomes, including any failed checks.
No return, cost, turnover or deflated statistic is available for either
rule from this preflight.

The offline runner's synthetic checks exercise retry and failure handling.
They supply no observations about these rules' performance.
