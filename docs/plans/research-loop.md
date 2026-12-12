# Research loop: scan, theory, test, plan

Status: route and build order chosen by the owner on 2026-12-11. This plan
joins parts Mantik already has into one daily loop. It works inside the
[trading system design](trading-system.md) and changes none of its anti-goals.

## What Augr did

Augr found stocks, wrote theories about them, tested them and made trading
plans. Its pieces, and what each got right or wrong:

| Stage | Augr | Verdict |
| --- | --- | --- |
| Scan | Weekly universe refresh from Polygon; a pre-market screen (price $5–500, 500k shares a day, top 30 by volume, momentum and volatility); hourly gap and mover scans; news, social, earnings and SEC 8-K scanners | Right idea. Every run looked at the whole market, not a fixed list. |
| Theory | A model wrote each stock's rules as JSON over about 30 indicators; a 12-role debate turned a stock into a trade plan | Typed rules were right. Model-set sizes and stops were not. |
| Test | Five years of daily bars, 20 random variants, kept anything with Sharpe at least 0.5, drawdown under 20%, 10 trades and a 6-month/3-month walk-forward check | Too weak. Many model rules times 20 variants, judged with no allowance for how many were tried, finds luck. |
| Plan | An allocator (35% target exposure, 20% cash) and paper orders through Alpaca | Never ran: discovered strategies were created paused and nothing switched them on. |
| Feedback | Nightly re-sweeps and a weekly tournament | Fitted the same history again; never used forward results. |

Augr also had two or three parallel discovery paths, about 50 scheduled jobs and
files of 3,700 lines. Mantik keeps the loop and drops the rest.

## What Mantik has today

Mantik has most of the parts. Nothing joins them.

| Stage | Existing part | Missing link |
| --- | --- | --- |
| Scan | A liquidity screen (`stock-universe`: at least $5 and $1 million traded a day over 20 sessions); live quotes and history through the service; social and SEC intake | The screen runs by hand on a frozen list. Research only looks at held, watched and followed stocks. |
| Theory | Investigations that write a note per stock; typed strategy specs ([`internal/strategy/spec`](../../internal/strategy/spec/spec.go)) and library recipes; the research desk, which composes specs and backtests them | Notes end in prose. Nothing turns a note into a spec. |
| Test | The trial registry, the backtest gate and the research programme | All by hand. Owner decision 9 keeps a model's theory off history unless it cites an earlier paper. |
| Trade | Incubation, which runs specs, recipes and analyst cycles on the capped paper book; qual-collect and the supervisor | Only hand-written inputs reach it. |
| Judge | Forward declarations and the 126-session forward assessment | Its pass rule needs a gate pass first. |
| Plan | The capital distributor, risk limits and the daily brief | The brief shows what happened, not what the book will do next. |
| Learn | Outcomes and evaluations | Nothing feeds them back into the next theory. |

The programme has run twelve ideas on history and none passed. The test is
working; the supply of ideas and the path to paper trading are what is
missing.

## Owner decisions, 2026-12-11

- **Forward paper trials.** A model's theory earns money only through forward
  paper results. A quick history check ranks theories; the ones worth trying
  trade small paper positions; their forward record alone faces the strict
  test. Decision 9 stays: no model theory earns credit from history.
- **Build it in order,** one pull request per step, each merged and deployed as
  its checks pass.

## Owner decisions, 2026-12-12

- **The rehearsal keeps its $2,000 book.** The #169 rehearsal stays on its
  capped book.
- **Trial budgets come from the paper account's balance,** not a fixed amount.
  The existing capital distributor sizes the trial pool from the Alpaca paper
  account's equity at each cycle, without margin, less the capital other books
  such as the rehearsal already hold. Its existing shares apply: the trial
  pool is 5% of that balance, shared equally, with at most 1% per trial. On
  2026-12-12 the account held $100,110; less the rehearsal's $2,000 that is
  $981 per trial with up to five running, or $613 each with eight. A strategy
  that passes its forward test moves to the qualified share: 65% of the
  balance, split by inverse volatility, at most 20% per strategy and 5% per
  stock. The rest stays cash. Step 4 adds a book funding mode that reads this
  balance instead of a fixed opening amount.
