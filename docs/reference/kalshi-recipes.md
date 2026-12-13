# Kalshi recipes

A recipe is one versioned Kalshi strategy for Mantik's own paper book. It is
code in `internal/kalshi/recipe.go`; a model cannot write, change or activate
one. Each recipe version declares:

- its **parameters**, as a JSON object;
- its **scope**, the Kalshi series it may trade (a market or event is in scope
  when its ticker is the series ticker or starts with it and a hyphen);
- its **safety conditions**;
- its **evaluation**, the assessment its forward trial uses.

`ValidateRecipeSpec` and `RecipeRegistry.Register` refuse a recipe that lacks
any of these. `RecipeRegistry` lets a label such as `kalshi-weather-maker-v1`
name only one identity, so any change needs a new version.

## Identity

`RecipeIdentity` is the SHA-256, in hex, of the canonical JSON of the name,
version, parameters, scope, safety conditions and evaluation. Parameters are
re-encoded with sorted keys and no whitespace, so formatting does not change
the identity; changing any value does.

## Safety conditions

| Field | Meaning |
| --- | --- |
| `max_market_micros`, `max_event_micros`, `max_sleeve_micros` | Caps on pending reserves plus worst-case $1-per-contract inventory, per market, per event and per sleeve. Each is at most the next, and the sleeve cap is at most the $10,000 book. |
| `max_market_age_ns`, `max_book_age_ns`, `max_forecast_age_ns` | Stale-data limits, each at most a day. A forecast age of 0 declares that the recipe reads no forecasts. |
| `daily_loss_brake_micros` | The sleeve's daily loss brake, at most its cap. |

