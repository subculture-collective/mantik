# Mantik edge review, 14 December 2026

**Keep the accounts paper-only.** There is no demonstrated edge.
Run one frozen stock basket through the two rules below and keep collecting
Kalshi books before forecasts. Do not increase capital, change a threshold or
count a historical win as forward evidence.

I reviewed GitHub main at `a8c2e5a7`. Counts below come from read-only
queries on the production server on December 14 around 07:30 UTC, local research notes and
the user service journal. Trade and book comparisons stop at 07:30 UTC.
The regression fixtures are synthetic. Nothing was submitted or deployed.

## Where the stock loop stopped

The December 11 scan listed 13,243 instruments, priced 12,613, found 6,115
liquid and ranked 6,109. It reported 315 new lows, 32 highs and 25 picks.
Its $5 price and $1 million average daily dollar-volume floors still admitted
TANH after a 60.47% move. Today's extreme movers are a poor way to choose
a representative five-year basket. Selection today also misses delistings.

The research service last exited successfully at 00:11 UTC on December 12.
The first scan was recorded at 02:29 UTC, after that run. The next timer
was due December 14 at 12:10 UTC. Ten saved write-ups contained zero typed
proposals. PostgreSQL held zero theory sets, checks, drops or leads. There
were zero stock and Kalshi forward trials, so recorded K was zero. Three
lifecycle declarations and 24 historical strategy outcomes are separate.
There is no distribution of drop reasons or base versus stress failures yet.

The immediate constraint is proposal supply and timing. Check the first
scheduled run after the scan for picks read, prose-only replies, rejected
submissions and kept rules before changing the history filter. Daily bars
can test price rules. They cannot establish that a filing or post preceded
a move unless the event itself is in the input. The [four failed k4r
experiments](../plans/k4r-candidates.md) include a country long-short
alpha t of −4.086 under different costs and borrowing assumptions. They
give no reason to recycle the same rules or lower a bar.

The social journal retained 27 posts, two reposts and one deletion. Both
reposts repeated research requests. All 30 captures had execution unavailable.
The news case map and capped book event and history tables were empty.
There were no attributable closed social or copy-follow returns to score.
Do not credit a post with a trade, or infer zero returns from missing pairs.
The rehearsal book's $2,000 opening configuration and planned $25 SPY
purchase are not a fill or a contribution. I did not query either broker.

## Two experiments to predeclare

Freeze the 20 highest trailing 20-session dollar-volume eligible US common
stocks from one completed scan, breaking ties by ticker. Exclude funds and
names without sufficient adjusted history before ranking. Archive the
dated universe and exclusions before inspecting returns. Use that same
basket for both versions. Replacing a name after seeing a loss is another
experiment. The [offline stockrecipes command](../reference/stock-recipes.md) accepts a reviewed basket,
so the operator must enforce this selection rule.