- **Trials run on a second paper account.** The owner created it on
  2026-12-12, and the trial book `trial-book` opened on it with $100,000.
- **Promoted strategies have no time limit.** A strategy that passes its
  forward trial holds a position as long as its rule says; its breakers,
  reviews and the book's brakes still apply.
- **Trial positions run to the end of the trial.** A trial holds each
  position as long as its rule says, with no limit per position, and sells
  everything 5 days before its window ends. Its outcome deadline is 14 days
  after the window's end, not 90.
- **A trial needs at least two decisions,** counted as the days its rule
  bought a stock it did not hold. A rule that buys once and holds to the end
  is one bet and fails; a rule that keeps swapping stocks without going to
  cash counts each new stock. (Recommended and applied 2026-12-12, before any
  trial was admitted; the owner can lift the minimum.)
- **Data does not block a later try.** A history-check drop for the theory's
  data (a stock not listed and tradable, too little history, or a corporate
  action the check cannot adjust for) gives no verdict, so a later theory with
  the same rule is checked again.
- **Desk declarations leave out the outcome counts,** so the desk keeps seeing
  only data after its model's cutoff.

## The loop

Each step runs by itself on a schedule. A model writes theories and
explanations. Code decides everything that touches money, as the trading
system design requires.

### 1. Scan (after each close)

Built: [market scan](../reference/market-scan.md). It leaves out figures across
a split rather than adjusting prices, adds back cash distributions, and screens
liquidity on the sessions before the scanned one.

A service worker, after the close on every trading day:

1. Refreshes the list of active, tradable US stocks and ETFs from Alpaca.
2. Adds the day's bars for all of them to the daily bar store, keeping about a
   year per stock. The first run backfills the year.
3. Applies the liquidity screen to the whole list.
4. Ranks the liquid stocks by the day's move, volume against its 20-day
   average, opening gap, and new 52-week highs and lows.
5. Records the scan: its date, inputs, screen and ranked lists.

Research reads the latest scan. After followed posts, held and watched stocks,
it adds the top scan picks to its queue, each with the question the scan raises
("It rose 14% on five times its usual volume. Why?"). Open-ended social and SEC
intake add their own events to the same queue. The terminal app shows the scan
and can investigate any row.

### 2. Theory (each investigation)

An investigation may end with up to three theories. Each is a typed spec: a
library recipe or an expression over the reviewed operators, the stocks it
trades, its holding cadence, and the reason in one sentence. A spec that does
not compile is dropped and the reason is kept. Theories are stored with their
note, their proposer (model and version) and the evidence the model read.
They cannot place orders, set sizes or activate anything.

Built: a kept theory reads only daily bars and its own stocks as a fixed
universe, the data step 3 has. Theories that need macro series, cash rates
or option chains are dropped with that reason. See
[theories](../reference/theories.md).

### 3. Quick history check (when a theory is stored)

Code runs each new theory through the engine on the stored bars: walk-forward,
costs at the account's size, and a few neighbours. It is a filter, not
evidence:

