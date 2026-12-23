# Kalshi paper book

Kalshi has no paper account that fills against the real market, so Mantik
keeps its own paper trading for Kalshi. A paper book holds a paper balance in
PostgreSQL and splits it into sleeves. Each sleeve trades through its own
[`NotionalBook`](kalshi-simulation.md): taker fills against recorded depth,
Kalshi's fees, and official settlement. Nothing in the book places a real
Kalshi order or holds Kalshi credentials. Amounts are integer microdollars.

## Sleeves

A sleeve is funded from the book's unallocated balance when it opens and
keeps its own cash, positions, quotes and fills. Its label is fixed:

| Label | Credit |
| --- | --- |
| `rehearsal` | None. The report says "none: a rehearsal sleeve earns no credit". |
| `trial` | Only from its forward-trial assessment. |
| `promoted` | Passed its forward trial. |

The sum of the sleeves' capital cannot exceed the book's paper balance.

A sleeve can name the [recipe](kalshi-recipes.md) the cycle runs in it. The
`open` command stores the recipe's identity, the SHA-256 of its declaration,
so a sleeve keeps running the same version: a changed recipe is a new
identity and needs a new sleeve. A sleeve with no recipe is never asked for
intents, but the cycle still fills, expires and settles what it holds.

## Command log

The book is an append-only log of commands. Loading a book replays the log
through `NotionalBook`, so a reloaded book gives the same report as the run
that wrote it. Commands:

| Kind | What it records | Evidence hashes |
| --- | --- | --- |
| `open` | A sleeve, its label and capital, and the recipe it runs, if any | none |
| `order` | A taker order and its cutoff, with the number of fills that follow; or a resting intent: a maker quote, or a taker intent waiting for the next book | taker order: market, series, event, book; resting intent: market, event, book, and the calibration and prediction when a forecast was used |
| `fill` | One taker fill, right after its order; or one maker fill of a resting buy, on its own | taker fill: book, series, event; maker fill: placement book, series, event and the response pages that held its prints |
| `cancel` | A resting intent withdrawn, with the reason when the cycle withdrew it | the intent's hashes |
| `expiry` | Elapsed resting intents ended at a clock | none |
| `settlement` | Kalshi's official result for one market | the retained result |
| `pause`, `resume` | The owner's pause, for the whole book | none |

Replay does not re-read source records: it applies the recorded fills with
the arithmetic `Execute` used and checks that each fill belongs to its order,
respects its limit and carries its order's evidence hashes. The hashes name
the retained market, book, event and settlement records, so a fill can be
checked against its sources later.

