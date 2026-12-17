# Theory history check

`serve --theory-check` runs each kept [theory](theories.md) through the engine
on about five years of stored daily bars, once at the usual cost, once at a
harsher cost and with its windows halved and doubled. It then records the
theory as a `lead` or `dropped`, with the reason. It is step 3 of the
[research loop](../plans/research-loop.md).

The check is a filter, not evidence. Nothing it records counts toward
qualification, and it cannot place an order, size a position or start a
trial. "Lead" means only that the theory passed this filter on history. A
model may have seen the prices it is tested on, and the score is discounted
for every theory checked, but a lead can still be luck.

## Turning it on

```sh
mantik serve \
  --theory-check \
  --market-scan-credentials-file /path/to/alpaca-credentials.json \
  --theory-check-journal /path/to/theory-check-journal
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `--theory-check` | off | Runs the history-check worker |
| `--market-scan-credentials-file` | none | Alpaca key and secret, or OAuth token, in the usual mode-0600 JSON file. The check shares this flag with the [market scan](market-scan.md); it may be given without `--market-scan` when `--theory-check` is set |
| `--theory-check-journal` | none | A private directory for the check's original provider responses. It must not be the market scan's or another worker's journal: the process that opens a journal locks it |
| `--theory-check-cash` | `1000` | Opening cash of each run, in dollars: a positive amount with at most nine digits and two decimals. $1,000 is about 1% of the paper account, the most one forward trial may have |

`--theory-check` is refused without the credentials file and the journal, and
the journal and cash flags are refused without `--theory-check`.

The check reads Alpaca through a client of its own, with the SIP feed, and
spaces every request 2 seconds apart (30 a minute). The same key serves the
market scan, the quote workers and the market view, and the free plan allows
200 requests a minute in all.

## When it runs

The worker looks for a due theory every 5 minutes. A theory is due when it was
kept, has no lead or drop, has fewer than 3 recorded attempts, and its last
failed attempt, if any, is at least an hour old. The worker takes the oldest
note first and checks one theory at a time, with a minute between checks. A
check that takes longer than 30 minutes is stopped and recorded as a failed
attempt.

## What it reads

The check reads up to the latest complete session, the latest one whose bars
were final by 16:15 New York time, and from five years before it.

1. **The asset list.** Alpaca's active US stock and ETF list, read once and
   used for 12 hours. A stock counts when the market scan would list it:
   tradable, not on OTC, and a symbol no other asset shares.
2. **Daily bars.** When a stock's stored bars do not reach back five years or
   forward to the latest session, the check reads its raw SIP bars for the
   whole five years and adds them to `mantik_daily_bars` under the stock's
   Alpaca asset ID, as the market scan does. A bar whose values changed is
   stored as a correction. Nothing is deleted.
3. **Splits and dividends.** Every corporate action Alpaca processed for the
   stock's tickers from five years before the session to 93 days after it,
   read at check time, ten tickers a request in 31-day ranges. Alpaca dates a
   dividend by its pay date, hence the 93 days. Tickers include every symbol
   the stock's stored bars used in the window.

Every response is kept in the journal before it is read.

The check then reads the latest stored revision of each bar. Stored bars carry
the time they were fetched, which for a backfilled bar is years after its
session. The check copies them in memory with the 20:15 New York time of their
session as their publication, observation and availability time (the
`alpaca-sip-daily-2015-ny-v1` clock), so a decision sees a bar only after that
session. It records this as its `bar_rule`. Stored rows are not changed.

Splits and cash dividends are dated with the backtest gate's rules
(`backtest.GateActions`): an action is known at 09:30 New York time on its
ex-date (`alpaca-action-ex-date-open-v1`), and a dividend without a pay date
gets one from the median lag of the stock's other dividends
(`ex-date-median-pay-lag-v1`). The bars are then adjusted with `marketdata.Adjust`.
The record keeps the counts of splits and dividends applied and the
`action_rule`.

A request takes 2 seconds, so a theory on one stock needs about 62 action
requests and one or two bar requests: about two to three minutes. Ten more
stocks add about 62 action requests.

## The runs

Every run uses the engine's rules: a decision after each session's close from
a point-in-time view, fills at the next session's open, and splits and
dividends applied to the holdings. It runs on a cash account with the opening
cash above, unlevered as the research desk runs: no margin, no short sales,
and each buy limited to the settled cash left after costs, so a fully invested
target can still pay its slippage. A target that asks for a short position
stops the run. The theory's stocks are its whole, fixed universe.

The window starts at the first session on which every stock has a bar, plus
the spec's warm-up, and ends with the latest session. It must hold at least 126
sessions after the warm-up, about six months.

| Run | What changes |
| --- | --- |
| `base` | Nothing: the theory at `engine.DefaultCost`, 5 basis points of slippage a side and no fee |
| `stress` | 20 basis points of slippage a side |
| `half` | Every window halved, at the base cost |
| `double` | Every window doubled, at the base cost |

The neighbours change every window at once. In an expression, lags and returns
stay within 1 to 252 sessions and means and standard deviations within 2 to
252. In a library recipe, the lookbacks stay within 1 to 252 and the
volatility window within 2 to 252; lookbacks that become equal are merged. A
neighbour is skipped, with the reason, when it does not compile, when it is
the same strategy as the theory or the other neighbour, or when its own
warm-up leaves fewer than 126 sessions. Each neighbour runs from its own
warm-up.

When the base run never trades, or never holds a position, the stress and
neighbour runs are skipped.

Every run is recorded in the [trial registry](strategy-trials.md) in family
`theory-check` with evidence class `historical_market_unqualified`. Its ID is
`tc-<set>-<number>-<start time>-<role>`, and its experiment names the check,
the theory set, the theory, the attempt and the role. The stress and neighbour
runs name the base run as their parent. Each carries the check's
`data_sha256`: the SHA-256 of the bar and action rules, the read time, the
session calendar, the assets, every bar read in the window with its 20:15
clock and every action applied.

## Scores

The check reads its scores from the base run's daily returns after costs.

- **Each calendar year.** The base run's return in each calendar year. This
  is not a walk-forward test: nothing is fitted, so there is no in-sample
  period. It shows whether the return came from one year or from several.
- **Before and after the training cutoff.** The whole window, the sessions on
  or before the proposing model's training cutoff, and the sessions after it.
  Each period has its return, and its Sharpe ratio, skewness and kurtosis per
  session. The Sharpe ratio is not annualized. The model may remember prices
  before its cutoff; it cannot know those after.
- **Deflated Sharpe.** The probability that the base run's Sharpe ratio beats
  the best one expected from as many tries with no skill
  (`backtest.DeflatedSharpe`, after Bailey and López de Prado). The number of
  tries, n, is the count of distinct theories whose base run started,
  including this one. The spread of Sharpe ratios across tries is the sample
  standard deviation of the latest completed base Sharpe of each of those
  theories, and never less than 1/√T, where T is the base run's sessions. Both
  come from the stored checks, not the trial registry. A lead's `score` is
  this value, between 0 and 1.

## Repeats

Before it reads anything, the check looks for an earlier theory with the same
rule on the same stocks, as in [the theories reference](theories.md#repeats).
If one blocks it, the check is recorded at once as `dropped`, with `repeats`
naming the earlier theory and a reason such as "it repeats theory
20261212T041445Z-LEE/1, the same rule on the same stocks, which is a lead".
Nothing is read from Alpaca, no engine run starts, and the check does not
count toward the deflated Sharpe's number of theories. This covers theories
stored before repeats were dropped at proposal time, and two copies proposed
before either was checked; the earlier copy is checked and the later one is
dropped.

## Outcomes

After the repeat check, checks are made in this order. The first that applies
drops the theory, and its reason is recorded.

| Dropped because | |
| --- | --- |
| X is not an active, tradable US stock on a listed exchange in Alpaca's asset list | Read before any bars. A data drop. |
| X has a *kind* on *date* that the check cannot adjust for (*why*) | A spin-off or another action that hands holders other shares. A data drop. |
| its stocks have N sessions after the spec's warm-up; the check needs 126 | Too little shared history. A data drop. |
| its base run asked for a short position, which the check's cash account cannot hold | The run stopped at its first short target. The same applies to the stress run. A neighbour that asks for one is reported as skipped. |
| its base run never traded | No fill at all. |
| it never held a position at a $1000 budget | Cash on every session. |
| it lost X% after costs over the whole window | The base run's return is zero or less. |
| at 20 basis points of slippage it returned X% | The stress run's return is zero or less. |
| after the proposer's training cutoff (date) it returned X% over N sessions | Applies only when the cutoff is known and at least 60 sessions follow it. |

The first three are data drops: the check could not test the rule on the
theory's stocks, which says nothing about the rule. The check records
`data_drop: true`, the theory gets no verdict, and a later theory with the
same rule on the same stocks is checked again (owner decision, 2026-12-12; see
[Repeats](theories.md#repeats)). Every other drop is a verdict on the rule.

A theory that is not dropped becomes a `lead`. Its reason gives the base and
stress returns and the return after the cutoff, or says the cutoff is unknown
or how few sessions follow it, and ends "A lead passed a filter on history and
nothing more". The neighbours are reported but do not drop a theory.

## Failures and retries

A check that cannot run is recorded as `failed`, with the reason, and the
theory is tried again an hour later. A theory gets at most 3 attempts. A lead
or a drop ends its checks.

Reasons a check fails include a spec that no longer compiles to the kept
strategy, a stock with no stored bars, actions that do not cover every
session, and an engine run that fails.

An error reading Alpaca or the store is not recorded at once, because it is
not the theory's fault. The worker waits 5 minutes, then twice as long after
each further failure, up to an hour, and tries the same theory again. Once one
theory's reads have failed in at least 3 cycles in a row over at least 2
hours, it records a failed attempt with the error, so one theory cannot hold
up the rest for long. A shorter outage costs no attempt.

## The record

Checks are stored in `mantik_theory_checks`, one row per theory and attempt,
keyed by theory set ID, theory number and attempt. The table refuses updates
and deletes. PostgreSQL schema 137 adds it.

A record holds:

- `set_id`, `number`, `attempt`, the investigated `symbol`, the theory's
  `strategy_id` and `name`.
- `status` (`lead`, `dropped` or `failed`), `reason`, and a lead's `score`.
- `repeats`, on a check dropped as a repeat: the earlier theory's
  `set_id` and `number`. Such a record has no runs and no trial IDs.
- `inputs`: each stock's asset ID, first and last bar and bar count; the
  window (`history_from`, `from`, `to`, `sessions`, `warmup`); `cash`,
  `account` and `unlevered`; the base and stress cost models; the bar and action rules and
  their counts; the proposer's `cutoff` and `cutoff_note`; `data_sha256`;
  the engine version, the trial family and the trial IDs; the requests made
  and the bars inserted and corrected.
- `results`: each run (return, Sharpe ratio, worst drawdown, fills, refusals,
  turnover, cost paid, average gross weight and days in cash), the years, the
  three periods and the deflated Sharpe with its n and spread.
- `started_at` and `checked_at`.

## Training cutoffs

`internal/theory/cutoff.go` holds a reviewed table of the last day of each
model's training data, as its provider publishes it. A provider that
publishes only a month gives that month's last day.

| Model | Published | Treated as last day | Source |
| --- | --- | --- | --- |
| `claude-fable-5-2` | Jun 2026 | 2026-06-30 | [Anthropic models overview](https://platform.claude.com/docs/en/about-claude/models/overview) |
| `claude-haiku-5-5` | Jun 2026 | 2026-06-30 | same |
| `claude-opus-5-5` | Jun 2026 | 2026-06-30 | same |
| `claude-sonnet-5-5` | Jun 2026 | 2026-06-30 | same |

The page was read on 2026-12-12; its "Latest models" table gives each model's
training data cutoff. Add a model only with a date its provider publishes, and
cite the page.

A model that is not in the table, or an empty model name (a write-up with no
`--model`, which used the provider's default), has an unknown cutoff. Every
session then counts as before the cutoff, the after-cutoff rule cannot drop
the theory, and the record says "cutoff unknown for …: every result counts as
before the cutoff, so the model may have seen all of it".

## Service routes

They need the service token and work whether or not the worker runs.

| Route | Reply |
| --- | --- |
| `GET /v1/theory-checks` | `{"checks": [...]}`: the latest 100 checks, every attempt, latest first |
| `GET /v1/theory-checks/{set}/{number}` | The theory's latest attempt; 404 with code `theory_check_not_found` when it has none, 400 for a malformed set ID or number |

Query parameters are refused.

## Readiness

`mantik readiness --scope theory_check`, `/v1/readiness/theory_check` and
`/readyz?scope=theory_check` report the `theory_check` capability:

| Status | Code | When |
| --- | --- | --- |
| `not_configured` | `theory_check_not_configured` | The service runs without `--theory-check` |
| `ready` | `theory_check_running` | The worker read its queue in the last 15 minutes |
| `degraded` | `theory_check_not_started` | It has not read its queue since the start, or not in the last 15 minutes |
| `degraded` | `theory_check_failing` | Its last 3 cycles failed or recorded a failed check |

The evidence reference names the last theory checked, as
`theory_check:<set>/<number>`.

## In the terminal app

**Research → Theories** has a Check column:

| Check | Meaning |
| --- | --- |
| `waiting` | Kept and not checked yet |
| `lead 0.62` | A lead, with its score |
| `dropped: …` | Dropped by the check, with the reason |
| `repeat of SET/N` | Dropped as a repeat of an earlier theory, when it was proposed or by the check |
| `failed (1 of 3)` | The latest attempt failed |
| `no verdict: every check failed` | All three attempts failed |
| `no verdict: its data` | Dropped for its data; the reason is in the check |
| `—` | Dropped when it was proposed, so never checked |

The column is called Stage: after admission it shows the
[forward trial's](forward-trials.md#in-the-terminal-app-and-the-daily-brief)
stage instead.

Opening a row adds a HISTORY CHECK section after the theory: the outcome and
reason, the attempt, the window, the budget, the cutoff note, the bar and
action rules, the data hash and trial IDs, each run, the base run by year, the
three periods and the deflated Sharpe. A RECORD section follows with the
theory's [whole record](theories.md#theory-records).

## Limits

- The 20:15 clock is an assumption. A bar's latest stored revision may be a
  correction published days or years later; the check treats it as known on
  its session.
- Bars are adjusted once, with the actions known at check time, as the
  backtest gate does. A past view therefore shows split-adjusted levels the
  market did not show then. Returns are unaffected.
- Only stocks listed today can be checked, and each theory is tested on the
  history of stocks that survived to today.
- For an Alpaca cash merger, stock merger or unit split without an `ex_date`, the history check uses
  `effective_date` to locate the unsupported action. Missing or malformed
  dates block the check. Inside the window, merger holder roles v2 excludes
  only an existing buyer holding with distinct, explicit parties and a matching
  record ID. The same row must be available by 09:30 New York on the event
  date, with a positive cash rate or positive old and new stock rates. Other
  fields, conflicting revisions and target holdings block the check. A record
  naming both basket holdings is reviewed for each. No proceeds are applied.
  The original `GateActions` reader remains available for replay.
  Earlier drops remain recorded. Any authorized correction needs a new
  attempt linked to the original record.
- A theory on a stock with a spin-off or other in-kind action in the window is
  dropped, not adjusted.
  The separate `GateActionsWithDistributionProof` review can exclude an event
  for existing holders of the new symbol only. It requires an issuer notice
  confirming no entitlement, the exact provider row hash, matching roles and
  date, and both receipts by the event open and read clock. Conflicting rows,
  source holders and alternate codes stay blocked. Coverage records the source
  ID and `existing_new_symbol_unaffected` without creating cash or shares.
  Frozen checks supply no reviews. The later notices in #517 cannot qualify
  those attempts or fill missing sessions.
- The deflated Sharpe counts a theory only once its check record is stored. A
  base run whose process stopped before the record was written is not counted
  until the theory is checked again.
- An Alpaca or store outage costs an attempt only after 2 hours. An outage of
  most of a day can still use up the three attempts of the theories at the
  front of the queue; they then stay `failed`. A theory whose own reads keep
  failing holds up the queue for about 2 hours an attempt.
- A theory that sometimes asks for a short position is dropped, though it may
  be long most of the time. The check has no margin account to run it on. The
  investigation prompt asks for `long_only: true` so that few theories are.
- Sharpe ratios are per session, not annualized.
- The check is a filter for research. It is not a backtest gate result, earns
  no qualification credit, and nothing reads it as evidence for a decision.

## Rollback

Releases before this change refuse schema 137. Going back to one needs the
database dump taken before the upgrade, restored into an empty database.
Checks recorded after the upgrade are then lost; the journal keeps the
responses they read, and the bars they added stay in a newer dump only.
