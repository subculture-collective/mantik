# December 14 stock pair history checks

## Earlier preflight on the December 11 scan

Both `skip_month_v1` and `weekly_reversal_v1` were unresolved under
[#486](https://github.com/subculture-collective/mantik/issues/486).
There was no basket receipt, submitted proposal, history score or forward
trial for this pair. The two-test budget remained unspent.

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

## Preflight decision

Keep both rules fixed. Wait for a complete v2 scan, dated security types
and listing dates, and the underlying bar and action coverage. Retain the
original input and receipt before preparing the five-year snapshot. Do
not infer listing dates from the first available bar or manufacture cash
distribution coverage. Report both outcomes, including any failed checks.
No return, cost, turnover or deflated statistic is available for either
rule from this preflight.

The offline runner's synthetic checks exercise retry and failure handling.
They supply no observations about these rules' performance.

## December 14 session, new selection

The owner authorized a new scan and isolated historical checks. The
[protocol recorded before scoring](https://github.com/subculture-collective/mantik/issues/486#issuecomment-7720490451)
uses positive common-stock or common-share labels from the two Nasdaq
Trader directories. It requires 253 observed sessions instead of inferring
a listing date. The December 11 preflight remains unresolved.

The isolated market-scan-v2 finished at 02:00:58 UTC on December 15.
The collector retained 3,156,762 bars. I checked the hashes and terminal
page chains for all 940 daily pages and 85 action and distribution pages.
The directories matched 12,798 of 13,229 listed instruments (96.7%).
The exclusions were 431 unmatched, 5,875 funds, 1,638 excluded labels,
1,063 unclassified and 847 nonfractionable. For example, GOOG's capital
stock label did not meet the positive test. GOOGL's common stock did.

Of 3,375 eligible names, 3,237 (95.9%) had complete supported histories.
The 28 unsupported cases included seven with dividend payment before the
ex-date. The other 110 lacked full bar coverage. Separate raw SIP requests
confirmed the two gaps above the selection threshold. ANT had 17 dates
starting November 19 and SPCX had 128 starting June 12. Neither date
establishes when a security listed.

An independent calculation reproduced the exact order by mean daily raw
close times volume over 20 sessions ending December 14. BE ranked 20th
at $3,091,093,524.475 per day. The common basket in order was NVDA, MU,
AMD, AAPL, TSLA, MSFT, AMZN, SNDK, AVGO, GOOGL, META, INTC, LLY, MRVL,
PANW, ORCL, PLTR, DELL, CRWD and BE.

Selection uses current survivors and recent liquidity. It can favor stocks
that performed well during the lookback. The later action snapshots also
cannot prove what the provider reported on each historical decision date.
The historical screen cannot establish an unseen edge.

## Paired checks and decision

[The declaration](https://github.com/subculture-collective/mantik/issues/486#issuecomment-7720708359)
reserved two tests before either check. The snapshot contains 24,306
raw SIP bars and 124 corporate-action pages read by 02:06:09 UTC on
December 15. Nineteen names had all 1,255 sessions. SNDK lacked 794
sessions from December 14, 2021 through February 12, 2025. The shared
window therefore covers 461 sessions from February 13, 2025 through
December 14, 2026. No names or observations were substituted.

| Rule | Warm-up | Attempt | Historical status | Decision |
| --- | ---: | ---: | --- | --- |
| skip_month_v1 | 253 sessions | 1 | Dropped for data | Insufficient evidence |
| weekly_reversal_v1 | 6 sessions | 1 | Dropped for data | Insufficient evidence |

Both records identify AMZN and an unsupported cash merger with a blank
date. The retained ONEM record has an effective date of February 23,
2023. The reader looked only for an ex-date, so the gate could not
place this event outside the shared window. The same snapshot includes
a February 24, 2025 SNDK spin-off, a February 11, 2026 unit split naming
PANW and a March 4, 2026 cash merger naming LLY. All three fall inside
the window. Correcting date parsing alone does not establish coverage.
No corrected check was run.

Each rule specified $1,000 unlevered simulated cash, zero fee and
5 basis points of slippage per fill at base cost or 20 under stress.
Both stopped before the engine. Base, stress, half-window and
double-window returns, turnover, costs incurred, drawdown, Sharpe and
deflated scores are unavailable for each. The model cutoff was unknown.
The check would treat all sessions as potentially seen. Neither rule
earned a lead or supplied a forward observation.

### Record reconciliation

The private archive on the production server under `~/.local/state/mantik-research/486-v2`
contains the original scan, directories, journals, receipt, declaration,
isolated database and exports. Set `20261215T020058Z-AAPL` contains both
declared strategy IDs. The stored proposal array matched the declaration
and both attempt-one payloads matched the export. Reading them again
produced an identical export. The store contained one set, two checks,
zero engine runs and zero forward trials after reuse.

| Artifact | SHA-256 |
| --- | --- |
| Basket | `ec77f4116b474ea91f1ba1716fee4bfceff931861058f87d2fc030a75ae07d2c` |
| History input | `a5f50de1f8adb83dfebdad481bdc2b5fc194018a428fe976184eddcefe76ec20` |
| Set | `5409de6a4a011ed5246bd2e171a3354d43ec9e3fb03419d25b1f0400215f16bb` |
| Skip month check | `32319a8ad67d13f34b4ab313ef7d2cf57dc12a313cb477cd442847b80ea28905` |
| Weekly reversal check | `bbe7c25b1725588e493a906b122f4ee88266d5a0ed33528f882938e7ee045a44` |
| Both exports | `794126d9c3417739fbd7851962406fffa640b67376ae835dfe5ab63486fe269b` |

Set and check hashes use the stored JSON values encoded as compact
UTF-8 with sorted keys. The export hash covers the original file bytes.