- The score is discounted for every theory tried so far (a deflated Sharpe
  ratio over the trial registry's count).
- Results after the proposing model's training cutoff are reported apart from
  those before it, because the model may remember the earlier prices.
- A theory that does not trade, cannot hold a position at the book's size, or
  loses after costs is dropped. The best of the rest become leads.

Nothing from this step counts toward qualification.

Built, released as v0.1.19: [theory history check](../reference/theory-check.md),
behind `serve --theory-check`. Each kept theory gets a base run at the
engine's default cost, a stress run at 20 basis points of slippage and two
neighbours, on about five years of daily bars and a $1,000 cash account. It is
dropped when it never trades or holds a position, asks for a short position,
loses at either cost, or loses over at least 60 sessions after the proposing
model's training cutoff.
The rest are leads, scored by a deflated Sharpe ratio. The record shows the
base run by calendar year; with nothing fitted, that is a view of the run, not
a walk-forward test.

Decisions made while building it:

- **Action dates.** Splits and dividends read at check time are dated with
  the backtest gate's rules (`backtest.GateActions`): known at 09:30 New York
  on the ex-date, and a missing pay date set by the stock's median pay lag.
  Without that, actions read today would be invisible to every past decision.
- **Bar clocks.** The check gives each bar its 20:15 New York clock in memory
  itself. `marketdata.ApplyPublicationRule` refuses every revision after the
  first, because a correction's publication time is unknown, and the check
  reads the latest stored revision. Its record says so.
- **Neighbours.** Two runs, every window halved and every window doubled,
  rather than one run per window. Each starts after its own warm-up.
- **Drops, not failures.** A stock Alpaca does not list as tradable, a
  spin-off or other in-kind action in the window, and fewer than 126
  sessions after warm-up drop the theory, because trying again cannot help.
- **Provider errors.** An Alpaca or store error is recorded as a failed
  attempt only after at least 3 cycles in a row over at least 2 hours on the
  same theory, so a short outage does not use up attempts. A check that runs
  past 30 minutes is recorded as failed. A failed attempt is retried after an
  hour, at most 3 attempts in all.
- **Unlevered cash account.** The plan said to run with `Unlevered: false` so
  that a short target becomes a refusal. On a cash account that also refuses
  every fully invested buy, because the order cannot pay its own slippage, so
  a gross-1 theory never trades. The runs are unlevered instead, as the
  research desk runs them: each buy is limited to settled cash after costs.
  The engine stops an unlevered run at a short target, so a theory that asks
  for a short position is dropped.
- **Deflation inputs.** n and the spread of Sharpe ratios come from the
  stored checks, not the trial registry, so they count theories rather than
  runs.
- **Requests.** The check's own Alpaca client waits 2 seconds between
  requests, and the asset list is read at most every 12 hours.
- **Credentials.** The check uses `--market-scan-credentials-file`, which may
  now be given without `--market-scan`.
- **Skipped runs.** When the base run never trades or never holds a
  position, the stress and neighbour runs are skipped.

### 4. Forward trial (from the next session)

Code admits leads to the trial pool, up to a fixed number at a time. Each lead
gets a forward declaration made before its first trade: a 126-session window,
its benchmark and at most 1% of the trial account's equity. The trial pool's daily cycle collects
bars and quotes and stages every running trial for the supervisor, so trials
run on the existing incubation, safety and ledger code, with protective exits.

The terminal app and the daily brief show each trial: when it started, what it
holds, what it plans to buy or sell at the next cycle, and its forward record.

### 5. Forward test and plan (at the end of each window)

At 126 sessions the forward assessment scores the trial's daily returns
against a benchmark matched to its exposure. A new forward-only policy uses the
forward t alone, at a level divided by the number of trials admitted in the
same forward programme. That is the same family-wise rule as the backtest gate,
charged where the evidence is.

- **Pass:** the strategy is qualified. The capital distributor gives it a
  sleeve in the qualified share on the trial book, and its targets join the
  daily plan.
- **Fail:** the window ends with no credit, and the trial's outcome records
  which theory, check and trial failed, and why.
- The overseer keeps watching a qualified strategy and demotes it on drawdown
  or decay, as it does today.

The programme is every forward trial recorded when a trial is assessed. Its
size only grows, so the bar cannot be lowered after a result is seen.

### 6. Learn

Every theory keeps its whole record: the note, the history check, the forward
record and the outcome. The next investigation of a stock reads the theories
already tried on it. The research desk reads which kinds of theory passed or
failed. A theory that failed is not proposed again.

Built, not yet released:

- **Theory records.** `GET /v1/theory-records`, by stock and by strategy ID,
  join each theory's set, history checks, forward trial and outcome into one
  record with a stage and a reason, built when asked from the immutable rows
  ([reference](../reference/theories.md#theory-records)). The terminal app
  shows the stage in Research → Theories, a RECORD section in each theory, and
  `t` on a stock opens every theory tried on it.
- **Repeats.** A theory that repeats an earlier one is dropped when its set is
  stored, by the history check before it reads anything, and by admission
  ([reference](../reference/theories.md#repeats)).
- **The next investigation.** `investigate` and `research` give the model the
  theories already tried on the stock, with their stage and reason, in a
  bounded `<tried_theories>` block it may not cite
  ([reference](../reference/theories.md#in-the-next-investigation)).
- **The desk.** `GET /v1/theory-outcomes` and `mantik theory-outcomes` count
  kept theories by stage, per kind, signal and cadence; Research → Theory
  outcomes shows them. A research desk declaration may carry them as
  `theory_outcomes` ([reference](../reference/research-desk.md)).

Decisions made while building it:

- **What a repeat is.** The same rule on the same stocks: the strategy the
  spec compiles to with its name ignored, plus the sorted stock list. The
  strategy ID alone includes the name, which the model can change, and leaves
  out the stocks. The same rule on other stocks is a new theory, so a rule
  that failed on one stock can still be tried on another.
- **What blocks a repeat.** Any earlier kept theory with a verdict or still
  being tested: waiting, checking, dropped by the check, a lead, in a trial,
  passed, failed or aborted. Blocking more than failures keeps a copy from
  counting twice in the deflated Sharpe's number of theories and from
  becoming a second trial of the same rule. A theory whose three check
  attempts all failed has no verdict and does not block.
- **Failed.** Dropped by the history check, for any reason, or a forward trial
  that failed. `aborted_operational` is not a failure, since an outage says
  nothing about the theory, but it still blocks a repeat: a rule gets one
  forward trial, as the database already allows one trial per strategy ID.
- **No migration.** A repeat is a dropped theory or a dropped check with a new
  optional `repeats` field, so the schema stays at 140 and an older release
  reads the rows.
- **Prompt limits.** At most 10 tried theories in 6 KiB, failures first, a
  spec only when it is at most 600 bytes and a reason cut to 240 characters.
  The evidence keeps its own 30 KiB.
- **Desk input.** The desk runs on its own database, so the counts reach it
  through its frozen declaration, an optional field that leaves older
  declarations' hashes and prompts unchanged. Counts only: kinds, signals
  read from a score's operators, and cadences, with no model text. The counts
  come partly from history before the model's cutoff, so they are context, not
  evidence, and the field can be left out.

## What this costs

A forward trial takes 126 trading sessions, about six months, before it can
pass. Until then a trial trades only its small budget. Augr's route was faster
because it trusted history; Mantik's history test has refused every idea so
far, and forward data cannot be fitted after the fact.

## Settings, with defaults the owner can change

| Setting | Default |
| --- | --- |
| Scan time | 16:30 New York time on trading days |
| Scan screen | At least $5 and $1 million traded a day over 20 sessions (the existing default) |
| Scan picks added to research | 10 a day |
| Research runs | Up to 2 an hour, 07:10–19:10 New York time (today's timer) |
| Theories per investigation | Up to 3 |
| Trials running at once | 8 |
| Trial budget | 5% of the trial paper account's equity (no margin), shared equally, at most 1% per trial. The trial book is alone on its account, so no other book's capital is subtracted |
| Forward window | 126 sessions |
| Promoted trial budget | The qualified share: 65% of the trial paper account's equity, split by inverse volatility, at most 20% per strategy |

## Build order

Each step is one pull request, deployed and checked on the live install
before the next starts.

1. **Scan** (built). Worker, bar store, ranking, scan record, research queue,
   terminal view, readiness.
2. **Theories** (built). Typed theories from investigations, stored and
   shown ([reference](../reference/theories.md)).
3. **History check** (built, released as v0.1.19). The automatic engine
   run, discounting and the before-and-after-cutoff split
   ([reference](../reference/theory-check.md)).
4. **Forward trials** (built, released as v0.1.20). Admission, declarations,
   the trial pool's daily cycle, and trials in the app and brief
   ([reference](../reference/forward-trials.md)). Trials run on the second
   paper account since 2026-12-12.
5. **Forward test and plan** (built, released as v0.1.21). The forward-only
   assessment policy, promotion to a qualified sleeve on the trial book whose
   targets join the trial book's daily cycle, daily reviews of promoted
   sleeves, and outcomes in the app and brief
   ([reference](../reference/forward-trials.md#assessment)).
6. **Feedback** (built, released as v0.1.22). Theory records read back by
   research and the desk, and repeats dropped
   ([reference](../reference/theories.md#theory-records)).

The open-ended Bluesky and market-wide SEC intake, now being built, feed step
1's queue.
