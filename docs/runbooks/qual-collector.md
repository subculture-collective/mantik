# Qualification collector (#168)

`mantik qual-collect` builds one qualification cycle from daily bars, bill
rates, corporate actions and live quotes, then hands it to the book's running
supervisor. It never trades: only a supervisor has the safety worker that new
risk requires. It waits up to 90 seconds for the book to retain the cycle.

Each attempt adds one line to `<journal>/qual-cycles.jsonl`:

| Status | Meaning |
| --- | --- |
| `collected` | The book retained the cycle. |
| `missed` | No cycle happened; `reason` says why. The timer's service tries again ten minutes later, at most five attempts a session, each with a new decision. A session without a cycle is **never** back-filled. |
| `early` | The window opens on a later day, so the collector did nothing. A window that opens later the same day is waited for. |
| `failed` | A setting or input is wrong, or a read failed. Fix it before the next session. |

## Limits

- **Daily bars only.** The strategy must need nothing but daily bars for a fixed
  list of assets; the collector refuses one that also needs a stock universe,
  options, macro data or filings. Each cycle reads the assets' splits and cash
  dividends from Alpaca. Any other action, such as a spin-off or merger, makes
  the cycle missed, because the prices around it cannot be adjusted. A lifecycle
  probe ignores prices, so it needs none of this.
- **Cash or one stock as the benchmark.** The declaration's benchmark spec is
  named `cash`, or `hold` with a single `asset` parameter holding the symbol.
  - The cash index is 1 on the window's first day and compounds the
    [3-month bill yield](../reference/cash-rates.md) for each calendar day after.
  - A stock's index is the midpoint of its quote over its close in the last
    session before the window, adjusted for every split and dividend since.
- **No split while holding.** The book does not apply splits, so close a position
  before its stock splits.
- **One active sleeve.** A qualification cycle holds exactly its window's
  sleeve, and a plan must list every active sleeve, so the book must have no
  other.

## What must be running

- **A supervisor** for the declaration's book, whose `--input` is the
  collector's `--stage` file. Both run the same release.
- **`mantik safety-quotes`**, which refreshes the quotes file that the
  supervisor's safety policy names. Without quotes less than a minute old, the
  supervisor protects nothing and adds no risk. Outside trading hours quotes are
  always older, so it logs a failed safety cycle every interval; that is normal.

The collector retains what else it needs: it reads each asset's daily bars
through the previous session, and for a cash benchmark the
[bill rates](../reference/cash-rates.md). If the bill rates cannot be read, the
retained ones serve until they are ten days old.

## Inputs

- **Declaration and assessment plan**, already retained in the book database
  (`--declaration`, `--plan`).
- **Strategy template** (`--strategy-input`): an `IncubationStrategyInput` JSON
  with the strategy's configuration, sleeve, gate and risk. The compiled
  identity must match the declaration.
- **Credentials** (`--credentials-file`, mode 0600) for Alpaca bars, quotes,
  corporate actions and the calendar. The collector waits up to 16 reads for a
  quote newer than its decision.

Buys are limited at the ask plus the gate's slippage, and sells at the bid less
it.

## Install (owner step)

1. Write `~/.config/mantik/qual-collect.env`, mode 0600. All three services read
   it:

   | Variable | Value |
   | --- | --- |
   | `DATABASE_URL` | The book's database |
   | `QUAL_DECLARATION`, `QUAL_PLAN` | The window's declaration and assessment plan |
   | `QUAL_STRATEGY_INPUT` | The strategy template |
   | `QUAL_BOOK`, `QUAL_ACCOUNT_ID` | The book and its paper account |
   | `QUAL_CREDENTIALS` | The paper credentials file |
   | `QUAL_SAFETY_CONFIG` | The [safety policy](../reference/incubation.md#supervised-terminal-operation), mode 0600 |
   | `QUAL_STAGE` | The cycle file that the collector writes and the supervisor reads |
   | `QUAL_JOURNAL` | A private directory for every journal, mode 0700 |
   | `MANTIK_REPLAY_DIR` | A private directory, absolute, for each book's verified history. Only your own files in it, mode 0600, count |
   | `QUAL_FEED`, `QUAL_ORDER_FEE` | Optional: the live quote feed (`iex`) and each order's fee allowance in dollars (`1`) |

2. Write the safety policy. Its `Symbols` must be every stock the window can
   trade, and its `MaximumHoldingSeconds` the declaration's. Use 60 for
   `IntervalSeconds`: each safety cycle adds an event to the book.

3. Install and start the services:

   ```bash
   mkdir -p ~/.config/systemd/user
   cp scripts/systemd/mantik-{supervisor,safety-quotes,qual-collect}.service \
     scripts/systemd/mantik-qual-collect.timer ~/.config/systemd/user/
   systemctl --user daemon-reload
   systemctl --user enable --now mantik-safety-quotes mantik-supervisor mantik-qual-collect.timer
   ```

4. During trading hours, check that the supervisor reports safety as ready:

   ```bash
   journalctl --user -u mantik-supervisor -u mantik-safety-quotes --since today
   systemctl --user list-timers mantik-qual-collect.timer
   ```

Leave the supervisor running for the whole window, including the weeks after it
in which a position may still be open. A restarted supervisor first rechecks the
book's history, and protects nothing until it has. With `MANTIK_REPLAY_DIR` it
starts from the state that one of these services last verified, at most 64
events back, which takes seconds. The database must still record that exact
state, or the recheck starts over. Without the variable, after its files are
lost, or when the folder cannot be created (the service logs `book replay is
not saved`), the recheck takes over half an hour once the book holds five
months.

The timer fires on weekdays 15 minutes after the open. On a holiday the attempts
are recorded as missed.

Manual one-shot (same command the timer runs):

```bash
mantik qual-collect --database-env DATABASE_URL --declaration <id> \
  --plan <id> --strategy-input <template.json> \
  --credentials-file <paper-credentials.json> --journal <private-dir> \
  --stage <supervisor-input.json>
```
