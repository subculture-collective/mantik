# Forward trials

A forward trial is a small paper-money test of a theory that the
[history check](theory-check.md) recorded as a `lead`. It is step 4 of the
[research loop](../plans/research-loop.md). Each trial trades its theory's own
stocks, 1 to 20 of them, as one sleeve of a trial book. The trial book is a
[capped book](capped-equity-book.md) on a second Alpaca paper account and is
funded from that account's balance. A trial's forward record is what step 5
will assess.

Admission is code. No model admits, sizes, trades or starts a trial. A trial
earns no historical credit: its gate decision is `forward_only`, the same
status a model-driven strategy gets, and nothing about a trial suggests the
theory is profitable.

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
| Outcome deadline | Window end + 90 days |
| `MinSessions` | 126 |
| `MinIndependentDecisions` | 2 |
| `MaxHoldingSeconds` | 90 days |
| `ExitLeadSeconds` | 5 days |
| `ExpectedMaxCycleGapSeconds` | 4 days |
| `MinimumNetExcess` | `0` |
| `MaximumDrawdown` | `0.3` |
| `MaxSearchTrials` | 1 |
| Benchmark | Hold SPY: spec `hold`, version `1`, parameter `asset=SPY` |

The benchmark is the same for every trial, whatever stocks it trades: holding
SPY over the same window.

The plan's policy, `prospective-forward-only-v1`, follows the policy v2 timing
rules: 126 sessions, a window of at least 168 days, an outcome at least 189
days after the start, a replay tolerance (`0.01`), purge and embargo of 90
days, and alpha of 500 basis points. Step 5 has not built this policy yet, so
assessing a trial answers `unavailable` with reason
`forward_only_policy_not_built`.

## Commands

```sh
mantik forward-trials --action admit \
  --database-env MANTIK_DATABASE_URL \
  --book trial-book \
  --credentials-file ~/.config/mantik/trial-credentials.json \
  --journal ~/.local/state/mantik/trial-admit-journal
```

| Flag | Meaning |
| --- | --- |
| `--action` | `admit`, or `show` (the default) |
| `--database-env` | Environment variable holding the PostgreSQL URL |
| `--book` | The trial book (admit) |
| `--credentials-file` | Mode-0600 Alpaca credentials for the trial account (admit). Admission reads only the market calendar |
| `--journal` | Absolute path of a private journal directory for the calendar read (admit) |

`--action show` prints every trial, the last 30 runs and each lead's latest
decision as JSON.

## Routes

`GET /v1/forward-trials` returns `trials` (oldest admission first), `runs`
(the last 30, latest first) and `decisions` (each lead's latest decision).

## Storage

Migration `0139_forward_trials.sql` adds two immutable tables:

- `mantik_forward_trial_runs`: one row per admission run, with its decisions.
- `mantik_forward_trials`: one row per trial. A trial must reference a stored
  `lead` check of the same strategy; `(set_id, number)` and `strategy_id` are
  unique.

Updates and deletes are refused on both.
