# Decision engine evaluation: why #108 keeps failing

**Status: evaluated 2026-12-02; the owner decided all eleven questions on
2026-12-03 (see [Owner decisions](#owner-decisions-2026-12-03)).** The plan
below reflects those answers. No gate was run, no trial was registered and no
retained bar was backtested to write it.

## Method

Nine read-only reviews covered the gate statistics, engine realism, the
strategy library, the forward path, the research and analyst side, the two
recorded gate runs, the data supply, the design and roadmap, and outside
practice. A second reviewer re-checked each review's findings against the code
and recomputed its numbers. Three independent plans were then written and
criticised. Source is `main` at `d43ca88`. Figures marked "estimate" are
arithmetic on recorded trial returns, not reruns. Power figures assume normal
returns and move with the assumed dispersion of trial Sharpe ratios.

## Short answer

#108 has not failed. It has never started: no strategy has passed the backtest
gate, and a non-model strategy needs a pass before a forward window.

Three things are true at once:

1. **The gate measured one run wrongly.** Gate runs did not apply splits or
   dividends to held shares. This distorted fold 1 of the sector gate. Fixed in
   PR #152.
2. **The gate is stricter than anyone chose.** A strategy with a true
   annualised Sharpe of 1.0 passes the first design about 1–3% of the time and
   the second about 10–45%. Buy-and-hold SPY fails the same test in five of six
   recorded folds.
3. **Both tested strategies still show no skill.** Under a corrected,
   better-calibrated test, both would still fail. The recorded failures stand.

Behind those sits a larger gap: the system has no process for finding a
strategy that could pass, and the forward path that #108 is meant to exercise
would not complete a window even after a pass.

## What the record says

| Run | Policy and design | What failed | Reading |
|---|---|---|---|
| Four library gates (Wave 9) | SPY only, `Coverage: false` hard-coded (`scripts/gatecheck/main.go:100`) | Coverage and availability | Could not pass by construction. They say nothing about the recipes. |
| `j3-spy-tsmom-20261201` | v1, 4 folds × 504 sessions, benchmark `cash` | Only the four per-fold DSR checks (0.405, 0.752, 0.667, 0.791) | Fails even with no search penalty (PSR 0.722–0.943). The negative SPY excess was a diagnostic, not a check. |
| `j3-sector-mom-20261202` | v2, 2 folds × 1,100 sessions, benchmark `spy` | DSR in both folds, SPY excess in test and stress, cash excess in fold 1 stress | Fold 0 fails on its own. Fold 1 is distorted by the split defect. |

So there have been two real experiments, not six, and they failed for
different reasons.

## Finding 1: gate runs ignored corporate actions (fixed in #152)

`GateSource.AdjustedBars` returned adjusted bars without the applied actions
(`internal/backtest/gaterun.go:35`). The engine marks holdings at raw prices
and reads splits and dividends only from that list (`internal/engine/engine.go:216-224`),
so held shares were never split and no dividend was credited. Signals and the
SPY reference used adjusted closes and were correct.

Effect on the sector gate: XLB, XLE, XLK, XLU and XLY split 2-for-1 on
2025-12-05. The recorded fold 1 returns for that day are −30.0% (base), −20.2%
and −33.7%. The #108 comment of 2026-12-02 says "holdings were not distorted";
that is wrong.

The verdict does not change:

- Fold 0 has no split and fails DSR (0.804) and SPY excess (−0.031) alone.
- Fold 1 with the split day neutralised (estimate): growth about 1.51 against
  SPY 1.856, DSR about 0.84. Still a failure.
- One failed check, `fold_1/sector-mom-12-1-top3/stress/cash`, exists only
  because of the defect.

The defect is confined to the gate. The forward paper path already carries the
actions (`internal/service/incubation_input.go:53-68`), so until #152 the gate
and the window measured the same strategy differently.

## Finding 2: the gate's bar is not the one anyone chose

Every check is a hard AND across every fold (`internal/backtest/gate.go:220-225`,
`:391`). The DSR arithmetic itself is correct; all six recorded values
reproduce. The problems are in how it is applied.

- **Per-fold instead of pooled.** DSR ≥ 0.95 must hold in each fold separately.
  The source paper applies it once to the whole track record. With two folds
  the false-pass rate is 0.25%, not 5%; with four it is 0.0006%. A pooled test
  on the same sessions would pass a true Sharpe of 1.0 about 50–80% of the
  time, depending on the dispersion rule.
- **The benchmark fails its own test.** SPY's per-fold PSR is 0.817, 0.856,
  0.720 and 0.949 on the first gate's folds, and 0.854 and 0.977 on the
  second's.
- **Cash earns zero.** The cash reference is all zeros and idle cash earns
  nothing (`internal/backtest/gaterun.go:66-70`). Sharpe is on raw returns, so
  the test rewards market exposure, and "excess over cash" only means a
  positive return.
- **The SPY check compares raw compound return.** A long-only book declared at
  gross 0.7 or 0.9 in a zero-interest account cannot match a fully invested,
  cost-free benchmark in a rising market. SPY held at 0.9 gross returns +0.406
  and +0.754 in the two folds against +0.446 and +0.856 required.
- **The search penalty is partly in the declarer's hands.** N counts the whole
  family, but the dispersion is the standard deviation of three hand-picked
  neighbours (`internal/backtest/statistics.go:325-390`). Closer neighbours
  mean a smaller penalty. The family itself is a free-text label; the sector
  gate ran inside the SPY gate's family.
- **Training sessions are thrown away.** Candidates are fixed rules; train runs
  fit nothing and are not scored (`gate.go:359-361`), yet 504 sessions are
  withheld.
- **Returns were price-only**, and action coverage is assembled by hand while
  `Coverage: true` rests on bar counts (`gaterun.go:267`).

Loosening the DSR alone would be a mistake. On the pooled first-gate record
SPY's own PSR is 0.978 and the momentum filter's is 0.983: a pooled Sharpe test
against zero-rate cash would certify diluted index exposure. A corrected gate
needs a benchmark-relative test first.

## Finding 3: neither tested strategy has demonstrated skill

Regressing the recorded daily test returns on the declared SPY series
(Newey-West t, lag 5; a pass at 5% needs t above 1.645):

| Record | Sessions | Beta | Alpha per year | t |
|---|---|---|---|---|
| SPY momentum `ret210`, pooled | 2,016 | 0.37 | +2.47% | +1.04 |
| Same, after an approximate T-bill rate | 2,016 | — | +0.82% | +0.35 |
| Sector momentum, pooled, split day replaced | 2,200 | 0.81 | −0.48% | −0.19 |

The T-bill rates in the second row are annual averages from memory, not
retained data.

Economically, the SPY filter was diluted SPY exposure (flat on 9 to 231 of 504
sessions per fold). The sector strategy behaved as a defensive tilt: it lagged
SPY in 2019, 2021, 2023, 2024 and 2025 and led in 2022 and 2026.

The sector experiment also did not test its own hypothesis. The plan names
monthly 12-1 momentum, but expressions re-rank every day
(`internal/engine/engine.go:470-486`). Turnover was about 21 times equity a
year, costing roughly 1.3% a year: about 5.6 points over fold 0, against a
recorded shortfall to SPY of 3.1 points. A monthly version is a different
strategy with an unknown result; it must not be assumed to pass.

## Finding 4: the strategy supply is narrow and hand-fed

- **No pipeline.** No code proposes a hypothesis, registers it and walks it
  through the gate. Each experiment was a hand-written plan note and input
  file. No roadmap exit ever required a strategy to pass, so #108 inherited
  that outcome silently.
- **Engine limits shaped the experiments.** A 200-day moving average does not
  compile: it costs 202 work units against a budget of 200 per asset, a budget
  divided by the 1,000-asset maximum even for one asset
  (`internal/strategy/spec/spec.go:147-158`). The first gate swapped it for
  210-day return momentum. Expressions have no rebalance cadence. The library
  trend recipe emits negative weights, which abort an unlevered run.
- **Only long-only, beta-heavy strategies are expressible.** No hedged or
  long/short book, no borrow cost model, no volatility targeting above gross 1.
- **The research desk cannot contribute.** Its bars must postdate the model's
  training cutoff, which leaves about 106 sessions, below a 12-month warm-up
  (`internal/research/contracts.go:194`). It has never run a real session that
  produced a strategy.
- **Two engines, one unused for this.** The older research machinery (news,
  claims, reviews, hypotheses, candidates, Kalshi) and the strategy core share
  no code path. None of the older data is a strategy input.
- **Data.** 2,743 daily sessions for 10 ETFs. The backfill refuses dates before
  2016 (`internal/marketdata/backfill.go:35`). Coverage requires a bar on every
  session for every asset, so only full-period survivors can be gated; a stock
  cross-section with entrants and exits cannot. History length is the one
  lever that lowers the required Sharpe without changing the confidence level.

## Finding 5: the forward path would not complete a window after a pass

Of the five blockers in PR #141, two are fixed (#142 walk-forward path, #143
exit lead). The rest, and several new ones, remain:

- **A passed sleeve could not trade.** An incubating sleeve's budget is 5% of
  book equity, about $125. The gate minimums were $733.92 and $515.10 because
  plans price one whole share per name, and the gate compares the minimum with
  the whole balance (`internal/allocation/distributor.go:233`, `gate.go:397-400`).
- **A pass was out of reach by design.** The sign test gives about 10 samples
  in a 90-day window. At the family count of 54 it needs 10 of 10. Nothing
  refuses an unreachable declaration.
- **The assessor cannot see timing skill.** It scores flat-to-flat episodes per
  deployed dollar. A long/flat rule's value lies in its flat periods, which
  create no episodes. A rule that holds SPY, scored against SPY, shows excess
  of about minus costs.
- **The benchmark index is typed in.** Nothing derives it from retained bars,
  and no collector or scheduler exists for the roughly 60 cycles a window
  needs, each inside a one-minute clock.
- **One protective exit voids the window, book-wide.** Safety-worker exits are
  still unclassified, and a breaker on any sleeve flattens all of them.
- **Expired declarations flatten the book.** The safety loop flattens for any
  bound sleeve whose outcome clock has closed, exposed or not
  (`internal/service/incubation_workers.go:348-376`). The analyst sleeves in
  the shared book have deadlines at or before 2026-12-03 20:50Z. Inferred from
  code and retained declarations; the live book was not read.
- **A window freezes its family**, and a later start in the family revokes a
  promotion (`internal/storage/portfolio_admission.go:116-128`).
- **Design and code disagree on the model analyst.** The design lets it qualify
  on forward evidence; `qualification_collection.go:117` refuses it.

## Recommended plan

In order. Sizes: S, M, L.

1. **Correct the record (S).** Done with this note: PR #152 and a correction on
   #108. Declare no further gate until steps 2–4 land.
2. **Finish the measurement fixes (M).** After #152: require whole-calendar
   action coverage with dividends; add a self-check that buy-and-hold of the
   benchmark asset tracks the benchmark series; retain per-run diagnostics
   (worst day, turnover, gross, days in cash, clipped buys); refuse a run with
   an implausible one-day return.
3. **Owner decisions.** Done on 2026-12-03; recorded below and in
   `docs/plans/trading-system.md`.
4. **A new gate policy version (L).** Earlier decisions keep their meaning.
   Integrity checks stay hard ANDs. Score one pooled record of every
   post-warm-up session for fixed rules. Use total return in excess of a dated
   T-bill series. Test alpha against a pre-declared benchmark, with a fixed
   hypothesis budget K that sets the significance level. Print each
   declaration's power at a realistic edge as well as an optimistic one. Ship
   a null-rate test on synthetic returns.
5. **In parallel, make the forward path runnable (L).** Fix sizing,
   protective-exit classification, the unexposed-sleeve loop, the late-fill
   rule and an "aborted for operational cause" outcome. Build a collector that
   computes the benchmark index from retained bars. The window shares the
   existing book, so the safety loop must skip unexposed sleeves and keep
   protective exits per sleeve before any window. Then run one labelled,
   non-qualifying rehearsal under its own issue.
6. **A new forward assessment version (L).** Daily marked returns against a
   benchmark matched on actual exposure, a reachability refusal, and a longer
   window. Treat it as a consistency check; no forward window of this length
   is a significance test.
7. **Widen the supply (M to L).** Rebalance cadence, pending clipped buys, a
   work budget scaled to the real asset count, gross 1.0. Backfill a declared
   multi-asset ETF set with full actions, and add pre-2016 history from a free
   source first.
8. **Register a programme.** K hypotheses including the two already spent,
   each with its forward plan and stated power, run once each. Add a discovery
   epic with the exit "K hypotheses evaluated; at least one admitted, or the
   budget is exhausted and reported", and block #108 on it.
9. **The first pass goes to a forward window, and #108 closes on that.** If the
   budget runs out, report it and stop.

Planned after the first programme, so the engine can make any type of trade:
hedged and long/short books with borrow costs, margin financing, options
through the gate, event-driven inputs (news, filings, earnings), point-in-time
stock membership and rewiring the model desk.

### What this plan does not promise

No reviewer found evidence that a strategy with the needed edge exists in the
space Mantik can express today. Realised appraisal ratios in the record are
+0.37, +0.12 and −0.06. At a true ratio of 0.3, the proposed test passes about
6% of the time on the current history and about 18% on 7,000 sessions. The
plan gives a real edge a fair chance of being recognised. It cannot create
one.

## Owner decisions, 2026-12-03

| # | Question | Decision |
|---|---|---|
| 1 | What a gate pass certifies | Alpha over a pre-declared benchmark: one pooled record, total return over a dated T-bill rate, 5% across the programme. Replaces per-fold DSR and raw SPY excess (the 2026-12-02 choice). |
| 2 | #108 scope | Stays blocked until a gate-passed strategy runs a forward window. A discovery epic comes first. |
| 3 | Rehearsal on paper | Allowed: one labelled window with no qualification credit, under its own issue. |
| 4 | Second paper account | No. The window shares the existing book; cross-sleeve flattening is fixed in code first. |
| 5a | Hypothesis budget | K = 8, counting the two already run. |
| 5b | If K is spent with no pass | 1.0's natural window may run with nothing admitted, and that is reported. |
| 6 | History | Add one pre-2016 source with raw closes and actions, free tier first, cross-checked. |
| 7 | Forward assessment | Daily marked returns against an exposure-matched benchmark over 126 sessions, with a reachability refusal. Replaces the sign test and the 90-day cap. |
| 8 | Supply scope | Multi-asset long-only for the next programme. The engine must be planned to support every trade type. |
| 9 | Model-proposed hypotheses | May use pre-cutoff history if they cite a publication dated before the test window, run once in code, count in K and record the proposer. |
| 10 | Bars-only analyst | Paused: no new analyst windows until it has richer inputs or a qualification path. |
| 11 | Labelling #152 | Engine version bumped to `daily-equity-receivables-v3`. |
| 12 | Action clock (2026-12-04) | Accepted: `alpaca-action-ex-date-open-v1` (#156). An action received after its ex-date counts as known at 09:30 New York on the ex-date. |
| 13 | Dividend pay dates (2026-12-05) | Assumed when missing: `ex-date-median-pay-lag-v1` (#182). A cash dividend listed without a pay date is paid on its ex-date plus the asset's median ex-to-pay lag in exchange sessions, from its retained records that list both dates; an asset without such records still refuses the gate. |
| 14 | Tiingo storage (2026-12-05) | The owner read Tiingo's terms: storing free-tier data for private research is allowed. |
| 15 | Gate source (2026-12-05) | Tiingo for everything: Tiingo end-of-day rows (raw close, `divCash`, `splitFactor`) are the gate's bar and action source for the whole window from 2006 (#160). Alpaca bars and actions stay as a cross-check, and Alpaca records that list a pay date supply each asset's lag for `ex-date-median-pay-lag-v1`. Alpaca's backfill floor is unchanged. |
| 16 | Single source before 2011 (2026-12-05) | Tiingo alone is accepted for 2006-12-29 to 2010-12-31; those bars are labelled single-source in the data and in every run report. From 2011 DoltHub, and from 2016 Alpaca, is the second source, with disagreements retained. |
| 17 | Tiingo publication rule (2026-12-05) | Accepted: `tiingo-eod-daily-2015-ny-v1`. A bar is available at 20:15 New York on its session date; raw fields only. |
| 18 | Hypotheses 4–6 (2026-12-05) | Approved from [the candidates note](k-candidates-h4-h6.md): `rp6-invvol63` (4), `lowvol-sector3` (5) and `tom-spy` (6). Two slots stay in reserve. |
| 19 | XLF spin-off (2026-12-05) | XLF's September 2016 distribution of XLRE shares is treated as the cash dividend Tiingo records, at Tiingo's amount, for hypothesis 5. |
| 20 | Calendar field (2026-12-05) | Approved as engine work under Epic K: the trading day of the month, counted from each end. Hypothesis 6 is registered once it exists, before any SPY bar from before 2006 is read. |
| 21 | Slots 7 and 8 (2026-12-06) | Held for hypotheses that use information beyond prices, such as economic, valuation or earnings data. They stay unregistered until a free source of that data is chosen (#195) and retained under its own publication rule. Until then K is not spent, so decision 5b does not apply and #108 stays blocked. |
| 22 | Non-price source (2026-12-06) | Accepted: the Philadelphia Fed's Real-Time Data Set for Macroeconomists (RTDSM), under its terms for research use ([note](../research/non-price-data-source.md), #195). Monthly-vintage series only: `EMPLOY`, `IPT` and `PCPI`. |
| 23 | RTDSM publication rule (2026-12-06) | Accepted: `philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`. A monthly vintage counts as known at 09:30 New York on the first NYSE session of the next month. |
| 24 | Hypotheses 7 and 8 (2026-12-06) | Approved from [the candidates note](k-candidates-h7-h8.md): `cpi-filter-spy` (7) and `tbill-filter-spy` (8). Hypothesis 8 is registered once strategies can read the cash-rate series (#205) and the gate takes that series from the Board (decision 25), before any of the Board's T-bill rates is read. |
| 25 | T-bill source (2026-12-06) | Option 3 of #198: the gate's 3-month T-bill rate comes from the Federal Reserve Board's H.15 release, through its Data Download Program, under `frb-h15-tb3-second-weekday-1700-ny-v1`, which keeps the FRED rule's clock. No new FRED fetches. Retained DTB3 rows and past runs stay as recorded; deleting the stored DTB3 copies is a separate decision. |
| 26 | Retained data (2026-12-06) | Mantik is a private internal tool, so nothing retained is deleted over a provider's terms. The stored `DTB3` copies stay. So does the Board's whole H.15 file, including the third-party series it carries to 2016 (Moody's, swap and eurodollar rates). Remove only things nothing uses. What may be published is unchanged: provider values such as Tiingo prices stay out of Git, issues and PRs. |
| 27 | Conversation model (2026-12-06) | `mantik converse` moves from the retired Switchyard route (`openai/gpt-6.1-sol`) to the subscription adapter with `claude-opus-5-5` ([supervision tools](../reference/supervision-tools.md#conversational-tool-routing)). |
| 28 | Probe as established strategy (2026-12-06) | For #24's model-outage observation, the #107 lifecycle probe position counts as an established strategy ([runbook](../runbooks/model-outage-observation.md)). It earns no qualification credit. |
| 29 | Unsent protective exit (2026-12-07) | Keep the ten-minute rule: a protective exit stopped after its intent and before its POST stays reserved until an operator runs `resolve-absent` on a ten-minute-old intent. Round 4 of the [recovery drill](../runbooks/paper-recovery-drill.md) measures the gap; the owner decides from that result whether exits get a shorter rule confirmed with the venue. |
| 30 | Unsent submissions (2026-12-07) | Replaces 29; the owner delegated the choice. Round 4 measured 626 and 628 seconds without a working exit, and one unresolved submission stalls every exit in its book until an operator acts. Now a lookup that still finds no venue order two minutes after the intent was retained records the submission as rejected, so sync releases the reservation and the safety worker routes a new exit without an operator. `resolve-absent` keeps the same two-minute floor. The next drill's rounds 1 and 4 measure it. |
| 31 | Social sources (2026-12-07) | #14 starts with Bluesky: free, no key, with deletions and reposts. Edits count only for sources that have them. X is the second source once the owner buys credits; the owner's X app credentials are stored outside Git and were checked valid. Plan and prices: [source note](../research/social-and-copy-sources.md). |

The work is tracked in Epic K #154 (discovery programme, #156–#164), Epic J #57
(forward path, #165–#169) and Epic L #155 (every trade type). #108 is blocked
on #164, #166 and #169.

The power figures behind these choices assume normal returns and about 2,480
scored sessions. At K = 8 each test needs an alpha t of about 2.5. It passes a
true appraisal ratio of 1.0 about 74% of the time and 0.5 about 18%.

## Not examined

- Engine run time at stock-universe scale.
- Whether the paper account pays cash interest.
- Any pre-2016 data source, its terms or its quality.
- The demotion half of #57's exit.
- The live book's state.
