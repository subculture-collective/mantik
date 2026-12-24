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

The recipe declares these conditions and its identity includes them. The
[cycle](kalshi-book.md#the-cycle) enforces them in each sleeve that runs the
recipe, together with the paper book's own cap and loss brake.
`DefaultRecipeRegistry` holds the recipes the cycle can run, by identity and
by label.

## Evaluation

The only accepted policy is `prospective-kalshi-event-v1`, the owner's
decision of 2026-12-13: at least 60 settled events with a fill, a 126-session
window, drawdown within 30%, and `K` shared with stock trials. In the
assessment, Brier scores against the market's implied probability are
diagnostics. Before that, a recipe that quotes from a forecast may trade only
while the forecast has
[beaten the market's price](kalshi-paper-check.md#beating-the-market). A recipe may be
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
before close. The [history check](kalshi-history-check.md) likewise rebuilds
pre-close prices from candlesticks. The fee bound is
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

## `kalshi-weather-two-sided-v1`

The two-sided weather maker, in `internal/kalshi/two_sided.go`
([#415](https://github.com/subculture-collective/mantik/issues/415)). It
rests post-only bids on both YES and NO of a weather market around the
calibrated forecast, to earn the spread when both fill. It has no history
check: candlesticks cannot show whether a resting bid would have filled, so
trial admission takes it on its declaration, as it does the weather maker.

Parameters (`TwoSidedParameters`, all part of the identity):

| Field | Default | Meaning |
| --- | --- | --- |
| `model_version` | `daily-high-normal-v1` | The forecast model whose newest open forecast is quoted. |
| `minimum_bucket_settled` | 20 | Settled outcomes the forecast's calibration bucket needs, the maker policy's rule. Fewer than 20 is refused. |
| `minimum_probability` | 0.1 | No quote when the calibrated probability is below this or above 1 less it. |
| `half_spread_micros` | 30000 (3 cents) | Taken from each side's fair value. |
| `skew_micros_per_contract` | 2000 (0.2 cents) | How far each contract of net position moves the fair value. |
| `max_contracts` | 10 | Contracts per bid. |
| `max_inventory_contracts` | 20 | The most net contracts the sleeve may hold in one market, counting a bid as filled. |
| `maximum_age_ns` | 15 minutes | Oldest forecast, market and book used; at most the declared stale-data limits. |
| `lifetime_ns` | 5 minutes | Bid lifetime, cut to the market's close. |

`DefaultTwoSidedRecipe` uses these defaults over `KXHIGHCHI` and `KXHIGHNY`,
$40 per market (20 contracts held and a full bid on each side), $50 per event
and per sleeve (5% of a $1,000 trial sleeve), 15-minute market, book and
forecast limits, a $25 daily loss brake and `prospective-kalshi-event-v1`.
`DefaultRecipeRegistry` holds it, so the cycle runs it and Kalshi trial
admission considers it.

Quoting rule, for each market in scope with an open forecast of the model:

1. Calibrate the forecast as the [maker policy](kalshi-maker.md) does: the
   observed frequency of its tenth-wide bucket, smoothed as (YES + 1) /
   (settled + 2), from at least `minimum_bucket_settled` outcomes. The same
   checks of the forecast, market, fee terms and book apply, with the same
   abstention reasons (`calibration_unavailable`,
   `fresh_depth_unavailable` and so on).
2. Net position = YES held less NO held in the market. Skewed fair value =
   calibrated probability × $1 less net × `skew_micros_per_contract`.
3. YES target = skewed fair value less the half-spread; NO target = $1 less
   the skewed fair value, less the half-spread. Neither target may exceed
   that side's unskewed fair value, so the skew can make the bid that
   reduces inventory less cautious but never pay more than the forecast says
   the side is worth.
4. Each bid is the highest whole cent whose price plus the taker-fee bound
   for one contract (rounded up to $0.0001, as the other recipes bound it)
   is at or below its target, and below the side's best ask ($1 less the
   opposite side's best bid), so it never crosses the book.
5. YES bids `min(max_contracts, max_inventory_contracts − net)` and NO bids
   `min(max_contracts, max_inventory_contracts + net)`. A side with no room
   stops (`inventory_cap`); the other side still bids.
6. Sizes are trimmed to the declared market, event and sleeve caps (counting
   $1 a contract on each side, as the cycle does) and then to free cash,
   taking contracts first from the side that adds to inventory, or the
   larger bid when flat.

A market the sleeve has settled is skipped (`market_settled`); a side that
already has a resting bid is left alone (`intent_resting`), and a market
with both sides resting is skipped (`quotes_resting`). A decision's reason
names both sides, such as `yes:quoted;no:quoted` or
`yes:inventory_cap;no:quoted`; other side reasons are `no_price_after_fees`,
`exposure_cap` and `insufficient_cash`. Both bids are one decision, so the
cycle places them together or refuses both on a cap. Each bid carries maker
provenance: the forecast, calibration hash and samples, the side's
calibrated probability, and the market, event and book hashes. Intent
identifiers derive from the recipe identity, market, side, forecast and
clock.

Fills come from the cycle's [maker fill pass](kalshi-simulation.md). When
both sides fill, the pairs net at $1 each, so the sleeve keeps $1 less the two
prices and any maker fees per pair. When one side fills, the next cycle's
bids lean against the new position. The cycle counts both bids at $1 a
contract against its caps, though a filled YES and NO pair pays $1 whatever
the result; that overstates the risk, which keeps the caps conservative.

## `kalshi-bucket-arb-v1`

Bucket arbitrage (#417). In an event where at most one market can resolve YES,
the whole set of legs can sometimes be bought for less than it is sure to pay:

- every YES for less than $1, which pays $1 when exactly one market wins;
- every NO for less than n − 1 dollars, which pays at least n − 1 dollars
  because at most one leg can lose.

Kalshi's `mutually_exclusive` flag says only that at most one market resolves
YES. The YES set relies on the event's markets also covering every outcome,
as bucket events such as the daily highs do with open-ended end buckets; if no
market wins, the YES set pays nothing. The NO set needs only the flag.

Its parameters are `margin_micros`, the profit each set must keep after the
taker-fee bound, and `lifetime_ns`, how long the leg intents stay valid.
`DefaultBucketArbRecipe` uses a 2-cent margin, one-minute intents, the
`KXHIGHCHI` and `KXHIGHNY` series, $50 per market and $200 per event and
sleeve, 15-minute market and one-minute book limits, no forecasts, a $25 daily
loss brake and `prospective-kalshi-event-v1`.

From one snapshot, for each event in scope:

1. The newest observation of the event must be marked mutually exclusive and
   list its markets (`markets` in the retained event response). Every listed
   market must be in the snapshot, open, not settled by the paper book, fresh,
   with valid fee evidence and a fresh book. Otherwise the event is skipped
   with `not_mutually_exclusive`, `event_markets_unknown`,
   `market_unavailable`, `fee_evidence_unavailable` or `book_unavailable`.
2. For each side it walks every leg's book depth (buying YES takes NO bids at
   $1 minus their price, and conversely) and prices each level with the
   simulator's taker fee, rounded the same way, so the cost is what
   `NotionalBook.Execute` would charge against an unchanged book.
3. A side whose single set costs less than its payout is an opportunity. Its
   size is the most sets, up to 10,000, that keep a positive edge.
4. The recipe buys the largest number of sets whose total cost with fees is
   below the payout by `margin_micros` per set, within the declared caps
   (counting $1 per contract) and the sleeve's free cash. It buys every leg in
   the same size or none; a leg without depth means no set. If both sides
   qualify it takes the one with the larger edge. A leg with a resting intent
   blocks the event.

The decision names the event: `bucket_arbitrage_yes` or `bucket_arbitrage_no`
with one taker intent per leg, limited at the worst price walked, or an
abstention such as `no_mispricing`. Intents fill later against the next book,
so a leg can still fill short; the cycle (#406) handles that.

### Opportunity log

`BucketArbRecipe.Scan` returns the decisions and every opportunity seen.
`BucketOpportunity.StorageRecord` turns one into a row of the append-only
table `mantik_kalshi_opportunities` (migration 0146), written with
`RecordKalshiOpportunities`. Each row has the event, side, number of markets,
snapshot time, size (`sets`) with its cost, fees, payout and edge, the
declared margin per set, `taken_sets`, the legs, and a reason: `taken`,
`below_margin`, `no_capacity`, `no_cash`, `intent_resting` or
`other_side_taken`. A repeated run of the same snapshot logs nothing new.

`GET /v1/kalshi/opportunities` lists the log, newest first; `limit` takes 1 to
1000 and defaults to 100. Nothing writes to it until the cycle runs recipes.