A paused book refuses ordinary orders and new maker quotes. Cancels, expiry,
settlement and maker fills of quotes already resting still apply. The separate
[protective sale](kalshi-portfolio-routing.md#deliver-a-protective-sale)
path can sell covered contracts during a pause.

A maker fill command carries the whole fill (prints, fee
terms, queue ahead and the stated limit); replay checks it against its
resting order, recomputes its fee from the recorded fee terms and its netting
from the book, and applies it with the same arithmetic.

## The cycle

`mantik serve --kalshi-cycle --kalshi-cycle-book <book>` runs every sleeve
of one paper book every `--kalshi-cycle-interval` (default 15 minutes). The
worker reads stored records only, so collection (`--kalshi-collect`) and,
for weather recipes, forecasts (`--kalshi-weather`) must run too. It calls
no model and places no real order, so it keeps running when every model is
unavailable. Each run, at one clock:

0. **Oversight** of the book's [Kalshi trials](forward-trials.md#kalshi-assessment-and-promotion):
   a trial past its outcome deadline is assessed once, a pass opens its
   promoted sleeve, and each promoted sleeve is reviewed on the first run of
   each New York day. The result is a control per sleeve, applied in step 6.
1. **Fills.** Each resting taker intent executes as a taker order against
   the newest book recorded after it was placed and before it expired, at
   that book's clock (oldest book first). Without such a book it keeps
   resting. Whatever does not fill is dropped, as with any taker order. An
   intent whose market closed, or whose fee evidence is missing, is
   cancelled with reason `fill_refused` or `fill_evidence_unavailable`.
2. **Maker fills** (`kalshi.FillMakersFromPrints`, model
   `kalshi-notional-maker-prints-v4`). Each resting post-only buy fills from
   the public trade prints made after it was placed and before the earlier
   of its expiry and the cycle clock, at its limit price and at the cycle
   clock. The rules are in
   [the simulation reference](kalshi-simulation.md#maker-fills-from-trade-prints).
   Each run applies the rules to all of the intent's prints from placement
   and records only what it fills beyond earlier runs, so a print is never
   counted twice and a print stored late still counts while the intent
   rests. An intent whose placement book, market or event fee terms are
   missing is cancelled with reason `fill_evidence_unavailable`. The report
   counts intents filled in `maker_filled`.
3. **Expiry** of every intent past its expiry time.
4. **Settlement** of each market the sleeve holds or quotes, from the
   general table of official results (`PaperBook.SettleResult`). An
   unscored result (a voided market) settles nothing and is reported.
5. **Snapshot.** One as-of read for all sleeves: the open markets in any
   sleeve's recipe scope, each one's newest book and event terms, and the
   weather forecasts and outcomes when a recipe reads forecasts.
6. **Safety checks**, per sleeve with a known recipe, in this order:
   - no fresh data: if the newest open market, the newest book or (for a
     recipe that reads forecasts) the newest forecast in its scope is older
     than the recipe's stale-data limit, every resting intent in the sleeve
     is cancelled with reason `no_fresh_market`, `no_fresh_book` or
     `no_fresh_forecast`, and the sleeve asks for nothing;
   - a sleeve control from oversight: a trial sleeve whose window ended
     (`trial_window_ended`), or a promoted sleeve a review demoted
     (`demoted`) or retired (`retired`), cancels its resting intents with
     that reason and asks for nothing. A review's cut halves the recipe's
     market, event and sleeve caps in the sleeve (step 7);
   - the forecast gate: a sleeve whose recipe quotes from a forecast model
     that has not
     [beaten the market's price](kalshi-paper-check.md#beating-the-market)
     cancels its resting intents with `forecast_not_beating_market` and asks
     for nothing;
   - the owner's pause (`mantik kalshi-book --action pause`) stops new
     intents;
   - the daily loss brake: when the sleeve's realized result since
     midnight New York time is a loss at or above the recipe's brake, or
     the whole book's is at or above 2.5% of its balance, the sleeve asks
     for nothing. The realized result counts the markets settled that day:
     payouts and sale proceeds less purchase costs and fees.
7. **Recipe.** The recipe gets the snapshot and the sleeve's own state
   (`kalshi.RunRecipe`). Each decision's intents are checked together
   against the caps: exposure is resting reserves plus $1 a contract held,
   and a buy counts $1 a contract. The caps are the recipe's per market,
   per event and per sleeve, and the book's: 5% of its balance across all
   sleeves (the maker policy's risk cap; the code refuses more than 20%).
   A decision that would break a cap is refused with the cap's name. The
   rest are written as resting intents: post-only intents as maker quotes,
   others as taker intents for the next run's fill pass.
8. **Watches.** Each market a sleeve holds or quotes is recorded with
   `WatchKalshiResults`, so the collection worker asks Kalshi for its
   result after close.

The worker then saves the book at the version it read and records the New
York date in `mantik_kalshi_cycle_days`, which a trial's assessment counts.
If another writer
saved first, such as `kalshi-book --action pause`, it reloads the book and
runs once more. Because intents and fills are saved only with the version
check, a restart resumes from the stored book: a resting intent makes its
recipe abstain, an executed order is not executed again and a settled
market is not paid again.

`mantik readiness --scope kalshi_cycle`, `/v1/readiness/kalshi_cycle` and
`/readyz?scope=kalshi_cycle` report the `kalshi_cycle` capability:

| Status | Code | Meaning |
| --- | --- | --- |
| `not_configured` | `kalshi_cycle_not_configured` | The service runs without `--kalshi-cycle` |
| `ready` | `kalshi_cycle_running` | A cycle in which every sleeve succeeded finished in the last two intervals |
| `degraded` | `kalshi_cycle_not_started` | No cycle has succeeded yet, and the worker started less than two intervals ago |
| `degraded` | `kalshi_cycle_stale` | No cycle has succeeded in the last two intervals |

Each run is logged with what it did in every sleeve: taker and maker fills, expired and
cancelled intents with reasons, settlements, placed intents, refusals by
cap, abstentions by reason, and why a sleeve placed nothing (`stopped`).

## In the service and the terminal app

Read-only routes, all behind the service token. They read stored records and
call no provider, so they work when the workers are off. Amounts are integer
microdollars, as in the report.

| Route | Reply |
| --- | --- |
| `GET /v1/kalshi/markets?limit=` | The newest stored record of each collected market, newest first: ticker, series, event, title, status, close and expiry, resolution source, when it was seen and its SHA-256, without the raw response. `total` counts them all; `limit` is 1 to 5000 and defaults to 500 |
| `GET /v1/kalshi/forecasts?limit=` | Stored weather forecasts, newest first, each with `settled`, and once Kalshi settled the market `yes`, `settled_at` and the forecast's `brier` score |
| `GET /v1/kalshi/calibration` and `/v1/kalshi/calibration/daily-high-normal-v2` | [Calibration](kalshi-weather.md) of one model version |
| `GET /v1/kalshi/opportunities?limit=` | The [arbitrage log](kalshi-recipes.md), newest first |
| `GET /v1/kalshi/book?book=` | The book by sleeve: label, credit, recipe, capital, cash, fees, payouts and reserves, `positions`, resting and ended `intents`, `fills` and `settlements`. `included_in_spy` is always false. Without `book` it reads the book `--kalshi-cycle-book` names, and answers 404 when the service runs no cycle |
| `POST /v1/kalshi/book/pause?book=` and `.../resume` | The owner's pause or resume, saved at the book's version like `mantik kalshi-book`. 409 when the book is already in that state or changed during the save |

The Kalshi tab of `mantik tui` shows them as Markets, Forecasts, Calibration,
Book and Opportunities, and pauses or resumes the book with `p` and `u` after
a yes. A rehearsal sleeve is marked as earning no credit. Kalshi paper money is
never added to the Portfolio or Home totals or compared with SPY. The web
app's [Kalshi tab](web-app.md#kalshi-markets-forecasts-calibration-book-opportunities)
shows the same five views and pauses or resumes the book after the same yes.

## Versions

A book's version is the number of commands in its log. A writer loads the
book, makes its changes in memory and saves them at the version it read
(`kalshi.PaperBook.Save`). If another writer saved first, the save fails with
`ErrPaperBookStale` and the writer must reload. PostgreSQL locks the book row
for each append, so of two writers at the same version exactly one succeeds.

## Tables

Migration `0144_kalshi_paper_books.sql` (schema 144) adds three append-only tables:

- `mantik_kalshi_books`: ID, paper balance, creation time;
- `mantik_kalshi_book_sleeves`: each sleeve's label and capital, written with
  its `open` command;
- `mantik_kalshi_book_commands`: the log, keyed by book and sequence number,
  with kind, sleeve, clock, evidence hashes and JSON payload.

Triggers refuse `UPDATE`, `DELETE` and `TRUNCATE` on all three. Checks refuse
an unknown kind or label, a malformed hash, an order, fill or settlement
without evidence, and a command for a sleeve that was never opened.

Migration `0148_kalshi_trial_outcomes.sql` (schema 148) adds the Kalshi
trial outcomes, the daily reviews of promoted sleeves and the cycled dates;
see [forward trials](forward-trials.md#storage).

## Command

```sh
mantik kalshi-book --action init --book weather --balance 1000
mantik kalshi-book --action open --book weather --sleeve rehearsal --label rehearsal --capital 100
mantik kalshi-book --action add-rehearsal --book weather --recipe kalshi-weather-maker-v1
mantik kalshi-book --action show --book weather
mantik kalshi-book --action pause --book weather
mantik kalshi-book --action resume --book weather
```

The command reads `--database-url`, or `DATABASE_URL` when the flag is
absent. Balances and capital are dollar amounts such as `250` or `12.50`.
`init` is repeatable with the same balance and refused with another one.
Forward-trial sleeves are opened by
[`forward-trials --action admit --venue kalshi`](forward-trials.md#kalshi-trials),
which records each trial's declaration first. `add-rehearsal` opens a no-credit rehearsal sleeve that runs the named
recipe (`kalshi-weather-maker-v1`, `kalshi-longshot-v1` or
`kalshi-weather-two-sided-v1`, with their default parameters) on the cycle; its sleeve ID defaults to `rehearsal-<recipe>` and
its capital to $1,000. `open` takes `--recipe` too.
Every action prints the book's report as JSON: kind `kalshi_paper_book`, the
version, whether it is paused, the paper balance and unallocated balance, and
one entry per sleeve with its label, recipe identity, credit and notional
report. Like the
notional report it has no return field and is never compared with SPY.
