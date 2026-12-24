# Forward trials

A forward trial is a small paper-money test of a theory that the
[history check](theory-check.md) recorded as a `lead`. It is step 4 of the
[research loop](../plans/research-loop.md). Each trial trades its theory's own
stocks, 1 to 20 of them, as one sleeve of a trial book. The trial book is a
[capped book](capped-equity-book.md) on a second Alpaca paper account and is
funded from that account's balance. Once a trial's outcome deadline passes,
step 5 [assesses](#assessment) its forward record. A pass
[promotes](#promotion) the trial's sleeve to a qualified sleeve on the same
book; a fail ends it.

Admission, assessment and promotion are code. No model admits, sizes, trades,
assesses or promotes a trial. A trial earns no historical credit: its gate
decision is `forward_only`, the same status a model-driven strategy gets. A
pass is forward evidence on paper. It does not show that the theory makes
money.

## The trial book

The trial book is the only book on its paper account. It never shares the
rehearsal's book or account, and nothing the rehearsal runs on changes.

Create it once with `mantik incubation --action init`, using a
`CappedConfig` like this one:

```json
{
  "Config": {
    "ID": "trial-book",
    "BrokerAccountID": "<second paper account ID>",
    "Type": "cash",
    "OpenedAt": "2026-12-15T13:00:00Z",
    "OpeningCash": "100000",
    "DepositAmount": "0",
    "EveryWeeks": 0,
    "FundingMode": "account_balance"
  }
}
```

`OpeningCash` is the paper account's cash when the book opens. The book must
be a cash book with no deposits, leverage, financing or borrowing.

### Funding from the account balance

Funding mode `account_balance` sizes the book from the paper account's
equity rather than from a fixed opening amount and deposits:

- Each cycle that can buy carries a balance reading
  (`allocation.AccountBalance`): the account's equity, the SHA-256 of the
  broker response it came from, and when it was observed and received. The
  reading is recorded in the cycle's rebalance, so a replay sizes from exactly
  the same number. A reading that does not match its own recorded statement,
  names another account, or is more than 5 minutes old at the cycle's
  execution clock is refused. A reading rewritten consistently after the fact
  is refused too, because the recorded orders no longer follow from it.
- Sizing uses the lower of the reading and the book's own ledger equity. The
  ledger still bounds every order by its own cash, and a fixed-funding book
  refuses a reading.
- A cycle without a reading may only hold or exit. Protective exits never wait
  for a broker read.
- Buying power and margin are never read.

The trial book is alone on its account, so no other book's capital is
subtracted from the reading.

The trial pool is 5% of that equity, shared equally among running trials, at
most 1% each. This is the existing allocation rule for sleeves that are not
qualified: they share 5% of equity, and a `forward_only` sleeve is capped at 1%.
With 8 trials running, each gets 0.625%.

A [promoted](#promotion) trial leaves the trial pool and joins the qualified
share: 65% of equity, shared among qualified sleeves by inverse volatility, at
most 20% each.

The fixed $2,000 terms for `synthetic_schedule` and `owner_receipts` books are
unchanged.

## Admission

`mantik forward-trials --action admit` runs once each weekday, before the
trial collection cycle. It:

1. Reads the next session's open from the Alpaca market calendar, through a
   private journal. Trial windows open then.
2. Lists every lead with no trial, highest deflated `score` first, then the
   oldest check.
3. Admits leads in that order and skips, with the reason:
   - a theory that reads a stock universe, because a trial trades only its
     own stocks;
   - a theory whose spec no longer compiles to the strategy the check
     recorded;
   - a lead that [repeats](theories.md#repeats) an earlier theory: the same
     rule on the same stocks, under any name. The reason names the earlier
     theory and why it blocks;
   - a strategy another trial already trades;
   - any lead once 8 trials are running;
   - a lead whose stocks would take the book past 64 symbols.
4. Writes each admitted trial's records (below), then records the run with
   its trials in one transaction.

A trial counts as running until its outcome deadline has passed and its
sleeve holds no shares and no open order.

A lead is admitted at most once, and a strategy has at most one trial. A run
records every admission and every skip that is new or whose reason changed
since the lead's last recorded decision. One run is recorded per book per New
York day; running the command again that day changes nothing.

Admission refuses a book whose funding mode is not `account_balance`.

### The 64-symbol limit

The safety worker watches at most 64 symbols, fixed when it starts, and it
must keep watching every symbol the book has ever ordered. The limit
therefore counts every symbol of every trial ever admitted to the book,
including trials that have ended. Once a book's trials cover 64 symbols, it
admits only leads whose stocks are all already covered. Further new trials
then need a new trial book on another paper account.

### Records written for each trial

All names are derived from the lead's theory set and number, so a retry
writes the same records.

| Record | ID | Contents |
| --- | --- | --- |
| Gate declaration | `ftg-<h>` | Policy `forward-trial-v1`, cash account, the theory's stocks, the check's base and stress costs and engine version, and the SHA-256 of the check record |
| Gate decision | `ftg-<h>` | `forward_only`, evidence class `forward_only`, stage `incubation`. Check `backtest_gate` skipped (`model_proposed_theory_earns_no_historical_credit`), `theory_check` passed |
| Search family | `forward-trial-<h>` | Empty, one family per trial, so the gate's search total is 0 |
| Forward declaration | `ftd-<h>-<YYYYMMDD>` | Book, sleeve `trial-<h>`, strategy and gate; the window below |
| Assessment plan | `ftp-<h>-<YYYYMMDD>` | Policy `prospective-forward-only-v1` |
| Trial | `ft-<h>` | The lead, its theory and the IDs above |

`<h>` is the first 16 hex digits of the SHA-256 of `<set>/<number>`. The
declaration and plan IDs carry the window's start date, so a retry on a later
day declares a fresh window instead of reusing one that has already opened.

The gate is declared and decided first, then the window, then the plan, all
before the window opens. Admission is recorded last. A crash part way leaves
records that the next run reuses or replaces; a trial exists only once its
run is recorded.

The backtest evaluator refuses a `forward-trial-v1` gate: only admission
records one. The policy admits only a fixed rule, never a model-driven or
probe spec.

### The window

| Field | Value |
| --- | --- |
| Window start | The open of the next session after admission |
| Window end | Start + 189 days, enough for 126 sessions |
| Outcome deadline | Window end + 14 days |
| `MinSessions` | 126 |
| `MinIndependentDecisions` | 2 |
| `HoldToWindowEnd` | `true`: no limit per position (schema `mantik-forward-declaration-v5`) |
| `MaxHoldingSeconds` | 0 |
| `ExitLeadSeconds` | 5 days |
| `ExpectedMaxCycleGapSeconds` | 4 days |
| `MinimumNetExcess` | `0` |
| `MaximumDrawdown` | `0.3` |
| `MaxSearchTrials` | 1 |
| Benchmark | Hold SPY: spec `hold`, version `1`, parameter `asset=SPY` |

The benchmark is the same for every trial, whatever stocks it trades: holding
SPY over the same window.

A trial holds each position as long as its rule says (owner decision,
2026-12-12). Its exit is due 5 days before the window ends: from then on the
sleeve sells everything it holds and buys nothing. Nothing is held after the
window, so the outcome deadline is only 14 days after it, which leaves time
for an exit that could not fill before the window ended. See
[holding to the window's end](forward-declarations.md#holding-to-the-windows-end).

The plan's policy, `prospective-forward-only-v1`, follows the policy v2 timing
rules: 126 sessions, a window of at least 168 days, an outcome at least 189
days after the start, a replay tolerance (`0.01`), purge and embargo of 90
days, and alpha of 500 basis points. [Assessment](#assessment) describes the
test.

## The daily cycle

`mantik trial-collect` builds one cycle for the trial book each weekday and
stages it for the book's supervisor, as `qual-collect` does for the
rehearsal. It never trades itself. It:

1. [Assesses](#assessment) each trial of the book whose outcome deadline has
   passed and that has no recorded outcome.
2. Takes every trial of the book whose window has opened and that is still
   running (see above), and every promoted trial. With none, it records
   `idle` and stops.
3. Reads the market calendar and refuses to run outside a session. A missed
   session is recorded as `missed` and never filled in later.
4. Stores and reads daily bars for every trial stock, back to each rule's
   warm-up, and the stocks' splits and dividends. It also stores and reads
   SPY's daily bars and actions back to the last session before the book
   opened. Without them, or without a bar for the last closed session, the
   cycle is `missed`.
5. [Reviews](#daily-reviews) each promoted sleeve, at most once a New York
   day.
6. Reads the trial account's equity from `/v2/account`, keeps the original
   response in `<journal>/balances/<sha256>.json` (mode 0600), and builds the
   balance reading from it. The reading is the last read before the decision
   clock.
7. Reads quotes newer than the decision clock for every trial stock and SPY,
   and sets buy and sell limits from the highest slippage among the trials'
   gates.
8. Builds the benchmark observation from SPY's quote (below).
9. Writes one incubation cycle with one sleeve per selected trial. Each sleeve is bound
   to its gate and forward declaration and reads only its own stocks' bars and
   actions. A promoted sleeve sizes with its [risk](#promotion); every other
   trial sleeve sizes with `1`. The cycle carries the balance reading and the
   benchmark observation, and it waits until the book records the cycle.

Every attempt adds one line to `<journal>/trial-cycles.jsonl`: `collected`,
`idle`, `missed` or `failed`, with the reason and the trials in the cycle.
The line also has `assessed`, each assessment's status and reason by trial,
and `reviewed`, each review's action and reasons by sleeve, when there were
any.

The collector retries missing or late quotes by symbol. A trial needs valid,
fresh quotes for all its stocks and the benchmark. A flat trial missing an
input sits out. Other complete trials can proceed. The journal records each
excluded trial and reason in `unavailable`. An unavailable benchmark blocks
all trials. If a trial holding exposure lacks inputs, the collector defers
new sizing for the book. It cannot drop an existing position to make a new
allocation fit. Independent [protective reviews](operations.md#paper-book-safety-workers)
continue. The qualification collector still requires its full input set.

### The benchmark in each cycle

Every cycle records a hold-SPY total-return index
(`forward.BenchmarkObservation`), observed with the cycle's quotes. The index
is SPY's quote midpoint divided by its close on the last session before the
book opened, with later dividends added back and splits adjusted, as the
rehearsal's [qualification cycle](forward-assessments.md#collect-through-compiled-service-code)
does. Every trial on the book shares that base, so only the ratio between two
cycles matters. The cycle refuses an observation more than one minute old at
execution. SPY's quote is kept in the cycle only if a trial trades SPY.

The runner treats each trial sleeve by its forward declaration:

- Before the window opens, the sleeve holds nothing.
- Until 5 days before the window ends, the rule decides the sleeve's targets,
  and a position is held as long as the rule says.
- From 5 days before the window ends, the exit is due: the sleeve sells
  everything and buys nothing.

A trial past its window stays in the cycle until its sleeve has sold
everything and has no open order.

## Safety and supervision

The trial book has its own supervisor and safety-quote reader, separate from
the rehearsal's. Both read the safety policy once when they start. The policy
must name every symbol the book has ever ordered, so admission writes it:

- `forward-trials --action admit --safety-config <path> --quotes-file <path>`
  writes a policy with every symbol of every trial admitted to the book, a fee
  allowance for each, a 189-day holding limit and a 60-second interval. The
  limit is as long as a window, so it is only a backstop: every trial position
  is sold before its window ends.
- It rewrites the file only when that symbol set changes. A run that admits
  nothing, or admits only stocks the book already covers, leaves the file
  untouched.
- A book with no trial gets no policy file, so the supervisor does not start.

`mantik-trial-safety.path` watches the file and restarts the trial supervisor
and safety-quote reader when it changes. Admission runs an hour before the
open, so the restart happens before the day's cycle. A restart pauses
protective work only while the supervisor rechecks the book's history: with
`MANTIK_REPLAY_DIR` set (the units set it), that takes seconds. The safety
worker watches at most 64 symbols, which is why admission caps the book at 64.

Every safeguard of the rehearsal applies to each trial sleeve:

- the safety worker sells a trial sleeve's shares when its window ends, if
  the sleeve has not sold them by then; a [promoted](#promotion) sleeve has no
  time limit;
- risk breakers, retirement and review exits act on that sleeve alone;
- no trial buys unless the book's own orders and fills were reconciled with
  the account within the last minute and the safety worker is running and
  covers its stocks;
- the book's loss brakes and owner controls apply to every trial.

Nothing cancels orders or sells positions account-wide: every order and exit
is a book order of one sleeve.

## Setup (owner steps)

Nothing is installed by default. To start trials:

1. Create a second Alpaca paper account. The rehearsal keeps its own.
2. Save its credentials as JSON (`{"key": "…", "secret": "…"}`) at
   `~/.config/mantik/trial-credentials.json`, mode 0600.
3. Write `~/.config/mantik/trial.env`, mode 0600:

   | Variable | Value |
   | --- | --- |
   | `DATABASE_URL` | The service's database |
   | `TRIAL_BOOK` | The trial book's ID, for example `trial-book` |
   | `TRIAL_ACCOUNT_ID` | The second paper account's ID |
   | `TRIAL_CREDENTIALS` | The credentials file from step 2 |
   | `TRIAL_FEED`, `TRIAL_ORDER_FEE` | Optional: the quote feed (`iex`) and each order's fee allowance in dollars (`1`) |

4. Create the trial book with `mantik incubation --action init`, using the
   configuration under [The trial book](#the-trial-book) with that account's
   ID and its cash as `OpeningCash`.
5. Install and enable the units:

   ```bash
   cp scripts/systemd/mantik-trial-* ~/.config/systemd/user/
   systemctl --user daemon-reload
   systemctl --user enable --now mantik-trial-safety.path mantik-trial-admit.timer mantik-trial-collect.timer
   systemctl --user enable mantik-trial-supervisor mantik-trial-safety-quotes
   ```

The units keep their state in `~/.local/state/mantik/trial`: `safety.json`,
`quotes.json`, `stage.json`, `replay/` and the journals under `journal/`. The
supervisor and quote reader start once the first admission writes
`safety.json`, and again at each login after that.

| Unit | Runs |
| --- | --- |
| `mantik-trial-admit.timer` | Admission, weekdays at 08:30 New York time |
| `mantik-trial-collect.timer` | The trial cycle, weekdays at 09:50 New York time |
| `mantik-trial-supervisor.service` | The trial book's supervisor |
| `mantik-trial-safety-quotes.service` | Its safety quotes |
| `mantik-trial-safety.path` | Restarts both when the safety policy changes |

To stop trials, disable the two timers. Leave the supervisor running until
every trial sleeve has sold its shares.

## Assessment

A trial is assessed under policy `prospective-forward-only-v1` once its
outcome deadline has passed. `trial-collect` does this at the start of each
run; `mantik forward-assessment --action assess --id <plan>` and
`POST /v1/forward-assessment-plans/{id}/assess` do the same for one trial. No
model takes part, and the assessment reads only recorded data: the trial
record, the trial book's journal and the forward declaration.

The assessment marks the sleeve at every cycle of its window and takes one
return per New York day, as [policy v2](forward-assessments.md#policy-prospective-daily-alpha-v2)
does. Each day's return is the change in the sleeve's value less the
benchmark's change on the amount the sleeve held invested at the previous
mark. The benchmark is SPY held at the sleeve's own exposure, so a day in cash
earns the benchmark nothing and counts as no excess. Every return is divided
by the largest amount the sleeve had invested at any mark.

A trial's decisions are the New York days on which its rule bought a stock
the sleeve did not hold. A rule that buys one stock and holds it to the end of
the window made one decision and fails with `too_few_forward_trades`: a single
held position is one bet, however long. A rule that swaps one stock for
another while it keeps a third never goes to cash, and each new stock still
counts. Protective sales and the exit at the window's end are not decisions.
Other forward windows, such as the rehearsal's, count whole-sleeve
flat-to-flat episodes instead.

The test is the forward t alone: the plain t-statistic of the daily excess
returns. There is no gate t, because a trial earns no historical credit. The t
must reach the one-sided critical value at level `AlphaBasisPoints / 10000 /
K`, where `K` is the number of trials in the programme. This is the gate's
family-wise rule. With 500 basis points and 8 trials, the level is 0.625% and
the critical t is about 2.50.

### The programme

The programme is every forward trial recorded on any trial book when the
assessment is computed (rule `forward-trials-recorded-at-assessment-v1`):
stock trials and [Kalshi trials](#kalshi-trials) together, as the owner
decided on 2026-12-13. A Kalshi trial raises `K` for every stock trial
assessed after it, and the reverse. A
trial is assessed only after its outcome deadline, and trials are never
deleted, so `K` can only grow between a trial's admission and its assessment.
Nobody can lower the bar after seeing a result. The assessment records the
rule, the sorted trial IDs and `K`. A later check of the grant uses that
recorded list and confirms each trial in it still exists.

### Outcomes

| Status | Reason | When |
| --- | --- | --- |
| `passed` | `forward_only_alpha_passed` | 126 marked sessions, at least 2 decisions, net excess above zero, forward t at or above the critical value, drawdown within 30%, and replay within tolerance |
| `failed` | `no_forward_trades` | The sleeve took part in 126 sessions and never traded |
| `failed` | `too_few_forward_trades` | Fewer than 2 decisions (below) |
| `failed` | `net_forward_alpha_not_above_zero`, `forward_alpha_below_critical`, `declared_drawdown_exceeded`, `paper_replay_divergence` | The evidence is complete and one bar is missed |
| `aborted_operational` | `too_few_forward_sessions`, `operational_collection_incomplete` | Fewer than 126 sessions were marked: cycles were missed. This is an outage, not a result about the theory |
| `unavailable` | For example `outcome_window_not_closed`, `pending_window_orders`, `owner_or_hard_risk_control`, `forward_trial_record_unavailable` | Nothing is recorded; the next run assesses again |

A trial whose plan is not a recorded trial's plan stays `unavailable`
(`forward_trial_record_unavailable`), so it can never pass. An owner pause or
a hard risk halt makes a complete pass `unavailable` rather than failed: the
control is a decision about the book now, not evidence about the theory.

A concluded assessment is immutable: its `qualification` event is kept in the
book's journal and its outcome in `mantik_forward_trial_outcomes`. A retry
returns the recorded result.

### What step 6 reads

Each concluded trial has one row in `mantik_forward_trial_outcomes`: the
trial, its plan, book, theory set, number and attempt, its strategy, the
status, when it concluded, and a payload with the reason, the assessment's
SHA-256, its forward t and critical value, the programme count and whether it
earned credit. Step 6 reads which theory, which history check and which
trial failed, and why, through the
[theory records](theories.md#theory-records). It does not count
`aborted_operational` as a failure, but a rule whose trial an outage ended is
not trialled again under another name: a rule gets one forward trial.

## Promotion

A pass promotes the trial's sleeve in the same transaction that records the
assessment. Promotion is code acting on the recorded pass; there is no manual
step.

- **Where it trades.** On the same trial book and the same second paper
  account. The sleeve keeps its ID, strategy, gate and stocks. Its stage
  becomes `qualified`, and it is no longer counted as model-driven, so the
  1% cap no longer applies. Keeping it on the trial book means the rehearsal's
  book and account never change, the trial's safety worker already watches
  its stocks, and the sleeve's record runs on from its trial without a
  transfer.
- **Size.** The sleeve sizes from the qualified share: 65% of the trial
  account's equity, split among qualified sleeves by inverse volatility, at
  most 20% each, and at most 5% in any one stock. Its risk is its forward
  window's daily net volatility, at least `0.001`, so a sleeve that barely
  moved cannot take the whole share.
- **Costs.** The runner keeps charging the gate's model-driven cost model.
- **Admission.** A promoted trial no longer counts toward the 8 running
  trials, so admission can fill its place. Its stocks still count toward the
  book's 64 symbols.
- **Daily plan.** From the next cycle, the sleeve's targets are in the trial
  book's plan, and the brief and terminal app show it as `qualified`.

A promoted sleeve has no time limit (owner decision, 2026-12-12): it holds a
position as long as its rule says. The safety worker skips the policy's
holding limit for a qualified sleeve. Its risk breakers, retirement,
daily reviews, the book's loss brakes and owner controls still apply. A
demoted or retired sleeve is no longer qualified, so the limit applies to it
again and it sells what it holds.

### Daily reviews

The existing overseer (policy `daily-sleeve-review-v1`, see
[daily strategy oversight](daily-strategy-review.md)) reviews each promoted
sleeve once a New York day, before the decision clock. It can cut, demote or
retire the sleeve as it does any qualified sleeve. A demotion or retirement
withdraws the grant: the sleeve gets no budget, sells what it holds, and a
retried assessment cannot restore it.

- `trial-collect` declares the review comparison once, at the sleeve's first
  review: benchmark `spy`, drawdown budget 0.15 (cut at 15%, demote at 22.5%,
  retire at 30%, the trial's declared ceiling), and as reference returns the
  forward window's daily net returns that passed, bound to the assessment's
  SHA-256.
- The first review waits for the first cycle that sized the sleeve as
  qualified. A review records the sleeve's dollar ceiling from that budget.
- Each review marks the sleeve's stocks and SPY at quote midpoints. The
  benchmark return is the hold-SPY index's change since the previous review.
  The statement behind each review is kept in
  `<journal>/reviews/<sha256>.json` (mode 0600).
- A failed review costs that sleeve's review, not the cycle.

## In the terminal app, the web app and the daily brief

The Trading tab has two sections, in the terminal app and in the
[web app](web-app.md#trading--forward-trials), which reads both from `GET
/v1/forward-trials`. The web app's trial detail has no "next cycle" part,
because it does not read the trial's declaration.

- **Forward trials** lists each trial with its state (`waiting`, `running`,
  `closing`, `finished`, or `qualified` once promoted), stocks, holdings and
  cycles. A trial's detail shows its theory and history score, its window,
  its forward record (holdings, last target, cycles, orders, fills and
  budget), its assessment once concluded (result, forward t and the t needed,
  the programme count, promotion and last review), its records, and what its
  next cycle may do.
- After the stock trials, Forward trials lists each Kalshi trial with its
  recipe, state (`running`, `closing` until assessed, `finished`, or
  `qualified` while promoted) and series. Its detail shows the declaration
  and, once assessed, the result, events, mean return, event t and the t
  needed, drawdown, net result and fees, cycled sessions, the Brier
  diagnostics, the promotion and the last daily review.
- **Trial admissions** lists admission runs, with every admission and skip
  and its reason.

The daily brief adds one `Forward trial` line per trial, read separately from
the book: its state, stocks, window, cycles, orders, holdings and budget.
Once a trial is assessed, a second line gives the result, its promotion and
the last review. A finished
trial stays in the brief for a week. A brief whose trials were read
before its clock says they are unavailable.

## Kalshi trials

Kalshi recipe versions join the same programme
([#410](https://github.com/subculture-collective/mantik/issues/410)). A
Kalshi trial is a `trial` sleeve in a [Kalshi paper book](kalshi-book.md),
not a sleeve of the stock trial book, and uses no Alpaca account. Its
assessment and promotion are described in
[Kalshi assessment and promotion](#kalshi-assessment-and-promotion).

`mantik forward-trials --action admit --venue kalshi --book <paper book>`
considers every recipe the [cycle](kalshi-book.md#the-cycle) can run
(`kalshi-longshot-v1`, `kalshi-weather-maker-v1` and
`kalshi-weather-two-sided-v1` today), in label order,
and skips, with the reason:

- a recipe version that already has a trial. A recipe identity gets one
  trial; the table refuses a second;
- a recipe the [history check](kalshi-recipes.md) can run whose latest
  concluded check did not pass the filter. A failed run concludes nothing,
  so the check before it counts. With no check the reason is "has no lead";
  after a `dropped` check it is "dropped it";
- a weather recipe (the maker and the two-sided recipe) until its forecast
  model could support a quote: some calibration bucket it may quote in, one
  lying wholly from its minimum probability to 1 minus it (10% to 90% by
  default), must hold the settled forecasts the recipe needs, 20 by default
  ([#423](https://github.com/subculture-collective/mantik/issues/423)).
  Until then the recipe could not place a quote, so a trial would spend its
  window idle and still count towards `K`. The check reads the same
  retained forecasts and results as `GET /v1/kalshi/calibration`;
- a weather recipe until its forecast model has
  [beaten the market's price](kalshi-paper-check.md#beating-the-market);
- any recipe once 8 Kalshi trials are running. A trial runs until its
  outcome deadline;
- any recipe when the book's unallocated balance is below $1,000.

A recipe the history check cannot run (the weather maker, which needs past
forecasts) is admitted on its declaration alone once its calibration is
ready and its forecast has beaten the market's price. The limits are the owner's
decision of 2026-12-13: a $10,000 book, $1,000 a trial, at most 8 at once.

For each admitted recipe, admission records the declaration and then opens
the sleeve, so the declaration comes before the sleeve's first intent. The
cycle runs the recipe in the sleeve from its next run. If the sleeve open is
lost (a crash, or another writer saved the book first), the next admission
finds the declaration without its sleeve and opens it.

### Daily Kalshi admission

`scripts/systemd/mantik-kalshi-admit.timer` runs the Kalshi admission every
day at 11:00 New York time on the paper book `kalshi-paper` (set
`KALSHI_BOOK` in a drop-in to change it). It reads `DATABASE_URL` from
`~/.config/mantik/trial.env` and needs no Alpaca account. The run's JSON,
with every recipe's decision and reason, goes to the unit's journal
(`journalctl --user -u mantik-kalshi-admit`).

```bash
cp scripts/systemd/mantik-kalshi-admit.* ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now mantik-kalshi-admit.timer
```

To stop admitting Kalshi trials, disable the timer. Running trials go on;
to stop them trading, pause the book with
`mantik kalshi-book --action pause --book kalshi-paper`.

### The declaration

| Field | Value |
| --- | --- |
| `id`, `sleeve_id` | `kft-<h>` and `trial-<h>`, where `<h>` is the first 16 hex digits of the recipe identity |
| `venue` | `kalshi` |
| `recipe_identity`, `recipe_label`, `recipe` | The identity, the label, and the whole recipe spec whose SHA-256 the identity is |
| `series` | The markets in scope: the recipe's series |
| `budget_micros` | $1,000, the sleeve's capital |
| `policy`, `minimum_events`, `window_sessions`, `maximum_drawdown` | From the recipe's evaluation: `prospective-kalshi-event-v1`, at least 60 events, 126 sessions, 30% |
| `history_check_id`, `history_check_sha256` | The passed check that made the recipe a lead; absent when the recipe cannot be checked |
| `window_start` | When it was declared |
| `window_end` | New York midnight after the 126th NYSE session that follows the declaration's New York date |
| `outcome_deadline` | 14 days after the window ends, so markets that closed in the window can settle |

The command prints the run as JSON: `venue`, `book_id`, `at`, `running`,
`programme_total` (`K` after the run), every recipe's decision with its
reason, and `reopened`, the trials whose sleeve it opened again.

### Kalshi assessment and promotion

[#413](https://github.com/subculture-collective/mantik/issues/413). The
[Kalshi cycle worker](kalshi-book.md#the-cycle) does this before each cycle
of its paper book, so it needs no timer or command of its own. It reads the
book and stored records and calls no model.

- **Window end.** Once a trial's window ends, its sleeve places no new
  intents: the cycle reports it stopped with `trial_window_ended` and
  withdraws what rests. What it holds settles during the 14 days before the
  outcome deadline.
- **Cycled dates.** Each cycle that saves the book records its New York date
  in `mantik_kalshi_cycle_days`.
- **Assessment.** The first cycle after a trial's outcome deadline assesses
  it once under `prospective-kalshi-event-v1` and records the outcome.
- **Promotion.** A pass opens a `promoted` sleeve, `promoted-<h>`, running
  the same recipe in the same book. It is funded with the qualified share:
  20% of the book's paper balance, or what is unallocated when that is less.
  If less than a trial's $1,000 is unallocated, the promotion waits
  (`"promotion": "waiting"`) and the next cycle tries again.
- **Daily review.** The first cycle of each New York day reviews every
  promoted sleeve (rule `kalshi-promoted-review-v1`).

#### The assessment

The unit is a settled Kalshi event in which the trial sleeve's first fill
came inside the window. Its return is the net result (payouts, $1 pairs
returned by netting and sale proceeds, less purchase costs and fees) divided
by the most the sleeve had at risk in that event: the running peak of
purchase costs and fees less sale proceeds, in fill order. An event with a
filled market still unsettled at assessment is left out and counted as
`unsettled_events`.

The rules, in order:

| Result | Reason | When |
| --- | --- | --- |
| `aborted_operational` | `too_few_cycled_sessions` | More than 6 of the window's 126 NYSE sessions (5%) had no cycle that saved the book |
| `aborted_operational` | `trial_sleeve_missing` | The trial sleeve is not in its book |
| `failed` | `too_few_forward_trades` | Fewer settled events than the declared minimum (60) |
| `failed` | `mean_not_positive` | The mean event return is not above zero |
| `failed` | `t_below_critical` | The one-sided t of the event returns is below the critical value at 5% / `K` |
| `failed` | `drawdown_over_ceiling` | The sleeve's balance fell from its peak by more than the declared 30%, applying each event's net result when it settled |
| `passed` | `passed` | Otherwise |

`K` is the [programme](#the-programme): every stock and Kalshi trial
recorded when the assessment runs. With no spread in the returns there is no
t (0). The outcome records the events, mean, standard deviation, t, critical
t, level, the programme's trial IDs, drawdown, net result and fees, cycled
sessions and every event's return.

The trial's own Brier scores are diagnostics and decide nothing in the
assessment: the market's implied YES
probability at the sleeve's first fill in each settled market, and, where
the fill came from an intent with a calibrated forecast (the weather maker),
the sleeve's own forecast beside the market's score on the same markets.

A Kalshi recipe is not a theory, so its outcome does not appear in the
theory records that [step 6](#what-step-6-reads) reads. It counts in `K` as
a trial from the moment it is declared.

#### The daily review

The review reads the promoted sleeve's events settled since it opened. Its
drawdown is the fall of the sleeve's balance from its peak, as a fraction of
the peak; the loss budget is 15%.

| Action | Reason | When | Effect |
| --- | --- | --- | --- |
| `retire` | `retirement_is_terminal` | A previous review retired it | Stops new intents |
| `retire` | `drawdown_twice_budget` | Drawdown at least 30% | Stops new intents |
| `demote` | `demotion_is_terminal` | A previous review demoted it | Stops new intents |
| `demote` | `drawdown_quarantine` | Drawdown at least 22.5% | Stops new intents |
| `demote` | `negative_mean_since_promotion` | At least 20 settled events with a mean below zero | Stops new intents |
| `cut` | `drawdown_budget` | Drawdown at least 15% | Halves the recipe's market, event and sleeve caps in the sleeve |
| `hold` | `no_threshold_crossed` | Otherwise | Keeps the current scale |

A cut never grows back, and only a new trial of a new recipe version can
promote a recipe again. A stopped sleeve keeps what it holds until it settles.

## Commands

```sh
mantik forward-trials --action admit \
  --database-env DATABASE_URL --book trial-book \
  --credentials-file ~/.config/mantik/trial-credentials.json \
  --journal ~/.local/state/mantik/trial/journal/admit \
  --safety-config ~/.local/state/mantik/trial/safety.json \
  --quotes-file ~/.local/state/mantik/trial/quotes.json

mantik trial-collect \
  --database-env DATABASE_URL --book trial-book \
  --credentials-file ~/.config/mantik/trial-credentials.json \
  --journal ~/.local/state/mantik/trial/journal/collect \
  --stage ~/.local/state/mantik/trial/stage.json
```

`forward-trials`:

| Flag | Meaning |
| --- | --- |
| `--action` | `admit`, or `show` (the default) |
| `--database-env` | Environment variable holding the PostgreSQL URL |
| `--book` | The trial book (admit) |
| `--credentials-file` | Mode-0600 Alpaca credentials for the trial account (admit). Admission reads only the market calendar |
| `--journal` | Absolute path of a private journal directory for the calendar read (admit) |
| `--safety-config`, `--quotes-file` | Absolute paths of the trial supervisor's safety policy and its quotes file. Give both or neither (admit) |
| `--order-fee` | Fee allowance per order written into the safety policy, in dollars (default `1`) |
| `--venue` | `stock` (the default) or `kalshi`. With `kalshi`, admit takes only `--book`, a Kalshi paper book, and no Alpaca credentials, journal or safety files |

`--action show` prints every stock trial, its books, the last 30 runs, each lead's
latest decision, every Kalshi trial (`kalshi_trials`), each concluded Kalshi
trial's standing (`kalshi_standings`) and the programme (`programme`: rule,
total, stock and Kalshi counts) as JSON.

`trial-collect`:

| Flag | Meaning |
| --- | --- |
| `--database-env` | Environment variable holding the PostgreSQL URL |
| `--book` | The trial book. It must be funded from its account balance |
| `--credentials-file` | Mode-0600 Alpaca credentials for the trial account |
| `--journal` | Absolute path of a private journal directory |
| `--stage` | Absolute path of the cycle file the trial supervisor reads as `--input` |
| `--feed` | Quote feed (default `iex`) |
| `--order-fee` | Fee allowance per order, in dollars (default `1`) |

## Paper order attribution

In the terminal app, open a stock trial and read **Paper execution**.
The CLI and HTTP listing expose the same record under
`books[book_id].sleeves[sleeve_id].attribution`. Each order carries its
strategy, allocation, time, side, quantity, limit and fee reserve. The target
comes from that rebalance, when available. The journal retains no narrative
reason for the signal. An admission or review reason describes a separate
decision. A closed order can have partial fills. Each fill includes the
activity ID, venue order ID, execution time, price, quantity, fee and source hash.

Lifetime USD P&L includes post-promotion fills. Average cost includes entry
fees and realized proceeds deduct exit fees. Book financing and borrow costs
are unallocated. Open positions use the latest rebalance or risk observation
marks with their timestamp. These are historical readings. Missing marks or
marks before the last fill suppress unrealized P&L. No fills or unsupported
short basis suppress both figures. Read `gap` for the reason. A sleeve
without reservations has no attribution.

When available, `standings[sleeve_id]` gives the assessed window's
`net_return` and exposure-matched SPY `benchmark_return` as fractions.
They use peak invested capital and exclude later trading. Missing returns
mean the comparison is unavailable.

## Routes

`GET /v1/forward-trials` returns `trials` (oldest admission first), `runs`
(the last 30, latest first), `decisions` (each lead's latest decision) and
`books`: for each trial book, every sleeve's record (cycles, orders, open
orders, fills, holdings, last target and budget) and `standings`, each
concluded trial sleeve's assessment, promotion and last review, read from the
book's journal when asked. It also returns `kalshi_trials`, every Kalshi
trial declaration with `"venue": "kalshi"`, oldest first; `kalshi_standings`,
by Kalshi trial ID, each concluded trial's `outcome`, its `promoted_sleeve`,
its `promotion` (`promoted`, `waiting`, `demoted`, `retired`, or absent when
it did not pass) and the promoted sleeve's latest `review`; and `programme`:
the rule and `total` (`K`), with the `stock` and `kalshi` counts.

## Storage

Migration `0139_forward_trials.sql` adds two immutable tables:

- `mantik_forward_trial_runs`: one row per admission run, with its decisions.
- `mantik_forward_trials`: one row per trial. A trial must reference a stored
  `lead` check of the same strategy; `(set_id, number)` and `strategy_id` are
  unique.

Updates and deletes are refused on both.

Migration `0140_forward_trial_outcomes.sql` adds
`mantik_forward_trial_outcomes`: one immutable row per concluded trial,
referencing its trial and its history check. The trial and its plan are each
unique. Schema 140 needs this release or later.

Migration `0147_kalshi_forward_trials.sql` (schema 147) adds
`mantik_kalshi_forward_trials`: one immutable row per Kalshi trial
declaration. The recipe identity and the book's sleeve are each unique, the
book must exist, and a named history check must exist. Storage refuses a
declaration whose sleeve is already open, and a history check that is not a
passed check of the same recipe. Updates, deletes and truncation are refused.

Migration `0148_kalshi_trial_outcomes.sql` (schema 148) adds three immutable
tables:

- `mantik_kalshi_forward_trial_outcomes`: one row per concluded Kalshi
  trial, referencing its trial. Storage refuses an outcome before the trial's
  outcome deadline; the first outcome recorded stands.
- `mantik_kalshi_sleeve_reviews`: one row per promoted sleeve and New York
  date. A review needs a passed outcome whose promoted sleeve it names.
- `mantik_kalshi_cycle_days`: the New York dates on which a book's cycle
  saved it.

Updates, deletes and truncation are refused on all three.