The recipe declares these conditions and its identity includes them. The cycle
([#406](https://github.com/subculture-collective/mantik/issues/406)) enforces
them; recipes do not run on a schedule yet.

## Evaluation

The only accepted policy is `prospective-kalshi-event-v1`, the owner's
decision of 2026-12-13: at least 60 settled events with a fill, a 126-session
window, drawdown within 30%, and `K` shared with stock trials. Brier scores
against the market's implied probability are diagnostics. A recipe may be
stricter (more events, a shorter window, a smaller drawdown) but not weaker.

## Snapshot and decisions

`Recipe.Decide` takes one `RecipeSnapshot` and nothing else: no context, store
or client, so it cannot call a provider. The snapshot is a plain value with an
`AsOf` time and:

- markets (status and close time) and order books, per market;
- events, with whether their markets are mutually exclusive and any fee
  overrides, read from the retained original by `NewSnapshotEvent`;
- weather forecasts and official outcomes, from which calibration is derived;
- the sleeve's own state: cash, positions, resting intents and settled markets
  (`NotionalBook.SleeveState` copies it from an in-memory book).

`RunRecipe` refuses a snapshot holding any row observed after `AsOf`, event
terms that differ from their source, or a sleeve whose reserves exceed its
cash. It then asks the recipe once and refuses its answer if an intent is out
of scope, not at `AsOf`, already expired, reuses an identifier or reserves
more cash than the sleeve has free.

Each `RecipeDecision` names a market or event and a reason. With no intents it
is an abstention; several intents in one decision belong together, such as the
legs of an arbitrage.

## `kalshi-weather-maker-v1`

The [maker policy](kalshi-maker.md) in recipe form. Its parameters are the
forecast model version and the `MakerPolicy`; `DefaultWeatherMakerRecipe` uses
`daily-high-normal-v1`, the default policy, the `KXHIGHCHI` and `KXHIGHNY`
series, $50 caps (5% of a $1,000 trial sleeve), 15-minute stale-data limits, a
$25 daily loss brake and `prospective-kalshi-event-v1`. The policy may not
accept data older than the declared stale-data limits.

For each market in scope it takes the newest open forecast of its model
version and makes the same decision as `PlaceWeatherMaker`, which now calls the
same code. A market the sleeve already quotes is left alone (`quote_resting`),
and each new quote's reserve counts against the next market. Intent
identifiers derive from the recipe identity, market, forecast and clock, so a
repeated run asks for the same order.

## `kalshi-longshot-v1`

The longshot fade, in `internal/kalshi/longshot.go`
([#412](https://github.com/subculture-collective/mantik/issues/412)). Bettors
overpay for longshots, so near close the recipe buys the other side, the
favourite, when the favourite still pays after fees. It reads no forecasts.

Parameters (`LongshotParameters`, all part of the identity):

| Field | Default | Meaning |
| --- | --- | --- |
| `threshold_micros` | 100000 (10 cents) | A side is the longshot when its ask is at or below this. |
| `close_window_ns` | 24 hours | Act only when the market closes within this time. |
| `minimum_margin_micros` | 20000 (2 cents) | $1 less the favourite's price and fee bound must leave at least this. |
| `execution` | `maker` | `maker` bids one cent above the favourite's best bid without crossing its ask (post-only); `taker` takes the favourite's best ask, up to the depth shown there. |
| `max_contracts` | 10 | Contracts per market. |
| `max_markets_per_event` | 1 | Markets of one event the sleeve may hold or quote, so it cannot buy every bucket of an event. |
| `lifetime_ns` | 15 minutes | Intent lifetime, cut to the market's close. |
| `categories` | Climate and Weather, Economics, Financials | Series categories in scope (the series' `category` or `categories`). |

`DefaultLongshotRecipe` uses these defaults over `KXHIGHCHI` and `KXHIGHNY`,
$10 caps per market and per event, a $50 sleeve cap, 15-minute market and book
limits, a zero forecast age, a $25 daily loss brake and
`prospective-kalshi-event-v1`. A non-zero forecast age is refused.

Prices come from the newest order book in the snapshot: the YES ask is $1 less
the best NO bid, and the reverse. The recipe never reads a market's
`last_price_dollars`, which on a settled market is the last trade, not a price
before close. A history check must likewise rebuild pre-close prices from
trades or candlesticks ([data reference](kalshi-data.md)). The fee bound is
the taker fee at the order's price for one contract, rounded up to $0.0001,
even for a maker bid; Kalshi charges no maker fee on a `quadratic` series.

Every market in scope gets a decision, sorted by ticker. An intent's reason is
`longshot_faded_maker` or `longshot_faded_taker`. Abstentions, in the order
they are checked:

| Reason | When |
| --- | --- |
| `market_settled`, `position_held`, `intent_resting` | The sleeve has already settled, holds or quotes the market. |
| `market_source_invalid`, `market_not_open`, `stale_market` | The market's retained source fails its hash, it is not open, or it is older than the market limit. |
| `category_out_of_scope` | The series lists no category in scope. |
| `settled_by_judgement` | The series names no settlement source, or a source or the market's resolution URL is not an `https` address outside kalshi.com. |
| `market_closed`, `outside_close_window` | The market has closed, or closes later than the window. |
| `fee_evidence_unavailable` | No event in the snapshot, or its fee schedule is missing or unsupported. |
| `fresh_book_unavailable`, `book_invalid`, `one_sided_book` | No book within the book limit, an unreadable book, or no bid on one side. |
| `no_longshot` | Neither side's ask is at or below the threshold. |
| `no_maker_price` | A maker bid would cross the favourite's ask. |
| `margin_after_fees` | The favourite's price and fee bound leave less than the margin. |
| `event_market_cap` | The event already has `max_markets_per_event` markets held, quoted or bought this run. |
| `exposure_cap`, `insufficient_cash` | The market, event or sleeve cap, counted as pending reserves plus $1 per contract held, or the sleeve's free cash, leaves room for no contract. |

Each intent counts against the caps and cash of the markets after it. Intent
identifiers derive from the recipe identity, market, book and clock.
