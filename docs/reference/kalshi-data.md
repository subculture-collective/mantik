# Kalshi public weather-market data

`mantik kalshi-collect` reads one page of open markets for an explicit weather
series, its settlement sources and each returned market's current order book.
It sends no credentials and exposes no order endpoint. Supported public paths
are `/series/{ticker}`, `/markets?status=open&series_ticker=...` and
`/markets/{ticker}/orderbook` on the fixed public origin.

The command requires `--series-ticker`, `--journal` (an absolute private
mode-0700 directory) and an isolated Mantik `--database-url`. It returns a
cursor when more market pages exist; supply it with `--cursor` for the next
page. The command is finite and opt-in; for collection on a schedule, use
[the collection worker](#the-collection-worker).

The client fsyncs bounded original HTTP responses, including malformed, error
and partial bodies, to the private journal before parsing. Captures retain
path, HTTP status, observation time, partial flag, raw bytes and SHA-256.
Capture failure stops collection. Responses and requests are bounded by 1 MiB
and a ten-second timeout; there are no hidden request retries.

Markets retain their series and event identity, close and expiration times,
status, title, resolution rules and settlement-source name/URL. The complete
original series and market responses retain all declared sources. The public
API returns `event_ticker` on markets; `series_ticker` is the explicit collection
scope. Current books use `orderbook_fp` decimal price/quantity strings. Those
bytes stay exact; no float conversion, ask inference or fill simulation occurs.

Schema 118 stores append-only market revisions and book observations with
identity `(ticker, observed_at)` or `(market_ticker, observed_at)`. Identical
identity/content retries are no-ops, and changed content at an existing
identity conflicts. Separate observations of an unchanged book keep their
separate timestamps. Hashes are checked against the originals. Each storage
batch is atomic; a command retains its successful market page and earlier
book writes if a later book request fails. PostgreSQL writers serialize
before checking identities. Updates, deletes and truncation are refused.

`KalshiMarketsAsOf` returns each market's latest visible revision;
`KalshiBooksAsOf` returns its ordered visible snapshots. Historical queries
cannot see later observations, including when records arrive out of order.
These are observation times, not a claim that the venue published the data at
that instant. No historical book coverage before collection is invented.

The two new tables must travel together in backups. Migration is additive;
an older binary refuses schema 118. Rollback needs a compatible binary or an
isolated restored database, rather than deleting collected observations.

Direct public reads on 2026-11-15 confirmed weather series `KXHIGHCHI` and
`KXHIGHNY`, their declared settlement sources, market fields and the
fixed-point book response. A connected CLI collection stored 12 Chicago
weather markets and 12 book observations in a new disposable PostgreSQL
container, then read back both counts. The disposable storage contract
(including concurrent retries and immutable-table guards) passed with race
detection. The container was removed afterwards; public raw captures and the
receipt remain outside Git at `/tmp/mantik-wave1-kalshi-evidence/`.
Full collection and storage contracts are checked
with loopback fakes and disposable PostgreSQL.
[Weather probability and calibration](kalshi-weather.md) is a separate opt-in
research path, and so are [jobless-claims forecasts](kalshi-claims.md).
Trading authority and a separate notional fill simulator remain
later work.

## The collection worker

`mantik serve --kalshi-collect --kalshi-journal=<dir>` collects every series
in scope without anyone running commands (#402). The journal is a dedicated
absolute private directory (mode 0700). `--kalshi-series` lists the series,
comma-separated (default `KXHIGHCHI,KXHIGHNY`), and `--kalshi-collect-interval`
sets how often it runs (default `15m`, at least `1m`). The worker sends no
credentials and has no trading authority.

Each run reads, for each series in order:

1. The series, for its settlement sources.
2. Every page of its open markets, up to 20 pages, and stores each page's
   markets.
3. For each event named on a page and not yet read in this run, the event
   (`/events/{ticker}`), stored as an event observation with its fee
   overrides and `mutually_exclusive` flag. An event of another series stops
   the series.
4. Each market's current book.
5. Each market's new trade prints (#408), after the last page. See
   [trade prints](#trade-prints).

Then, once per run, it asks for [official results](#official-results).

Every response is fsynced to the journal before it is parsed. A run sends
each request once; nothing is retried inside a run, and the next try is the
next interval. Requests are spaced at least 250 ms apart, about four a
second, well inside the public budget measured in the spike below.

- A provider or storage error stops that series and is logged; the run goes
  on to the next series. What the series stored before the error stays.
- A failed capture stops the whole run, because nothing read after it could
  be kept.
- Every request Kalshi answers with HTTP 429 is retried after 1, 2, 4 and
  8 s, and each refused response is kept in the journal. The collection,
  weather and claims workers share the IP's budget and are each paced at
  one request every 250 ms, so a request can still meet another worker's
  burst. A request still refused after the fourth retry stops the run, and
  the worker waits two intervals before the next one.
- A run that takes longer than one interval is stopped.

With the two weather series a run makes about 55 requests: 2 series reads,
2 market pages, 4 event reads, 24 books and at least 24 trade pages, plus one or two for each market
still waiting for its result. At the
default interval that is about 2,300 book rows and 11,000 trade rows a day.

`mantik readiness --scope kalshi_collection`, `/v1/readiness/kalshi_collection`
and `/readyz?scope=kalshi_collection` report the `kalshi_collection`
capability:

| Status | Code | When |
| --- | --- | --- |
| `not_configured` | `kalshi_collection_not_configured` | The service runs without `--kalshi-collect` |
| `ready` | `kalshi_collection_running` | A run in which every series succeeded finished in the last two intervals |
| `degraded` | `kalshi_collection_not_started` | No run has succeeded yet, and the worker started less than two intervals ago |
| `degraded` | `kalshi_collection_stale` | No run has succeeded in the last two intervals |

The evidence references name each series in scope, as `kalshi_series:<ticker>`.
The worker uses schema 118 for markets and books, the event observations
table (0141), the trade prints table (0142) and the results tables (0143).

### Trade prints

For each market in scope the worker reads `GET /markets/trades?ticker=<market>&limit=1000`,
following `cursor` until the last page (at most 50 pages a market). A market
is in scope if it is on this run's open list, or if it has left that list
but has a stored print from the last six hours. The second rule makes the
runs after a market closes pick up the prints made between the last run and
the close.

A market with stored prints is read with `min_ts` one second before its
newest stored print, so a print in that second is not missed; the prints
read again are counted as unchanged. A market with none is read from its
first print. The live route serves every print of a market listed as open,
since Kalshi moves only prints older than the historical cutoff (2026-10-14
on 2026-12-13) to `/historical/trades`; the worker does not read that route.

All pages of one market are read before any is stored, and they are stored
in one write. If a page fails, nothing from that market is stored, and the
next run starts from the same print. Kalshi charges a trades request 50
rate-limit tokens (see the spike below), so the client waits two pace gaps
(500 ms) before each one.

Migration 0142 (schema 142) adds `mantik_kalshi_trades`, keyed by Kalshi's
`trade_id`, with the market and series, `created_time`, `yes_price_dollars`,
`no_price_dollars`, `count_fp` and `taker_side` as Kalshi sends them, the
print's own JSON object from the response, the SHA-256 of the whole response
(which the journal keeps) and the time it was read. Rows are append-only:
updates, deletes and truncation are refused. A print read again with the
same market, series, time, prices, count and taker side is counted as
unchanged and keeps its first original; a print at a stored trade ID with any
of those changed is refused, and nothing from its write is stored.

`KalshiTrades(ticker, from, to)` returns a market's prints made at or after
`from` and before `to`, ordered by time and trade ID, from the index on
`(market_ticker, created_at, trade_id)`. `LatestKalshiTrade` returns a
market's newest print, and `KalshiTradeMarkets(series, since)` lists the
markets of a series with a print since a time. Trade time is Kalshi's
`created_time`, not when Mantik read the print. Maker fills (#409) read the
prints made after an order was placed.

## Official results

Migration 0143 (schema 143) adds `mantik_kalshi_results` and
`mantik_kalshi_result_watches`. Each collection run asks Kalshi for the official result of every market
Mantik waits for (#404): a market that closed in the last 30 days, has no
stored result, and either has a weather forecast or is watched. A watch
(`mantik_kalshi_result_watches`) names a market, why Mantik waits for it
(`position`, `intent` or `forecast`) and its close time. Whatever holds a
position, places an intent or makes a forecast outside the weather tables
records a watch with `WatchKalshiResults`; a watch is append-only and an
identical one is a no-op. A run reads at most 100 markets, earliest close
first, so a backlog clears over several runs.

For each market the worker reads `GET /markets/{ticker}`. When that answers
404, the market settled before Kalshi's historical cutoff, and the worker
reads `GET /historical/markets/{ticker}` instead. Both responses go to the
journal before they are read, and the stored row names which route answered
(`markets` or `historical`).

A market that is not `finalized` yet is asked for again next run. A finalized
market is stored once, in `mantik_kalshi_results`, with its outcome, its
settlement time (`settlement_ts`), when it was observed, the route and the
whole response with its SHA-256:

| Outcome | When |
| --- | --- |
| `yes` or `no` | A binary market (or one that states no type) whose result is `yes` or `no`, settled at or after its close, with a settlement value of $1 for yes and $0 for no when the response states one |
| `unscored` | Any other finalized market: voided or canceled (an empty result), scalar, a settlement value of neither $1 nor $0, no settlement time, or a settlement before close. `reason` says which |

An unscored result settles nothing: `NotionalBook.SettleResult` returns
`ErrUnscoredResult` and leaves the positions as they were. The stored fields
are checked against the response when they are written. A later observation
with the same outcome and settlement time stores nothing; one that disagrees
is refused. Updates, deletes and truncation are refused on both tables.

`KalshiResultAsOf` returns a result only once it was observed and recorded
by the cutoff, so a replay cannot see a result early. The weather worker
still writes its own settlement table, which calibration reads; the two
tables are separate and a weather market may be in both.

The run's log line counts results by `scored`, `unscored`, `waiting` and
`failed`. A failed request is reported and the next market is still read; a
failed capture or HTTP 429 stops the run, as for series. Rollback needs a
binary that knows schema 143 or an isolated restored database; the two new
tables travel with the rest of the Kalshi tables in backups.

Provider contracts: [public market-data quick start](https://docs.kalshi.com/getting_started/quick_start_market_data)
and [market order book](https://docs.kalshi.com/api-reference/market/get-market-orderbook).

## Public API spike (2026-12-13, issue #399)

Every answer below comes from unauthenticated requests made on 2026-12-13 to
`https://api.elections.kalshi.com/trade-api/v2`, plus the public docs at
`docs.kalshi.com`. Raw responses stay outside Git. Requests were paced at
about two a second.

### 1. Trade prints per market

Yes, and they carry the taker side. `GET /markets/trades?ticker=<market>&limit=1000`
returns `trade_id`, `ticker`, `created_time`, `yes_price_dollars`,
`no_price_dollars`, `count_fp`, `taker_side` (`yes` or `no`), `taker_outcome_side`,
`taker_book_side` (`bid` or `ask`) and `is_block_trade`. Paging uses `cursor`;
`min_ts` and `max_ts` also work without a ticker. One page held up to 1,000
trades. A weather market had 46 trades over two days.

History is deep but split. `GET /historical/cutoff` says trades before
2026-10-14 leave `/markets/trades` and are served only by
`GET /historical/trades?ticker=...`. That route is public too. It returned
`HIGHCHI-21AUG19-T81` prints from 2021-08-18, the oldest market in the series.
For maker fills (#409): the taker side lets us ask whether a resting bid or
ask would have been hit at a price, but there is no queue position or order
ID, so queue priority must be assumed, not measured.

### 2. Settled markets, official result and pre-close price

Yes. `GET /markets?status=settled&series_ticker=KXHIGHCHI&limit=1000` returned
408 markets from 2026-10-07 to 2026-12-13. Each has `result` (`yes` or `no`),
`settlement_value_dollars`, `expiration_value` (the observed temperature, such
as `57.00`), `settlement_ts` and `last_price_dollars`. `last_price_dollars` is
the last trade, not a price before close, so take pre-close prices from trades
or candlesticks.

Older settled markets are on `GET /historical/markets?series_ticker=KXHIGHCHI`
with the same fields. It returned 9,727 Chicago markets from 2021-08-20 to
2026-10-13 (7,846 no, 1,881 yes), ten pages of 1,000. The oldest tickers have
no `KX` prefix (`HIGHCHI-21AUG19-T81`) yet match the series filter.

Candlesticks work without credentials:
`GET /series/KXHIGHCHI/markets/<ticker>/candlesticks?start_ts=&end_ts=&period_interval=60`
gave 27 hourly rows for a market that settled on 2026-12-13. Intervals are 1,
60 or 1440 minutes. Markets settled before the cutoff use
`GET /historical/markets/<ticker>/candlesticks`; it gave hourly rows for a
2021 market. Rows hold bid and ask open, high, low and close, volume and open
interest. Price fields are null in hours with no trade.

### 3. Mutual exclusivity and fees

`GET /events/KXHIGHCHI-26DEC14` returns `mutually_exclusive: true` and
`collateral_return_type: "MECNET"`. The docs say true means at most one market
in the event can resolve yes. A false value does not by itself mean there is
no netting; read `collateral_return_type` (`DIRECNET` is directional netting).
The event response has no fee fields in this case. The event schema has
`fee_type_override` and `fee_multiplier_override` fields for events that
override their series; they were absent here.

Fees sit on the series. `GET /series/KXHIGHCHI` returns `fee_type: "quadratic"`
and `fee_multiplier: 1`. `KXHIGHNY`, `KXBTCD` and `KXINXU` are the same. The
documented fee types are `quadratic`, `quadratic_with_maker_fees`,
`quadratic_with_combo_maker_fees` and `flat`. The numbers are in Kalshi's fee
schedule PDF, which `fee_type` points to, not in the API. A `quadratic` series
has no maker fee. A `quadratic_with_maker_fees` series does, and the API does
not state its rate. `GET /series/fee_changes?series_ticker=...&show_historical=true`
returned no scheduled changes for `KXHIGHCHI`. Authenticated fills carry
`maker_fees_dollars`; there is no public equivalent.

### 4. Netting of YES and NO

Yes, within a market. The docs describe a position as one signed number:
positive for YES, negative for NO, zero for none. A position transfer note
says opposite positions "net like a trade". Collateral-return netting across
the markets of one event is separate: it needs `collateral_return_type`
`MECNET` or `DIRECNET` on the event and netting enabled on the trading
account (`GET /portfolio/subaccounts/netting`, authenticated). The simulated
book should hold one signed position per market and not model cross-market
collateral return unless a later issue asks for it.

### 5. Unauthenticated rate limits

Kalshi publishes no number. `docs.kalshi.com/getting_started/rate_limits` says
only that unauthenticated public requests have separate limits, and to back
off on 429. The responses carry headers: `/markets/trades` and the candlestick
route showed `X-RateLimit-Limit: 600`, `X-RateLimit-Cost: 50` and
`X-RateLimit-Reset: 0.25`. The `/historical/trades` and `/search/tags_by_categories`
requests cost 10. Docs say public endpoints charge the IP's budget and that
cacheable responses carry no headers. From a short burst of 16 back-to-back
trade requests, none returned 429 and the bucket refilled within a second.
That is consistent with about 12 requests of cost 50 at once and about 200
tokens a second, but it is inferred, not documented. Keep collection to a few
requests a second and back off on 429.

### 6. Categories

Series carry `category` and `tags`. `GET /series?category=Climate%20and%20Weather`
returned 624 series and `category=Economics` 1,026 (one unfiltered pass
counted 936 for Economics, so a series can list more than one category in its
`categories` array). `GET /series` with no filter returned 17,890 series in
one response with no cursor, spread over 20 categories, including Financials
(1,701), Economics, Climate and Weather, Crypto (326) and Commodities (156).
`GET /search/tags_by_categories` lists the tags under each category (for
example Daily temperature under Climate and Weather). A scope such as
"weather, economics, financials" is three `category` queries. Category names
contain spaces and must be URL-encoded.

### 7. Rows a day for the weather series

A Chicago event has 6 markets and is open for about two days (opens 15:00 UTC
two days before the date, closes at local midnight). Two events overlap, so
`KXHIGHCHI` shows 12 open markets and `KXHIGHNY` also 12 (2026-12-13). Together
that is 24 open markets.

Assumption: one book row per open market per collection cycle. That gives
576 rows a day at hourly cycles and 2,304 a day at 15-minute cycles. Each row
is one `orderbook_fp` response.

Trades. Complete events: Chicago 2026-12-11 had 3,477 trades and 2026-12-12 had
2,808; New York had 7,082 and 8,601. One new event appears per city per day,
so a day adds about 3,000 Chicago and 8,000 New York trades, roughly 11,000
trade rows for the two series, which is about 11 pages of 1,000.

### Effect on other issues

- #408 and #409: public prints exist with taker side, so maker fills can be
  simulated from them. Queue position is not public.
- #404 and #416: official results and five years of settled markets are
  public, but anything settled before the cutoff (2026-10-14 now, moving
  forward) is read from `/historical/*`. Collectors must read both.
- #417: the event states `mutually_exclusive` and `collateral_return_type`.
- #412: use the price from trades or candlesticks, not `last_price_dollars`.

Sources: [rate limits](https://docs.kalshi.com/getting_started/rate_limits),
[historical data](https://docs.kalshi.com/getting_started/historical_data),
[OpenAPI spec](https://docs.kalshi.com/openapi.yaml).

## Forecast benchmarks

Weather and weekly claims forecasts use a fixed **15-minute** freshness
limit, inclusive. After computing the probability, the client allows two
seconds for a public order-book read, including pacing and retries. It
timestamps the completed response locally, journals the original bytes,
then sets the forecast clock (`AsOf`). These clocks measure observation,
not exchange update time. A slow read can still cross the forecast cutoff.

The client also allows one second to read previously collected books for
the same ticker through `AsOf`. It takes the newest valid two-sided book
from the available responses, breaking clock ties by greatest SHA-256.
It ignores future, malformed, crossed, locked and empty books. Each side
needs at least one whole contract. The YES ask is one dollar minus the
best NO bid. Prices and midpoint are in millionths of a dollar, and
`AgeMicros` measures the time from `ObservedAt` to `AsOf`.

Only `fresh` pairs qualify for comparison. An older pair is `stale`.
Without a pair, the newest usable single side is `one_sided` with zero
for the absent price and midpoint. With no usable observation the status
is `missing`. A timeout or unavailable source can reduce coverage. The
forecast still proceeds unless its own deadline, required inputs, raw
journal or durable admission fails. A midpoint gives no fill guarantee.

Schema 150 stores `benchmark` with each prediction, outside its hashed
payload. The source hash identifies the journal response or retained
collector book. Forecast reads never enter the paper execution stream.
An exact retry returns the first stored benchmark. Older rows keep SQL
NULL and later quotes never fill gaps. Older binaries that reject schema
150 require a compatible build or a restored pre-upgrade database.
