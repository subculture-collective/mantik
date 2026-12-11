# Qualification collector (#168)

`mantik qual-collect` builds one qualification cycle from retained bars and
rates, corporate actions and live quotes, then hands it to the book's running
supervisor. It never trades: only a supervisor has the safety worker that new
risk requires. It waits up to 90 seconds for the book to retain the cycle.

Each attempt adds one line to `<journal>/qual-cycles.jsonl`:

| Status | Meaning |
| --- | --- |
| `collected` | The book retained the cycle. |
| `missed` | This session's cycle did not happen; `reason` says why. It is **never** back-filled. |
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
  - The cash index is 1 on the window's first day and compounds the retained
    [3-month bill yield](../reference/cash-rates.md) for each calendar day after.
  - A stock's index is the midpoint of its quote over its close in the last
    session before the window, adjusted for every split and dividend since. The
    stock's bars must be retained through the previous session.
- **No split while holding.** The book does not apply splits, so close a position
  before its stock splits.
- **One active sleeve.** A qualification cycle holds exactly its window's
  sleeve, and a plan must list every active sleeve, so the book must have no
  other.

## Before each session

- **A supervisor** is running for the declaration's book, its safety quotes are
  being refreshed, and its `--input` is the collector's `--stage` file. Both run
  the same release. Before the first cycle, put `{}` in that file. Starting one
  is covered in [the recovery drill](paper-recovery-drill.md).
- **Daily bars** for every asset, and for a stock benchmark, are retained
  through the previous session ([daily bars](../reference/daily-bars-worker.md)).
  The runner refuses a cycle with an older bar.
- **Bill rates**, for a cash benchmark, are retained to within ten days
  (`mantik rates-backfill`, see [cash rates](../reference/cash-rates.md)).

## Inputs

- **Declaration and assessment plan**, already retained in the book database
  (`--declaration`, `--plan`).
- **Strategy template** (`--strategy-input`): an `IncubationStrategyInput` JSON
  with the strategy's configuration, sleeve, gate and risk. The compiled
  identity must match the declaration. Bars come from the database.
- **Credentials** (`--credentials-file`, mode 0600) for Alpaca quotes,
  corporate actions and the calendar. The collector waits up to 16 reads for a
  quote newer than its decision.

Buys are limited at the ask plus the gate's slippage, and sells at the bid less
it.

## Install (owner step)

```bash
mkdir -p ~/.config/systemd/user ~/.config/mantik
cp scripts/systemd/mantik-qual-collect.{service,timer} ~/.config/systemd/user/
# Edit ~/.config/mantik/qual-collect.env (mode 0600); the service file lists
# its variables. QUAL_STAGE is required since the collector stopped trading;
# QUAL_ACCOUNT_ID and QUAL_BENCHMARK_SYMBOL are no longer read.
systemctl --user daemon-reload
systemctl --user enable --now mantik-qual-collect.timer
systemctl --user list-timers mantik-qual-collect.timer
```

The timer fires once per weekday, shortly after the open. On a holiday the
attempt is recorded as missed.

Manual one-shot (same command the timer runs):

```bash
mantik qual-collect --database-env DATABASE_URL --declaration <id> \
  --plan <id> --strategy-input <template.json> \
  --credentials-file <paper-credentials.json> --journal <private-dir> \
  --stage <supervisor-input.json>
```
