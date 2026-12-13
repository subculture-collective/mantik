# Mantik roadmap to 1.0

Mantik 1.0 is an isolated paper-trading service supervised from the terminal.
It trades a portfolio of strategies on its own, in Alpaca paper trading:
- code makes and enforces every money decision;
- a model researches, proposes and tests strategies with tools.

The book starts at $2,000 and receives $500 every other Friday. It holds a
library of well-studied strategies, including multi-leg options, plus evolved
ones and Kalshi prediction markets. 1.0 ends with a correct, honestly reported
paper run of at least six months. 2.0, live trading, starts only after the
portfolio beats SPY after costs over that run.

The approved design is [the trading system design](plans/trading-system.md).
The [research loop plan](plans/research-loop.md) (2026-12-11) joins its parts into
one daily loop: scan, theory, history check, forward trial, plan and feedback.
[Kalshi in the decision engine](plans/kalshi-decision-engine.md) (2026-12-12)
puts Kalshi strategies through the same lifecycle in their own paper book;
Kalshi, like stocks, goes live only after its paper results prove profitable.
The work is tracked in
[roadmap #47](https://github.com/subculture-collective/mantik/issues/47).

**Implementation status, 2026-11-16, America/Chicago** (schema 127 on this branch; merge state is tracked in #47).

The #51/#56 follow-up merged in [PR #134](https://github.com/subculture-collective/mantik/pull/134)
as `6e9e773`; all five hosted checks passed on tree-matching head `14a258d`.
Epic D (#51) is complete with [snapshot-specific minimum-capital evidence](reference/strategy-minimum-capital.md)
for the complete declared 3-ETF / 7-stock scopes, preserving the four original
failed gate receipts and each predecessor-cent refusal. It also starts a
[separate Kalshi notional settlement check](reference/kalshi-paper-check.md):
one real-source pre-close forecast, modeled taker fill and canonical pending
calibration record are retained. Kalshi settled that market YES on 2026-11-18;
the settlement and its score (Brier 0.68) were recorded on 2026-11-27, and the
owner closed #56 that day on that one diagnostic trade. Neither diagnostic
grants strategy admission or qualification.
#25's current accounting follow-up adds explicit modeled fill details for new
financial ledgers and exact fractional broker-fill cash attribution in the
[owner book readback](reference/owner-book-controls.md#per-fill-cash-attribution).
Historical receipts retain their bytes and unknown details. The broader
attribution acceptance stays open; this branch does not supply social/copy
provider evidence, operational qualification or the owner walkthrough.

Wave 1 merged in [PR #118](https://github.com/subculture-collective/mantik/pull/118)
at schema 118. Wave 4 adds [resumable stock backfills](reference/daily-backfill.md),
the [asset-identity universe](reference/stock-universe.md), and
[indicative option observations](reference/option-data.md), in one PR per issue.
Their current merge and check state is tracked in
[roadmap #47](https://github.com/subculture-collective/mantik/issues/47).
These implementations do not establish release or strategy qualification.

Wave 9 adds [recorded gate decisions, sleeve sizing and persistent order risk](reference/portfolio-gates-and-risk.md) for #72–#74 in one combined PR. Gates retain every failed check and skip historical testing for model-driven versions. The distributor sizes from local equity, and the capped order path enforces fixed limits and operator controls. The base-library check records four rejections on retained real SPY prices; synthetic historical clocks and one-ETF coverage earn no admission. Current merge and epic state remain in #47.

Wave 10 joins [incubation decisions, capped sizing and paper reconciliation](reference/incubation.md),
adds [indicative option structures with reserves and Greek limits](reference/option-structures.md),
and runs the [bounded advisory research desk](reference/research-desk.md) for
#77, #84 and #86 in one combined PR. The retained real desk session used eight
subscription calls and recorded four trials; its backtest had no eligible
historical observations and stayed in cash. That exercise proves the tool and
retention path, with no strategy performance or qualification credit. The four
failed base gates remain rejected, and first protected paper positions remain
#107.

Wave 11 core merged in [PR #130](https://github.com/subculture-collective/mantik/pull/130):
prospective declarations (#78), daily evidence reviews (#83), book-specific
health admission and protective supervision (#90), and bounded spec evolution
with durable family accounting (#103). The source and merge trees match, and
all five hosted checks passed. The journal-capacity and recursive review
findings were repaired in [PR #131](https://github.com/subculture-collective/mantik/pull/131),
merged as `4d48a75` after all five hosted checks and code/security reviews
passed on exact, tree-matching head `36fc91b`.

PR #131 also adds the [forward-only analyst](reference/model-analyst.md)
for #93, [option strategy recipes](reference/option-library.md) for #101/#102,
and [compiled prospective assessment](reference/forward-assessments.md) for #92.
The analyst cannot choose quantities, stops or orders. Qualification uses a
separate compiled collection boundary; ordinary incubation remains ineligible
for qualification credit. The option recipes run through the indicative
OptionBook lifecycle with reserves and holding-time Greek checks. Their
synthetic lifecycle tests do not satisfy #85's real paper open/close requirement.
For #101, the owner approved [separate retrospective research](reference/option-retrospective.md)
using selected 2024/2025/2026 archived prices, original acquisition clocks and
an explicit assumed historical-availability policy. Six cash-book scenarios
include a completed round trip for each income recipe, retained limit refusals
and an open covered liability at one horizon. This supplies the agreed
retrospective exercise, with no continuous-history, historical-membership,
operational admission or qualification claim.

The [multi-leg paper source integration](reference/alpaca-mleg-paper.md) for #85
adds callable `alpaca-paper --action mleg-open` and `--action mleg-close` routes,
with dedicated OptionBook admission, immutable lifecycle custody and a
shorts-first fallback. Only synthetic transport checks accompany this source;
the actual paper iron-condor open and close remain unperformed, so #85 remains open.

The [daily brief](reference/daily-brief.md) for #99 derives its numbers from
finalized records and retains notification retry receipts. The
[owner terminal controls](reference/owner-book-controls.md) for #100 require
authenticated confirmation and report the original action receipt alongside
current state. Both paths preserve logical journal versions after checkpoints
and use verified original-command replay for SQL views. Receipt-mode books
require an owner attestation for each deposit and receive no automatic credit
for elapsed schedule dates. The actual owner walkthrough remains unperformed.

Wave 5 adds the opt-in [daily-bar worker](reference/daily-bars-worker.md) for
#95 and the [independent SPY comparison](reference/spy-comparison.md) for #94
in one reviewable change. The connected collector check uses disposable storage.
The follow-up independent check resolves the close-convention mismatch with
retained primary-exchange prices and an independent free reference. All 2,733
sessions pass at the unchanged 5 bps tolerance (one explained SIP gap uses a
separately verified Nasdaq close). The original raw-SIP failure remains a
diagnostic; this is not a silent change to strategy-engine prices. The complete
report and merge state are tracked in [#94](https://github.com/subculture-collective/mantik/issues/94).

Wave 1 now supplies a separate stock-paper adapter (#59), the indicator
library decision (#60), public Kalshi collection (#80), and bounded
subscription research calls (#82). [The adapter references](reference/README.md)
record their commands, evidence and limits. The indicator decision selects
MIT-licensed `markcheno/go-talib` with real adjusted-SPY parity observations;
the pinned adapter and maintained parity tests were delivered in #76.

The new strategy core now has:

| Delivered | Issues and evidence | Boundary |
| --- | --- | --- |
| Free-data coverage assessment | [A1 #58](https://github.com/subculture-collective/mantik/issues/58#issuecomment-6870787280) | Recorded read-only provider observations; no order-enforcement proof. |
| Historical daily-bar client, point-in-time store and adjusted reads | A2–A4, #61–#63; merged PRs #109–#111 | Exact decimal prices and asset identity; the independent SPY check remains #94. |
| Strategy interface and daily engine | B1–B2, #64–#65; merged PRs #112–#113 | Point-in-time decisions, next-session fills, costs and corporate actions; one stock strategy per simulated run. |
| Deposits and time-weighted returns | B4 #67; merged PR #114 | Scheduled capital flows are separate from profit in the simulated book. |
| Daily trial registry | D1 #68; merged PR #117 | Append-only attempts, daily returns, lineage and search totals; Wave 8 adds diagnostics and Wave 9 records gate decisions. |
| Cash and margin account rules | [B3 #66](https://github.com/subculture-collective/mantik/issues/66); merged PR #115 | Settled cash, T+1, ordinary-equity margin and coded refusals in the simulator; broker enforcement remains untested. |

The paper ledger, execution worker, protective exits, feed custody, archives,
retention, prospective evaluation rules and terminal supervision remain as
earlier foundations. The prospective declaration and compiled assessment paths
now join these contracts to the strategy core, with legacy threshold replay
retained. Merged
implementation and fixture tests do not establish real-quote execution or
qualification.

The provider assessment, indicator comparison, and connected adapter checks
are real observations with the scope documented in their references. The new
engine and account tests use synthetic fixtures. The SPY historical-accounting exit is recorded in #105, with its synthetic availability-clock limitation. First real-quote paper positions and the natural qualification window remain open; no funded portfolio run is claimed here.

On 2026-11-13 the owner changed direction: away from deepening threshold-specific
contracts, toward a general strategy core on real data. Mantik replaces Augr.
Augr's workflows were reviewed and evaluated rather than ported
([review](https://claude.ai/artifact/TSXsuuFA5WPgSBAQMb3dJ1), private).

The [2026-10-27 delivery audit](research/1-0-delivery-audit.md) records the
earlier baseline.

Issues, pull requests and the project board moved to GitHub on 2026-11-10 and
were renumbered. Dated audits under `docs/research/` keep their original Gitea
numbers; each GitHub issue names its Gitea original in its first line.
Three-digit pull request numbers in the plans (#100–#385) are Gitea history;
#1, #2 and #38 onward are GitHub.

## Release definition and scope

The [1.0 release gate, #34](https://github.com/subculture-collective/mantik/issues/34),
is the acceptance index. A safety or functional failure blocks release. Minimum
evidence and stop criteria are declared before the natural run, and an
insufficient or curtailed run remains incomplete.

1.0 and 2.0 have different bars:

- **1.0** needs the whole system to run correctly and report honestly through
  a natural paper window of at least six months, whether or not it beat SPY.
- **2.0 (live trading)** starts only after the portfolio beats SPY. The measure
  is total return after all costs, time-weighted, over that window.

Operational reliability, strategy performance and statistical qualification
stay separate conclusions. Losses and insufficient samples must be visible. A
test fixture never earns qualification credit.

The design's decisions apply to every issue:
- free market data;
- models through the owner's Claude and OpenAI subscriptions;
- a $2,000 capped book inside the $100,000 Alpaca paper account;
- cash and margin account rules;
- options and margin in 1.0;
- reuse of open-source strategy code;
- one lifecycle for every strategy.

The design replaces the earlier rule that the first lifecycle use a single
native baseline. 1.0 now runs a strategy library on purpose, but every strategy
must earn its capital through the same gates.

## Delivery order

[Roadmap #47](https://github.com/subculture-collective/mantik/issues/47) holds
the full order, waves and critical path. Its epics:

| Epic | Implemented work issues | Result still required to close the epic |
| --- | --- | --- |
| [A #48](https://github.com/subculture-collective/mantik/issues/48) Free point-in-time market data | 10/10 | Closed after the explicit primary-close SPY reconciliation; delisted-stock and indicative-option limits remain |
| [B #49](https://github.com/subculture-collective/mantik/issues/49) One strategy interface and engine | 5/5 | Closed after the real-price SPY accounting check in both account types with deposits (#105) |
| [C #50](https://github.com/subculture-collective/mantik/issues/50) Base strategy library for stocks | 6/6 | Closed under the owner-approved recipe ports and pinned reference tests |
| [D #51](https://github.com/subculture-collective/mantik/issues/51) Trial registry and backtest gate | 4/4 | Closed after PR #134 joined the original four failed gates to full-basket fractional cent boundaries over the declared reviewed snapshot; no qualification credit |
| [E #52](https://github.com/subculture-collective/mantik/issues/52) Real-quote paper trading on the capped book | 5/6 merged | First protected real-quote positions (#107); the runner alone does not complete that exit |
| [F #53](https://github.com/subculture-collective/mantik/issues/53) Overseer and daily brief | 3/4 merged | Daily review, health admission and daily brief are merged; #100 still requires the actual owner walkthrough |
| [G #54](https://github.com/subculture-collective/mantik/issues/54) Options and multi-leg strategies | 4/5 merged | Multi-leg source and recipes merged; #85 still needs actual paper open/close evidence |
| [H #55](https://github.com/subculture-collective/mantik/issues/55) Model research desk | 5/5 merged | Closed after the forward-only analyst and retained research/evolution sessions |
| [I #56](https://github.com/subculture-collective/mantik/issues/56) Kalshi decision engine | 3/3 | Closed 2026-11-27 on owner approval after one diagnostic taker trade settled and was scored; no maker fill, accuracy or qualification credit. Nothing runs it on a schedule yet |
| [J #57](https://github.com/subculture-collective/mantik/issues/57) Forward qualification and promotion | 2/3 merged | Declarations and automatic assessment merged; the natural forward assessment remains #108 |

After the epics, the remaining acceptance issues close in this order:

1. [#25](https://github.com/subculture-collective/mantik/issues/25)
   Attribution, including the gross amount, fee and share quantity on every
   fill.
2. [#24](https://github.com/subculture-collective/mantik/issues/24)
   Conversation.
3. [#14](https://github.com/subculture-collective/mantik/issues/14) and
   [#15](https://github.com/subculture-collective/mantik/issues/15) Social
   intake and copy-follow, once the owner's provider accounts exist.
4. [#26](https://github.com/subculture-collective/mantik/issues/26) Recovery
   drills.
5. [#27](https://github.com/subculture-collective/mantik/issues/27) Release
   candidate.
6. [#28](https://github.com/subculture-collective/mantik/issues/28) Natural
   paper window.
7. [#34](https://github.com/subculture-collective/mantik/issues/34) 1.0 audit.

#20–#22, #30–#33 are closed. #32 was closed by the owner; #20–#22 and #33
were superseded by roadmap #47 on 2026-11-13. Their closed state does not
complete the replacement epics or their acceptance checks.

## Next steps

After PR #134, 47 of 51 work issues are closed. Epics A, B, C, D and H meet their
stated exits. These are the four remaining work units. This describes
dependencies, not pickup approval, deployment or provider access. Check #47 and each issue's
current blockers before starting work.

| Work | Prerequisites and remaining outcome |
| --- | --- |
| [G3 #85](https://github.com/subculture-collective/mantik/issues/85) Multi-leg paper orders | Source integration adds [durable open/close and safe fallback](reference/alpaca-mleg-paper.md); actual paper iron-condor open/close evidence remains outstanding. |
| [F4 #100](https://github.com/subculture-collective/mantik/issues/100) Owner controls | Code and checkpoint-aware verification are merged; the actual human terminal walkthrough remains unperformed. |
| [E6 #107](https://github.com/subculture-collective/mantik/issues/107) Protected paper positions | Requires eligible strategies, fresh regular-session quotes, protected execution and owned-fill reconciliation. |
| [J3 #108](https://github.com/subculture-collective/mantik/issues/108) Natural forward assessment | Run a declared incubating base-strategy window to its actual end and record an evidence-backed promotion or rejection. |

PR #131 completes #92 on the original thirteen-issue critical path. Its
remaining issue is #108. The capital branch reaches
the incubation runner through the capped book, distributor and risk checks. The separate SPY data
and engine exits (#94 and #105) are recorded; they do not establish real-quote
execution or forward qualification.

### Access and evidence still needed

- **Alpaca access:** the separate paper-order adapter supports the existing
  OAuth profile. On 2026-11-15 it placed and canceled one nonmarketable SPY
  paper limit order and reported zero position differences against its
  preflight snapshot. `alpaca.NewReadClient` supports OAuth or key/secret
  credentials for market-data reads. Fresh account, permission, source and
  quote observations remain necessary before any new paper execution.
- **Data coverage:** [the #58 observations](https://github.com/subculture-collective/mantik/issues/58#issuecomment-6870787280)
  found delisted-symbol bars but incomplete discovery of delisted companies,
  reused tickers and indicative-only option snapshots. #89 must retain those
  universe limits; no survivor-bias-free stock history is claimed.
- **Engine scale:** the [engine reference](reference/engine.md#limits) records
  per-decision view rebuilding and quadratic growth with session count. Its
  documented 11-year single-asset run takes about 45 seconds. The Wave 9 gate exercise is bounded to 520 sessions, two folds and two neighbours per recipe. Larger repeated searches still need profiling.
- **Provider accounts:** social intake and copy-follow (#14, #15) still wait
  on the owner's accounts. They remain in the 1.0 scope.

The SPY data/accounting results (#94, #105) are recorded. The next acceptance results are protected real-quote paper positions (#107) and a recorded forward promotion or rejection (#108); both remain open. The six-month natural window
(#28) follows the isolated release candidate (#27); it has not been credited by
these implementation issues.

## Delivered foundations and historical milestones

The old M0–M7 headings described the original build order. Their issue history is
retained; the active milestone titles now describe the 1.0 exit gates above.
The Historical issues column keeps the original Gitea numbers.

| Foundation | Historical issues | Delivery boundary |
| --- | --- | --- |
| Service, library, corpus assessment, datasets and replay | #1, #3–#6, #28 | Delivered contracts and retained evidence; no automatic market qualification. |
| Durable routing, timers, delivery and capability readiness | #7–#10 | Delivered within their fixture/operational contracts; financial protection still needs #26 acceptance. |
| Price/calendar and news ingestion | #11–#12 | Delivered adapters/recorded contracts; access, cadence and enabled runtime must be verified for the selected release. |
| Structured research, hypotheses, isolated workers and generated candidates | #15–#18 | Delivered recorded/isolated contracts; the new core's research desk and integrated runtime remain in epics H and E. #33 is superseded. |
| Read-only terminal supervision | #22 | Delivered inspection views; conversational direction and economic attribution remain #24/#25. |

The [research contract audit](research/research-contract-acceptance.md),
[candidate evaluation audit](research/candidate-evaluation-acceptance.md) and
[terminal supervision audit](research/terminal-supervision-acceptance.md) retain
their original evidence boundaries. The obsolete PR-by-PR roadmap appendices
have been removed; maintained reference contracts and Git/PR history retain that
implementation detail.

## After 1.0

Alpaca remains the intended eventual real-money destination. A later live stage
requires predeclared prospective profitability/risk evidence, separate account
and credential/environment identity, broker order/reconciliation qualification,
independent capital/protection limits and explicit bounded operator activation.
Paper qualification is evidence for that review, never authorization for live
orders. Broad venue expansion and a language rewrite are not 1.0 prerequisites.

Research, evaluation and operations retain separate authority. Operations acts
only on finalized applicable decisions and must work without models. Keep local
checks, exact-head PR CI, merged-main CI, deployment, runtime observations and
natural qualification distinct. Preserve original source/evidence, idempotence,
failures, source hashes and recovery receipts outside Git; do not import or alter
existing Augr financial state or replace current pilots/Switchyard resources.
