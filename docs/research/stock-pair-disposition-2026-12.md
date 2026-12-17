# December 14 stock pair disposition

**Insufficient evidence for both versions.** The [paired history report](stock-pair-2026-12.md)
records two data drops at attempt one of set `20261215T020058Z-AAPL`.
Neither version reached a performance test.

| Version | Historical reason | Owner decision |
| --- | --- | --- |
| skip_month_v1 | Unsupported AMZN merger with no date read by the gate | Keep out of paper admission |
| weekly_reversal_v1 | Same retained action and common history | Keep out of paper admission |

A separate check passed each original stored outcome to the admission
builder. It refused both. The synthetic admission test also accepted a
qualifying fixture and refused its dropped counterpart for each recipe.
These checks exercise eligibility only.

There were no leads, plans, trial IDs, allocated dollars or deadlines for
this pair. No outcome exists to match to a completed window. Exposure-matched
SPY excess, independent entry days, drawdown, replay and K at assessment
are unavailable. The pair added zero to shared forward K. The isolated
store cannot measure programme-wide K. Keep the two planned tests in
the owner decision and use the larger of two and observed K at any future
assessment. There is no statistic to compare with that threshold today.

Do not substitute rehearsal fills or unrelated trials for these versions.
No admission, replication or promotion is recommended. Before considering
a separately authorized correction, prove how each in-window action affects
the actual security held. Keep both original attempts and the basket fixed.
Even a later history lead would require owner approval and a natural paper
window before any claim about an edge.

## December 17 correction preflight — coverage stop (#521)

**Both rules remain out of paper admission.** The owner authorized one
isolated correction only if both rules cleared every gate. Neither cleared
coverage. No correction request was pinned, no attempt two was stored and
no performance statistic was computed.

At revision `ed97ddfd`, two read-only preflights on a private PostgreSQL 17
copy of set `20261215T020058Z-AAPL` returned byte-identical bindings with
SHA-256 `c6dfbf159ac19dcf4787139edb9cdf8f7a465b0c92b884eab4e6a92d4728538b`.
The [original basket, snapshot, set, checks and both exports](stock-pair-2026-12.md#record-reconciliation)
matched all six published digests. The declaration SHA-256 was
`beca3f312dac05f5b66e760a473307ad804980d6011d87ba43522cae5ac5695e`.

The frozen selection reproduced all 20 names and asset mappings. The
24,306 bars cover 1,255 sessions for 19 names. SNDK lacks 794 sessions
from 2021-12-14 through 2025-02-12. The shared 461 sessions run from
2025-02-13 through 2026-12-14. The budget stays at two tests with
$1,000 unlevered cash each.

| Rule | Retained strategy ID | Attempt one | Correction dry run |
| --- | --- | --- | --- |
| skip_month_v1 | `strategy-fa1428a4158e9d6d2057f4ffd270ef7e90df62af1863366f7fe475fae588803d` | AMZN data drop | PANW data drop, zero trials |
| weekly_reversal_v1 | `strategy-6c4caf845cf3ff24ad92b88f5e1a28b635f90b328415d377ce2882bb8ec767b8` | AMZN data drop | PANW data drop, zero trials |

A private Go test overlay called `theoryhistory.Correction` in dry mode
with an in-memory store for each rule and no admissible distribution proofs.
The check reports one refusal. Inspecting `backtest.HistoryActions` across
the shared calendar separately showed all three.

| Basket symbol | Provider date | Remaining refusal |
| --- | --- | --- |
| SNDK | 2025-02-24 | Spin-off, in-kind distribution |
| PANW | 2026-02-11 | Unit split, unsupported corporate action |
| LLY | 2026-03-04 | Cash merger, unsupported corporate action |

The AMZN merger dated 2023-02-23 now falls outside the window.
The [holder review](https://github.com/subculture-collective/mantik/issues/517#issuecomment-7793033602)
explains the three other roles. All 124 pages became available on
2026-12-15 between 02:03:27 and 02:06:09 UTC, after the event opens.
None establishes historical knowledge. Later issuer research cannot
backdate provider availability, even with a correct role assignment.

Before and after, the copy held one set, two checks, zero strategy trials
and zero forward trials. The set and check payload exports compared equal
byte for byte. No correction ledger was created. Base, stress, half and
double results, costs incurred, turnover, drawdown and deflation remain
unavailable for both rules. The model cutoff remains unknown. Neither
rule adds to forward K or supplies a lead for #108.
