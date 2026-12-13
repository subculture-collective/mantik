# Kalshi history check

`mantik kalshi-history-check` replays the longshot recipe
([`kalshi-longshot-v1`](kalshi-recipes.md#kalshi-longshot-v1)) over settled
Kalshi markets in its scope and stores a record of what it would have done
([#416](https://github.com/subculture-collective/mantik/issues/416)).

The check is a filter, not evidence. It ranks and drops recipes before a
forward trial, as the stock [history check](theory-check.md) does, and earns no
credit toward qualification. Every record says so: `evidence_class` is
`historical_market_unqualified`, `qualification_credit` is `false`, and
`statement` repeats it. A pass means only that the recipe was not dropped on
settled history. Whoever wrote the recipe may have seen these prices, and a
pass can still be luck. Forward trials are the only evidence. The check cannot
admit a recipe to a trial.

Only the longshot recipe can be checked. Weather and maker recipes need past
forecasts or fills that cannot be rebuilt ([plan](../plans/kalshi-decision-engine.md#history-check)).

## Running it

```sh
mantik kalshi-history-check \
  --database-url "$DATABASE_URL" \
  --journal /abs/private/kalshi-history-journal \
  --recipe kalshi-longshot-v1
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `--recipe` | required | The recipe's identity (64 hex characters) or its label |
| `--journal` | required | Absolute private directory (mode 0700) for every raw response |
| `--database-url` | `DATABASE_URL` | An isolated Mantik PostgreSQL database |
| `--since` | five years before `--until` | First close date counted, `YYYY-MM-DD` |
| `--until` | now | Markets that close before this date count |
| `--cash` | `1000` | Opening cash of the replayed sleeve, in dollars (1 to 10,000) |
| `--pace` | `300ms` | Least time between two requests, at least 250 ms |

It prints the stored record as JSON. A failed run prints its record and exits
non-zero.

It sends no credentials and has no order capability. Every response, errors
and HTTP 429 included, is fsynced to the journal before it is parsed. Requests
are paced (candlestick reads cost 50 of the 600-token public budget, which
refills about 200 a second; see the [data spike](kalshi-data.md#5-unauthenticated-rate-limits)),
and an HTTP 429 is retried up to five times, waiting 2 s and doubling. A run
reads one candlestick response per market. Five years of `KXHIGHCHI` and
`KXHIGHNY` are about 20,000 markets, so a full run takes about two hours at the
default pace.

## What it reads

For each series in the recipe's scope:

1. The series (`/series/{ticker}`), for its category, fee terms and settlement
   sources, as they are at check time.
2. Settled markets that close in the window, from both routes Kalshi splits
   them across: `/markets?status=settled` (after the cutoff) and
   `/historical/markets` (before it, currently 2026-10-14). Pages hold 200
   markets so each stays under the client's 1 MiB limit; the archive route
   ignores `min_close_ts`, so paging stops at a page that closes wholly before
   `--since`.
3. Each market's hourly candlesticks from the close window plus an hour before
   it up to close: `/series/{series}/markets/{ticker}/candlesticks` for live
   markets and `/historical/markets/{ticker}/candlesticks` for archived ones.
   Both price formats are read (`close` and `close_dollars`).

Markets listed before Kalshi's `KX` prefix (such as `HIGHCHI-21AUG19-T81`
under `KXHIGHCHI`) are given the prefix so the recipe's scope covers them. The
record keeps both tickers.

The check never reads `last_price_dollars`, which on a settled market is the
last trade, not a price before close.

## The replay

The check steps through every hourly candle end, oldest first. At each one it
rebuilds the snapshot the recipe would have seen then and asks it once through
`RunRecipe`:

- Each market with a candle ending at that time, marked open, observed then.
- A book rebuilt from the candle's closing quote: the YES bid is `yes_bid`,
  the NO bid is $1 less `yes_ask`. Candlesticks carry no depth, so each side is
  given the recipe's `max_contracts`. A missing bid leaves that side empty.
- Each market's event, with no fee override, so the series' fee terms apply.
- The sleeve: cash, positions and settled markets so far.

Nothing observed after the decision time is in the snapshot; `RunRecipe`
refuses one that has it. Held markets settle at Kalshi's `settlement_ts` with
the official `result`.

### Cost assumption

Every record states this in `cost_assumption`:

- Each intent fills at once as a taker at the favourite's ask from that
  candle, for its whole size. Depth is assumed.
- No maker fill is simulated. A post-only intent (the default `maker`
  execution) fills at the ask, the dearer price, not at its bid. The record
  keeps the recipe's own limit and post-only flag beside the fill.
- The taker fee is Kalshi's 0.07 × contracts × price × (1 − price) × the
  series' fee multiplier, rounded up to the cent per fill. The series' fee terms
  read at check time are used for every year; past fee schedules and event fee
  overrides are not modelled.
- A void or unresolved market returns its cost and fee.

## The record

| Field | Meaning |
| --- | --- |
| `markets` | Every settled market: both tickers, event, series, category, route, close and settlement times, result, the SHA-256 of its market object and of its candlestick response, the candle count, the reason the recipe gave, and its fill if any (decision time, as-of YES bid and ask, side, price, contracts, cost, fee, payout and net) |
| `totals`, `by_year`, `by_category` | Markets, fills, winning fills, contracts, cost, fees, payout and net after fees, in microdollars; years are close years in UTC |
| `reasons` | How many markets ended on each reason. A market keeps its last reason inside the close window; `no_candles` means Kalshi returned none |
| `series` | Each series' category, response hash and how many markets came from each route |
| `score` | The deflated score (below) |
| `verdict`, `reason` | `passed_filter`, `dropped` or `failed`, with the reason |
| `requests` | Requests sent, retries included |

### Score

Each fill's return is its net divided by its cost and fee. The score is the
probability that the Sharpe ratio of those returns beats the best one
expected from as many tries with no skill (`backtest.DeflatedSharpe`, as in
the [stock check](theory-check.md#scores)). The number of tries is every Kalshi
history check run started so far, this one, failed runs and unfinished runs
included. The spread of Sharpe ratios is the sample standard deviation of the
stored checks' Sharpe ratios and this one's, never less than 1/√N. With fewer
than four fills there is no score (`too_few_fills`). The score ranks; it does
not decide the verdict.

### Verdict

The first that applies drops the recipe:

| Dropped because | |
| --- | --- |
| it never filled in N settled markets | No intent at all |
| it returned $X after taker fees over N fills | Net is zero or less |
| it filled in N events; its evaluation needs M | Fewer events with a fill than the recipe's evaluation requires (60 for `prospective-kalshi-event-v1`) |

Otherwise the verdict is `passed_filter`, and the reason ends "A pass is a
filter on history and nothing more; it earns no credit". A run that cannot
read or replay its history is recorded as `failed` with the reason.

## Storage

Migration 0145 (schema 145) adds two append-only tables:

- `mantik_kalshi_history_check_runs` holds one row per run, written when the
  run starts and before anything is read, so every run is counted.
- `mantik_kalshi_history_checks` holds a finished run's verdict, its Sharpe
  ratio (null without a score) and the record's exact JSON bytes with their
  SHA-256.

An identical retry is a no-op and a changed one is refused; triggers refuse
update, delete and truncate. Both tables must travel together in backups. An
older binary refuses schema 145. Rollback needs a compatible binary or an
isolated restored database, not deleted rows.
