# Kalshi in the decision engine

Status: approved 2026-12-13. The owner took every recommended default in
[Owner decisions](#owner-decisions) (#407). This plan works inside the
[trading system design](trading-system.md) and keeps its anti-goals: code
makes every money decision, nothing trades without passing the gates, and
paper results must not flatter.

## Short answer

Mantik can already collect Kalshi weather markets, forecast them, simulate a
taker fill, settle and score the forecast. Each of those is a command someone
runs by hand, and the book lives in memory for one command. Epic I (#56) closed
on 2026-11-27 after one hand-picked diagnostic trade.

This plan makes Kalshi strategies run the same lifecycle as stock strategies,
on a schedule and with no one running commands:

1. collect markets, books, trade prints and results;
2. decide in code from versioned recipes;
3. simulate fills against the recorded Kalshi books and trades;
4. keep every order, fill and settlement in a durable paper book;
5. admit recipes to forward trials, assess them and promote or drop them.

Kalshi results stay in their own book. They never enter the stock portfolio,
the SPY comparison or the 1.0 exit.

### Paper first, live only after proven profit

Kalshi has no paper account like Alpaca's. Its demo exchange runs on mock
money, but only other demo users trade there, so a fill on it says nothing
about the real market. Mantik therefore builds its own Kalshi paper trading:
the paper book fills simulated orders against the real Kalshi books and trade
prints it records, charges Kalshi's fees and settles on Kalshi's official
results.

Live trading is the goal for both stocks and Kalshi, and it starts only after
paper results prove a strategy profitable (owner, 2026-12-13). For stocks that
is the roadmap's 2.0 bar. For Kalshi, at least a promoted sleeve must have
passed its forward trial and stayed profitable after fees; the exact measure is
set in a separate live-trading plan before any real order. Nothing in this
plan places a real Kalshi order: the client reads public data only and holds no
credentials.

## What exists today

| Part | What it does | What is missing |
| --- | --- | --- |
| Collection (`kalshi-collect`, `serve --kalshi-collect`) | One page of open markets and their books for one series, stored append-only; the worker collects every page, event observation, book and new trade print for each series in scope every 15 minutes ([reference](../reference/kalshi-data.md#the-collection-worker)) | Results are recorded for watched and forecast markets ([official results](../reference/kalshi-data.md#official-results)); the cycle watches every market a sleeve holds or quotes. |
| Weather forecasts (`kalshi-weather-predict`, `-settle`, `-calibration`) | `daily-high-normal-v1` for Chicago and New York next-day highs; official settlement; Brier score and buckets ([reference](../reference/kalshi-weather.md)) | No schedule, so calibration has one settled market. |
| Paper book (`internal/kalshi.NotionalBook`) | Taker fills from recorded depth with Kalshi's quadratic fee; official settlement ([reference](../reference/kalshi-simulation.md)) | Kept in PostgreSQL as sleeves and a command log since #398 ([reference](../reference/kalshi-book.md)). The cycle (`serve --kalshi-cycle`, #406) runs each sleeve's recipe every 15 minutes with the safety checks, taker fills, expiry, settlement from the general results table and result watches ([reference](../reference/kalshi-book.md#the-cycle)). |
| Maker policy (`PlaceWeatherMaker`) | Fee-aware, quarter-Kelly, post-only intents once a calibration bucket has 20 settled markets ([reference](../reference/kalshi-maker.md)) | Maker intents never fill: nothing models a resting order being hit. |
| Recipes (`kalshi-weather-maker-v1`) | Versioned strategies with scope, safety conditions and evaluation, identified by hash; the maker policy is the first ([reference](../reference/kalshi-recipes.md)) | The cycle runs them in sleeves that name them (`kalshi-book --action add-rehearsal --recipe …`) and enforces their safety conditions. |
| Paper check (`scripts/kalshicheck`) | The one diagnostic trade that closed #56 ([reference](../reference/kalshi-paper-check.md)) | Not a strategy and earns no credit. |

The [decision engine evaluation](decision-engine-evaluation.md) found that this
older research machinery and the strategy core share no code path. This plan
joins Kalshi to the strategy core's lifecycle: declarations, trials, the
forward programme, assessment, promotion, the overseer, readiness, the apps
and the daily brief.

## Strategies from the prediction-markets video

The owner supplied a video transcript about who wins on prediction markets.
It reports work on Polymarket's public trade history (Kalshi does not publish
who made each trade): about 0.1% of accounts take 65% of the profits, and 69% of
accounts lose money. The study it cites found that the consistent winners do
three things: react fast to news, avoid longshots and take arbitrage. Market
makers in that study earned more on average than those winners. The video's
own weather market-making bot started with $103 and was down $21.50 after one
week.

| Strategy in the video | In this plan | Why |
| --- | --- | --- |
| Know more than the market (Theo's own polls; a forecast model as the anchor) | **Calibrated forecasts** from free public data: the existing weather model, more weather stations, then one economic-release series | Paid data is a 1.0 non-goal, so no commissioned polls |
| Market making: quote both sides around a fair value, capture the spread, favour illiquid markets | **Two-sided weather maker** (`kalshi-weather-two-sided-v1`), with inventory limits | Needs a maker fill model first; today's book never fills a resting order |
| Avoid longshots: longshots are overpriced because bettors like big payoffs | **Longshot fade** (`kalshi-longshot-v1`): sell the longshot by buying the other side, fee-aware | Needs no forecast, and settled Kalshi history may allow a history check |
| Arbitrage in mutually exclusive outcomes: all YES under $1, or all NO under n − 1 dollars | **Bucket arbitrage** (`kalshi-bucket-arb-v1`), plus a log of every opportunity seen | Fees may remove most of it; the log shows how often it exists |
| React faster to news (a Fed announcement) | Out | Latency-sensitive trading is a 1.0 non-goal, and the video's own experts say firms with faster connections win it |
| Insider information | Out | Illegal; the video's largest case was charged as commodities fraud |
| Risk large sums | Not applicable | The book is paper money |

The video also notes that Kalshi's market makers include Susquehanna and a
Kalshi subsidiary. The default expectation is that each recipe fails its
forward trial. The point is to learn that on paper, cheaply and honestly.

## Design

### The paper book

- One durable book in PostgreSQL: an append-only log of commands (open, order,
  cancel, fill, expiry, settlement) replayed through the existing
  `NotionalBook`. Writers check the version they read, as the capped stock
  book does.
- Sleeves inside the book: a labelled rehearsal sleeve with no credit, trial
  sleeves and promoted sleeves. Each sleeve's cash, inventory and fills are
  separate; the book's caps apply across all of them.
- **Taker fills** keep the depth model `kalshi-notional-depth-fees-v3`.
- **Maker fills** are new (`v4`). A resting buy fills only from public trade
  prints after it was placed. At its own price it waits behind the quantity
  displayed ahead of it when it was placed; cancellations ahead of it are
  ignored. A print at a worse price means its level was cleared, so it fills.
  This cannot show that our order would have changed what other traders did;
  that limit is reported with every maker fill.
- Positions are net per market, as Kalshi holds them: buying NO while holding
  YES closes YES. The spike confirms this and the maker fee rules.
- Settlement reads a general table of official binary results, not only the
  weather table.

### Collection

A service worker (`serve --kalshi-collect`) reads, for each series in scope:
open markets (all pages), events (fee terms and whether outcomes are mutually
exclusive), books, and public trade prints. It also polls markets that a
sleeve holds, quotes or forecast until Kalshi finalizes them, and records the
official result. Every response goes to the private journal before parsing,
as today. Readiness reports `kalshi_collection`.

### Forecasts

A worker (`serve --kalshi-weather`, #403) forecasts each supported next-day
weather market and settles it after Kalshi finalizes it. It lists the open
markets itself, so it does not wait for the collection worker. Calibration is the existing
earliest-prediction-per-market rule. The weather maker cannot quote until a
bucket holds 20 settled markets: with two cities that takes about one to two
months of daily forecasts, so this worker ships first. More stations shorten
the wait.

Economic releases come later. FRED is out (owner decision 25 stopped new FRED
fetches), and monthly releases settle too rarely to calibrate from Mantik's
own forecasts. A spike picks a free source whose own published history can
calibrate it, and the owner approves it.

The owner approved weekly initial jobless claims (`KXJOBLESSCLAIMS`, #400).
A worker (`serve --kalshi-claims`, #419) forecasts each open market once the
prior week's advance figure is out and records Kalshi's official result; its
calibration reports Mantik's own forecasts apart from a replay over DOL's
history ([reference](../reference/kalshi-claims.md)).

### Recipes

Each Kalshi strategy is a versioned recipe in code: its parameters, the
markets it may trade, its safety conditions and its evaluation. Its identity
is the hash of all of these. A model cannot write, change or activate a
recipe; it may explain finished decisions in the brief. Model-proposed Kalshi
theories are out of scope.

Recipes in this plan:

| Recipe | Rule |
| --- | --- |
| `kalshi-weather-maker-v1` | Today's maker policy, moved into the recipe form |
| `kalshi-weather-two-sided-v1` | Bids on YES and NO around the calibrated probability, less a half-spread, skewed against held inventory ([reference](../reference/kalshi-recipes.md#kalshi-weather-two-sided-v1)) |
| `kalshi-longshot-v1` | Near close, buys the favourite's side of contracts priced at or below a longshot threshold, after fees |
| `kalshi-bucket-arb-v1` | In a mutually exclusive event, buys every leg when the total after fees is below the payout by a margin, from one snapshot; every opportunity seen is logged ([reference](../reference/kalshi-recipes.md#kalshi-bucket-arb-v1)) |

### The cycle

A worker (`serve --kalshi-cycle`) runs every sleeve on a fixed cycle. Each
run reads one as-of snapshot, asks the recipe for intents, applies the safety
checks, writes the intents, runs the fill pass (taker against the next book,
maker against trade prints since the last run), expires old intents and
settles finalized markets. Safety checks:

- caps per market, per event, per sleeve and for the book (the maker policy's
  5% risk cap, never above 20%);
- no fresh book or no fresh forecast: cancel the sleeve's resting intents;
- a daily loss brake per sleeve and for the book;
- an owner pause, `mantik kalshi-book --action pause`.

The cycle needs no model and keeps running when models are down.

### History check

Only the longshot recipe can be checked on history: Kalshi's public API
gives settled markets with candlestick prices before close. The check is a filter, as the
stock [history check](../reference/theory-check.md) is: it ranks and drops,
and earns no credit. Weather and maker recipes cannot be checked on history:
past forecast inputs cannot be rebuilt, and maker fills need trade prints and
books Mantik did not record. They go straight to forward trials, which are the
only evidence anyway (owner decision, 2026-12-11).
`mantik kalshi-history-check` runs it ([reference](../reference/kalshi-history-check.md)).

### Forward trials and assessment

- A trial is a sleeve in the Kalshi book, declared before its first intent:
  recipe identity, markets in scope, budget, window and minimum events.
- Kalshi trials join the existing forward programme, so `K` counts stock and
  Kalshi trials together and the bar cannot be lowered for either.
- Assessment policy `prospective-kalshi-event-v1` (owner decision): the unit
  is a settled Kalshi event in which the sleeve had a fill. Its return is the
  net result after fees divided by the most the sleeve had at risk in that
  event. A pass needs at least 60 such events, a mean above zero, a one-sided
  t at or above the critical value at level α / K, and drawdown within 30%.
  The window ends after 126 sessions; fewer than 60 events by then fails with
  `too_few_forward_trades`, as a stock trial does. Brier scores against the
  market's own implied probability are reported beside it as diagnostics.
- A recipe that quotes from a forecast trades only while that forecast has
  [beaten the market's price](../reference/kalshi-paper-check.md#beating-the-market)
  (owner decision, 2026-12-23).
- A pass promotes the sleeve to the Kalshi book's qualified share. The
  overseer reviews promoted sleeves daily and can cut, demote or retire them.

### Reporting

The API, terminal app, web app and daily brief get a Kalshi section: markets,
forecasts and calibration, the book (sleeves, positions, intents, fills,
settlements), the arbitrage log, trials and outcomes. It is never added to the
stock portfolio's totals or the SPY comparison.

## Owner decisions

On 2026-12-13 the owner approved every recommended default
([#407](https://github.com/subculture-collective/mantik/issues/407)). The
economic source is still chosen by the spike in Epic PE. Changes since then
carry their own date.

| # | Question | Decision (2026-12-13) |
| --- | --- | --- |
| 1 | Cycle frequency | Every 15 minutes while a market in scope is open. The 1.0 non-goal on intraday trading exists because the free stock feed is IEX-only; Kalshi's own book is complete and free, and the cycle does not race news. |
| 2 | Markets in scope | Weather, economics and financial index ranges. No sports, politics, entertainment or markets settled by judgement. Since 2026-12-23, polls and "what will X say" markets are also in scope for collecting and scoring only. Trading them needs a separate decision. |
| 3 | Paper size | $10,000 book; $1,000 per trial; at most 8 trials at once; a promoted sleeve at most 20% of the book. |
| 4 | Assessment | `prospective-kalshi-event-v1` as above: 60 events, t at α / K, drawdown within 30%, 126-session window. |
| 5 | Shared programme | Kalshi trials count in the same `K` as stock trials. |
| 6 | Economic source | Approved by the owner 2026-12-13 (#400): weekly initial jobless claims (`KXJOBLESSCLAIMS`), forecast from DOL data, publication rule `dol-claims-advance-thursday-0830-ny-v1`. Runner-up: the Cleveland Fed CPI nowcast. See [the research note](../research/kalshi-economic-source.md). |

## Build order

The work is tracked in [roadmap #392](https://github.com/subculture-collective/mantik/issues/392), with five epics:

- **[PA #393](https://github.com/subculture-collective/mantik/issues/393), collect Kalshi data and forecasts on a schedule.** API spike, event
  storage, the collection worker, official results, trade prints, the weather
  worker, and a rollout on the production server so calibration starts accumulating.
- **[PB #394](https://github.com/subculture-collective/mantik/issues/394), trade Kalshi sleeves in a durable paper book.** The durable book,
  recipes, the cycle with a rehearsal sleeve, maker fills, the API and
  terminal views, the web app, the brief, and a rollout.
- **[PC #395](https://github.com/subculture-collective/mantik/issues/395), strategies from the video.** Two-sided maker, longshot fade and its
  history check, and bucket arbitrage.
- **[PD #396](https://github.com/subculture-collective/mantik/issues/396), forward trials and promotion.** The owner's settings (recorded
  2026-12-13), trial admission, assessment and promotion, and a rollout.
- **[PE #397](https://github.com/subculture-collective/mantik/issues/397), forecast more markets.** More weather stations, the economic-source
  spike and one economic-release forecast.

## What this costs, and what it does not promise

- Weather calibration takes one to two months of forecasts before the weather
  maker can quote. Trials then need at least 60 filled events, at least a
  month more, and longer if maker fills are rare.
- Collection adds rows for every book and trade print in scope; the spike
  measures the rate before the worker is enabled.
- Nothing here shows that any recipe has an edge. The video's experts advised
  against trading prediction markets without a proven strategy, and its own
  bot lost money in its first week. Mantik's trials exist to find that out
  without risking money.