* **skip_month_v1** ranks the 231-session return ending 21 sessions ago
  monthly. Slow reaction to news can let relative winners persist.
  [Jegadeesh and Titman](https://doi.org/10.1111/0022-1082.00342)
  found persistence in the 1990s after their original sample. This is the
  lower-turnover candidate. Replacing one of four positions monthly
  trades 45% of sleeve equity counting both sides. At 5 or 20 basis
  points per side that costs 2.25 or 9 basis points per month.
* **weekly_reversal_v1** ranks the negative five-session return weekly.
  Temporary liquidity pressure can reverse. [Nagel](https://doi.org/10.1093/rfs/hhs066)
  links the effect to liquidity provision. [De Groot, Huij and Zhou](https://www.sciencedirect.com/science/article/pii/S0378426611002263)
  report positive net results in a later large-cap sample with turnover
  control. Replacing two slots weekly trades 90% counting both sides,
  costing 4.5 or 18 basis points per week. Reject it first if costs
  consume the effect.

Those are turnover scenarios, not observations. The papers test broader
portfolios. Neither establishes positive net alpha for four long positions
against exposure-matched SPY. Budget zero expected net advantage until
measured. Gross excess must exceed the stated costs just to break even.
Both versions use New York dates, keep incumbents through rank five,
target 22.5% per slot and leave at least 10% in cash at rebalance.
They use adjusted daily closes and no paid incremental feed or model.
The $100,000 opening configuration implies at most $1,000 per trial
($900 target gross), or $625 ($562.50 gross) with eight equal trials.
The lower of fresh account and ledger equity governs actual size.

Charge two ideas in this review, one each. The service adds one to shared
K per admitted trial, even after failure. If only one is admitted, also
require the more conservative two-idea threshold for the owner decision.
With two tests the one-sided 5%/2 normal critical value is 1.960.
Recompute with the larger count if other trials join. Generating JSON alone cannot admit a trial or place an order.
Synthetic tests checked opposite rankings, four positions at 22.5% each,
four history runs per rule, construction of forward declarations for leads
and refusal of dropped checks. Neither rule has a measured market result.

Require ordinary history leads, then at least 126 sessions and two distinct
entry days in a 189-calendar-day window. Entries close and liquidation is
due 120 hours before the end. Assess after the 14-day tail. Require positive
net excess, the corrected forward t threshold, at most 30% drawdown, replay
within 1% and intact safety controls. Failure on complete data falsifies
the version for this decision. An outage leaves it unresolved. Even a
pass warrants an untouched replication given correlated returns, overlapping
holdings and a small number of independent rebalances.

## Synthetic funding and protection checks (#490)

Run the following from the repository root with the pinned Go toolchain.

```sh
mise exec -- go test -count=1 ./internal/allocation ./internal/forwardtrial/admit ./internal/service \
  -run 'EightForwardTrials|SelectStopsAtEight|SelectKeepsTheBook|BuildDeclaresTheWindow|ForwardTrialSleeveGets|ForwardTrialStaleBalance|IncubationRefusesIneligibleInputs|ModelOutageKeeps|IncubationSafetyWorkerActuallyDelivers'
```

The trial book sizes from the lower of ledger equity and the account
reading. A stale balance or quote blocks a new buy. One trial can use at
most 1%. Eight equal trials split 5%, or $12.50 each on $2,000. Admission
stops at eight running trials and 64 monitored symbols. Entries close
120 hours before the window ends. A separate model outage test checks that
the safety worker can still send and reconcile a protective sale.

Balance-funded books reject deposits. The partial-restart case therefore
uses a separate synthetic cash book. The broker accepts the protective
sale but loses its acknowledgement. After a partial fill and a $500
contribution, a fresh client reads the same in-memory journal. It must see
$2,411.089109 and 0.889108910 SPY shares. The remaining fill occurred during
the original DAY order and arrives late. Replaying both fills and the
deposit must leave $2,500, zero shares, no pending order and exactly two
submission attempts including the entry.

These tests earn no qualification credit. They leave #169 open for natural
rehearsal. They do not establish broker availability, real fill timing,
early-close handling or recovery after a database or host failure.

## Kalshi versus prices

The collector stored 907 book observations for 35 tickers in five events.
Weather v1 covered 12 markets in two events and v2 covered 132 in 22.
There were zero weather settlements and zero market results. Matching
ticker and requiring observation by forecast time found **0 of 144**
weather books and no earlier retained trade prints. All 11 claims thresholds
had an earlier book and ten had earlier prints. None had settled.
Paired Brier scores and market-relative skill are undefined for both
models. A later book cannot fill the gap. Collect a two-sided book before
each forecast, retain its clock and compare the earliest forecast per
version and ticker to the contemporaneous midpoint after official settlement.
Average squared errors within events before comparing events. A nonnegative
model-minus-market Brier difference fails the skill hypothesis. A negative
difference still needs executable profit after fees.

Claims had two advances (181,000 and 193,000) and 307 revised weekly DOL
values. Replaying the latest 156 weeks from November 25, 2023 to November 14,
2026 at eleven thresholds spaced 5,000 claims apart per week gave
1,716 binary scores. The random walk scored **0.09627** versus **0.13228**
for a deterministic repeat of the prior count. I used the prior 104 log
changes, sample deviation floored at 0.02, prior log level and a 500-claim
rounding correction. The thresholds center on the nearest 5,000 claims.
These are revised values, dependent thresholds and zero historical price
pairs. They cannot test first-release trading. Earlier contracts without
explicit seasonal adjustment or the one-minute gap to 08:30 New York were
skipped under the publication rule (claims.go:180–187, 249–253).
Keep them out unless the original terms and release clock can be established.

The [Kalshi fee schedule](https://kalshi.com/docs/kalshi-fee-schedule.pdf)
specifies 0.07 × M × contracts × p × (1−p) for takers and 0.0175 in place
of 0.07 for fee-bearing makers. Net cash aligns to $0.0001. The simulator
uses rational arithmetic then aligns cash (simulation.go:134–150, 331–345
and maker_fill.go:92–110). All retained series observations here were
quadratic with multiplier one. I assumed zero maker fee and no rebate.
History uses a more conservative whole-cent assumption per fill.

For 11,896 prints I took the latest book observed no more than
15 minutes before each print and the first book 15–30 minutes later.
Both had to be two-sided.
I required the trade to hit the earlier displayed touch in its reported
direction and a valid later midpoint. The values below are cents per
contract, equally weighted by print, marked to that midpoint without an
exit fill. A positive maker value means the passive side gained.

| Series | All prints | Touch pairs | Maker mark after fee | Taker buys of ≥90¢ favorite | Favorite mark after entry fee |
| --- | ---: | ---: | ---: | ---: | ---: |
| Chicago high | 4,689 | 266 | +0.047¢ | 10 | −0.682¢ |
| New York high | 7,091 | 571 | +0.217¢ | 50 | −0.591¢ |
| Jobless claims | 116 | 4 | +1.625¢ | 0 | unavailable |

Each city's favorite sample spans only two tickers. Quotes can move between
snapshots, prints overlap, and a resting order would first wait behind
displayed size. Neither the maker spread nor the favorite's final payout
is established. These marks cannot justify another trial. For NOAA, 21
and 35 prints fell within 15 minutes either side of two forecast generation
times but zero same-market books preceded those times within 15 minutes.
Generation also need not equal dissemination. No claims prints fell within
15 minutes of the December 10 DOL release. Both stale-price estimates have
zero executable pairs. Do not assume a free stale quote or a rebate.

Keep the weather gate of 20 settled forecasts in an interior bucket.
It measures availability, not superiority. Require the separate 60 filled
events in 126 sessions, shared K, drawdown and settlement checks before
considering a Kalshi pass.

## Review record

Line references are to the reviewed base. Two tests reproduced wrong
outputs before correction.

1. **Stock clock.** `internal/strategy/spec/spec.go:691` used UTC despite
   the New York schedule contract. At 20:15 New York on November 30,
   2026, after a November 27 decision, the rule recorded December and
   retargeted. On December 1 it held. The expected sequence was hold,
   then retarget. [PR #475](https://github.com/subculture-collective/mantik/pull/475)
   introduced a distinct New York clock for expressions and the prompt.
   It landed with [PR #476](https://github.com/subculture-collective/mantik/pull/476)
   in `26c3fca2`. The separate draft closed as superseded.
   TestMonthlyClockAtEveningPublication checks both dates. Preserve old
   UTC runs and recheck new identities. Do not pool the two.
2. **Maker fee look-ahead.** `internal/kalshi/maker_fill.go:318–339`
   used cycle-time series terms with print-time event terms. A 15:01
   through print filled ten NO at $0.95. Maker fees first observed at
   15:02 cost the 15:05 cycle $0.0084 instead of zero.
   [PR #474](https://github.com/subculture-collective/mantik/pull/474)
   reads both at the final matching print. TestMakerFeeIgnoresSeriesChangeAfterPrint
   checks fee, series hash and replay. Exclude old mismatched evidence
   from comparisons and run a fresh evaluation. Never rewrite a fill.

### Other paths inspected and unresolved risks

* Stock history (`internal/theoryhistory/check.go:300–319, 348–459,
  489–637`) uses latest bar revisions, assumed 20:15 availability,
  ex-date actions and estimated missing pay dates. The scan screens
  share-basis discontinuities and accounts for cash distributions
  (`internal/marketscan/scan.go:229–325`). Neither recreates an original
  point-in-time universe. Half and double windows are clamped diagnostics.
  Positive base and stress returns and the applicable post-cutoff test
  decide a lead. Deflated Sharpe ranks leads. An unknown model cutoff
  gives no clean post-training segment. Positive absolute return may
  just be market exposure. Keep the forward benchmark.
* Forward scoring (`internal/storage/forward_assessment_v2.go:104–175,
  215–267, 424–446, 504–526, 568–585, 638–650`) excludes whole late
  episodes, subtracts SPY movement on prior invested dollars and divides
  by peak investment. It uses sample variance and a normal critical
  value. Identical positive returns can produce infinite t. The plain
  test ignores serial dependence. Report event or block sensitivity
  alongside it. The sorted programme includes both trial tables, not
  assessment retries. I found no duplicate registration. A changing
  K at successive assessments does not by itself control an unlimited
  sequence of adaptive tests. Freeze the experiment count in advance.
* Alpaca reconciliation (`internal/cappedbook/paper.go:455–646`) checks
  retained activities and defers future fills. The model's 24-hour guard
  (`internal/account/incubation.go:161`) alone could accept a 20:00 UTC
  November 2 order filled November 3 at 19:59 UTC. [Alpaca DAY orders](https://docs.alpaca.markets/us/reference/postorder)
  ordinarily expire at the regular close. [Synthetic replay for #485](#day-fill-replay)
  found that a fill just after close can still score.
* Allocation (`internal/allocation/distributor.go:235–248`), eight-trial
  and 64-symbol admission (`internal/forwardtrial/admit/select.go:102–104`),
  quote and balance checks, protective expiry and sleeve-specific exits
  (`internal/service/incubation_workers.go:288–399`) remain in place.
  Copy entry and exit bind intent, placement and admission hashes
  (`internal/socialwatch/follow_placement.go:82`, `follow_exit.go:119`).
  I did not exercise a broker outage, early close, partial fill or deposit
  on the installed books.
* Bluesky symbol matching and capture clocks
  (`internal/service/social_bluesky_worker.go:401–511`), SEC accession
  deduplication and acceptance order (`sec_market_worker.go:214–234`),
  typed data restrictions (`internal/theorycheck/check.go:88–121`) and
  feedback cutoffs (`internal/research/contracts.go:154–224`) showed no
  reproduced leakage. Watch registration can follow the post within
  the allowed delay. Scans can see corrections known only at scan time.
  Preserve observation clocks when reconstructing any earlier decision.
* Maker queues ignore cancellations ahead (`maker_fill.go:132–182`).
  Taker depth is shared across snapshots. Settlement needs official
  evidence (`simulation.go:456–491`). Weather and claims select earliest
  eligible forecasts per market. Separate versions and never treat
  correlated thresholds as independent events. HTTP 429 waits of 1, 2,
  4 and 8 seconds add 15 seconds before a fifth attempt
  (`internal/kalshi/client.go:264–284`). Context cancellation interrupts
  the waits. Weather and claims have ten-minute timeouts per cycle, while the collector uses its interval. Concurrent
  clients can still collide. I found no evidence of a timeout producing
  an accepted future observation.

### Shared Kalshi request limit (#494)

Keep the current waits and worker deadlines. A brief collision cost one
second and lost no book in this fixture. A longer refusal did lose a
snapshot, because the fifth request failed while plenty of cycle time
remained. Extending the deadline alone would leave that failure unchanged.

Reproduce with `mise exec -- go test ./internal/service -run TestKalshiSharedPacing -v -count=1`.
The test runs three worker cycles concurrently on Go's virtual clock.
Each client starts requests at least 250 ms apart. Weather takes the one
available request in the first window. The in-memory HTTP handler refuses
all other requests until the window ends, then admits every request.
The fixture has one book due, no claims candidates, no external claims
feed reads, a two-second book delay and an unavailable New York station.
Counts include all responses, including the station error when reached.

| First cycle | Requests (429s) | Weather / 600 s | Claims / 600 s | Collection / 900 s | Missed books |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1 s window | 35 (3) | 7.25 s | 1 s | 4 s | 0 of 1 |
| 16 s window | 16 (15) | 15.25 s | 15 s | 15 s | 1 of 1 |
| 16 s window, cancel at 2 s | 7 (6) | 2 s | 2 s | 2 s | 1 of 1 |

Weather's second request starts 250 ms after the other workers' first
attempts. Each blocked request waits 1, 2, 4 and 8 seconds unless canceled.
Cancellation during the second wait prevented a third attempt. The journal
retained every response, including the refused bodies and observation times.

After either interruption the test runs the same workers again at minute
15. Those cycles took 32 more requests with no refusals. Weather reached
the failed station in 6.25 s and wrote no prediction. Claims completed
immediately and collection took 3 s. The book became visible 2.75 s into
that cycle, when the delayed response arrived. A query one microsecond
earlier still saw no book. Recovery did not backfill the missing snapshot.

This small synthetic workload cannot estimate live collision frequency or
rule out cumulative delays across many markets. If repeated fifth refusals
coincide with missing books in recorded runs, test staggered starts against
the same workload before changing pacing. Keep the original cutoffs.

## DAY fill replay

[Issue #485](https://github.com/subculture-collective/mantik/issues/485)
used separate fake Alpaca and in-memory V2 fixtures. These results describe
synthetic activity only. No broker observation establishes that Alpaca
would produce any of these out-of-session fills.

**Venue accounting.** In `TestDayPartialActivityAcrossCloses`, a $2,000 book
buys four of ten SPY shares at $100 with a $0.25 commission. The remainder
expires. Duplicate activity in the response and a second sync leave exactly
one fill, $1,599.75 cash, four shares and no pending order, as expected.
The retained source hash and execution time match the original activity.
The first sync is 25 hours after submission. Cases include November 2,
2026 at 20:00 UTC to November 3 at 19:59 UTC, crossings of the October 30
20:00 UTC and November 2 21:00 UTC regular closes, and fills on either side
of the November 27 18:00 UTC early close.

**Qualification.** The V2 fixtures use elapsed execution times from order
placement. The cost model accepts 23h59m. V2 measures one minute from the
benchmark observation to execution. A protective exit uses its own quote
clock and the latest collected index. The separate service counterfactual
models market exits and does not reconcile these broker activities.

| Synthetic case | Expected | Observed |
| --- | --- | --- |
| Protective exit after 23h59m | Exclude both legs | One excluded episode, four scored fills, $0.004 fees |
| Entry after 23h59m, still open | Keep sleeve occupied | `unavailable`, `unclosed_or_overlapping_exposure`, no credit |
| Exit executed 14 seconds before close, reported 25 hours later | Count both legs | Six scored fills, $0.006 fees |
| Exit placed 15 seconds before close, executed 15 seconds after | Exclude both legs | Originally six scored fills, now four and $0.004 in scored fees after [regression #495](https://github.com/subculture-collective/mantik/issues/495) |

All three closed cases return `forward_v2_consistency_passed` with fixture
credit. Two earlier winning episodes remain. The post-close execution
changes the scored sample without changing the verdict in this fixture.

Run `mise exec -- go test ./internal/cappedbook ./internal/storage -run 'TestDayPartialActivityAcrossCloses|TestForwardAssessmentV2(DailyAlpha|OpenLateEpisodeDoesNotAbort)' -count=1`.
