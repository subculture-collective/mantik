# Separate Kalshi notional simulation

`internal/kalshi.NewNotionalBook` creates an offline book in integer
microdollars. `Execute` reads stored market/book observations through
`SimulationStore`, together with an explicit captured `EventObservation`.
It has no credentials, venue order method or equity-book mutation path.
`Report` has kind `kalshi_notional`, always `IncludedInSPY=false`, cash,
inventory, fill fees and official settlement payouts. It is not an
`engine.Result` and supplies no portfolio/SPY return. Unresolved inventory is
reported as inventory, not marked at an invented fair value.

## Fill policy

Version `kalshi-notional-depth-fees-v4` keeps the v3 taker rules below
unchanged and adds [maker fills from trade prints](#maker-fills-from-trade-prints).
Books recorded under v3 replay unchanged.

The taker rules support whole-contract limit buys and
sales of owned contracts. The execution cutoff must be after the decision,
and its selected recorded book must also be strictly later than the decision.
Future/mismatched market and book reads are refused. Market and event-fee
evidence must also be known by the selected book's simulated fill time, not
merely by a later replay cutoff. The market must be known,
open, and before its close; normalized fields and book levels must agree with
their retained raw source. Missing/unexecutable depth produces no fill.

The API returns YES and NO bids. A YES buy consumes the complementary NO bid
at `1 − no_bid`; a NO buy consumes the complementary YES bid. A sale consumes
the held outcome's own bid. Matching proceeds through executable levels in
price order and cannot exceed displayed depth or owned inventory. Displayed
fixed-point quantities may be fractional; their fractional remainder is
unavailable to whole-contract orders. It is conservatively floored.

Consumption is shared by resting outcome side and price across orders and
snapshots. Re-reading an unchanged snapshot never replenishes liquidity. Even
a newer snapshot is reduced by already simulated consumption at that level;
this deliberately conservative replay cannot infer canceled/replenished orders
or queue priority. Snapshots never fill a resting quote; only trade prints do
(below).

Order IDs are idempotent for the same complete request and cutoff; conflicting
reuse fails. An insufficient-cash or invalid execution changes nothing. All
operations must be replayed in nondecreasing cutoff order, on one sequential
book instance. Fill times must also be no earlier than the latest applied fill
or settlement cash event; a later cutoff cannot use new proceeds to fund an
older book. An empty execution does not advance this financial-event clock. Copies returned by execution/report cannot mutate its state.
Initial notional capital is bounded at $1 million and one order at one million
contracts. No production account, database or capital flow is shared.

## Fee evidence and rounding

Kalshi's July 7, 2026 schedule uses quadratic taker fees
`M × 0.07 × contracts × price × (1 − price)`. M is not assumed to be 1.
The series raw response must contain a known quadratic `fee_type`, numeric
`fee_multiplier` and matching series ticker. A separate event observation must
identify the matching event and series and be known by the execution cutoff;
its non-null type/multiplier overrides take precedence. Unknown/flat fee models
and missing metadata fail. Old market/book records remain inspectable but
cannot be economically simulated without this event evidence.

`Client.FetchSimulationEvent` captures the public `/events/{ticker}` response
in the existing private acquisition journal before returning its bytes, hash
and observation clock. Simulation consumes that retained observation; it does
not fetch data itself. `EventObservation.StorageRecord` turns it into a
`storage.KalshiEvent`, which `RecordKalshiEvents` keeps append-only in
`mantik_kalshi_events` (migration 0141), keyed by event ticker and observation
time. Each row holds the raw bytes and SHA-256 plus the series ticker, the
event's fee type and fee multiplier overrides (empty when the event sets none)
and the mutually exclusive flag, which must match the bytes. An identical retry
is a no-op, changed content at a stored identity is refused with its whole
batch, and updates, deletes and truncation are refused by triggers.
`KalshiEventAsOf(ctx, eventTicker, at)` returns the newest observation made at
or before `at`, so later observations are invisible to earlier reads. No
background worker fills the table yet.

The model fee rounds upward to microdollars, then the balance change aligns
downward to a centicent ($0.0001), following the direct-member precision. Each
displayed price level rounds independently. Order-level accumulated rounding
rebates are not credited, so this is a conservative fee estimate. It is not a
claim to reproduce FCM/retail cent precision, maker rebates or actual account
fees. Fill receipts retain both series and event source hashes.

Sources: [official fee schedule](https://kalshi.com/docs/kalshi-fee-schedule.pdf),
[fee rounding](https://docs.kalshi.com/getting_started/fee_rounding),
[orderbook response semantics](https://docs.kalshi.com/getting_started/orderbook_responses),
and [event metadata](https://docs.kalshi.com/api-reference/events/get-event).

## Maker fills from trade prints

Model `kalshi-notional-maker-prints-v4` (`FillMakersFromPrints`) fills a
resting post-only buy from the [public trade prints](kalshi-data.md#trade-prints)
made after it was placed and before its expiry. A post-only sell never fills.

Which prints count. Kalshi's book holds only bids. A taker who buys NO (or
sells YES) at n is matched with a resting YES bid at 1 − n, and the print
reads `taker_side` `no` with `yes_price_dollars` the YES bid's price. So a
resting YES buy is hit only by prints whose taker side is `no`, priced by
`yes_price_dollars`; a resting NO buy only by prints whose taker side is
`yes`, priced by `no_price_dollars`. This reads `taker_side` as the outcome
the taker bought, which is how the spike recorded it; Mantik does not store
`taker_book_side`.

The rule, for a buy at limit P, oldest print first:

- A print at a better price than P (a higher bid) did not reach the order.
- A print at P first uses up the quantity displayed at P on the order's own
  side of the book the order was decided from (its `BookSHA256`). What
  trades at P after that fills the order, floored to whole contracts.
  Cancellations ahead of the order are ignored, so the queue ahead only
  shrinks by trading.
- A print at a worse price than P means the level cleared, so the order's
  remaining contracts fill.
- Prints made at or before placement, at or after expiry, or after the cycle
  clock do not count.

The sleeve's other quotes at the same price are not counted ahead of an
order; recipes keep at most one resting intent per market and side.
`kalshi-weather-two-sided-v1` bids YES and NO in one market, but a YES bid
and a NO bid wait in different queues, so neither is ahead of the other.

Every maker fill is at P and names the prints that supplied its contracts
(trade ID, time, price, count, taker side, whether it was a through-print
and the SHA-256 of the response page), the quantity it waited behind, the
fee terms and this limit, reported with every fill:

> Simulated from public trade prints. A simulated order cannot change what
> other traders did, and Kalshi publishes no queue position: the order is
> assumed to wait behind the quantity displayed at its price when it was
> placed, and cancellations ahead of it are ignored.

Maker fees. The fee type and multiplier come from the series and the event
observation in force at the last print that filled the order, with the
event's overrides taking precedence. A `quadratic` series charges makers
nothing, whatever its multiplier. `quadratic_with_maker_fees` and
`quadratic_with_combo_maker_fees` charge the fee schedule's maker rate,
`M × 0.0175 × contracts × price × (1 − price)`; the combo type is charged
the same way, which is conservative for a single market. Rounding is the
taker rule: up to a microdollar, then the balance change aligns downward to
$0.0001.

Netting. Positions net per market, as Kalshi holds them: a maker fill that
buys the side opposite a held position closes pairs at $1 each, and the
report counts that cash as `NettedMicros`. A sleeve's realized result for a
settled market includes it. Taker fills do not net.

Cash. A fill pays the price and fee and releases the filled share of the
intent's reserve; the rest stays reserved (rounded up) until the intent
fills, expires, is cancelled or its market settles.

## Settlement and checks

`Settle(ctx, reader, ticker, cutoff)` selects the retained official binary
outcome through `KalshiWeatherSettlements`, the existing weather collection
store boundary. It rejects a future, duplicate or inconsistent reader result,
requires the raw finalized payload and SHA to match its ticker/outcome/time,
and pays $1 for winning YES or NO contracts and $0 for losing contracts.
It clears both sides exactly once. Forecast probabilities cannot settle a
position. Nonbinary/scalar settlement products are unsupported.

`SettleResult(ctx, reader, ticker, cutoff)` settles the same way from the
general table of [official results](kalshi-data.md#official-results), which
holds any market Mantik holds, quotes or forecast, not only weather markets.
It reads `KalshiResultAsOf`, so a result recorded after the cutoff is not
visible. An unscored result (voided, canceled, scalar or any settlement value
other than $1 or $0) settles nothing and returns `ErrUnscoredResult`.

`go test ./internal/kalshi` covers depth/limit matching, fractional-depth floors,
shared complementary liquidity, repeated snapshots, order replay, cash and
inventory bounds, source/fee evidence, event overrides, future-data refusal,
official YES/NO settlement and the separate report type. Maker fill tests
cover the queue ahead, through-prints, prints before placement or on the
wrong taker side, partial and fractional fills, repeated cycles, maker fees,
netting, the cycle wiring and replay. New HTTP fakes use
the required `loopbacktest.GoClientOnly` wrapper. These tests establish
simulation mechanics, not actual fills or strategy profitability.

[Calibrated maker-first decisions](kalshi-maker.md) add separately pending
post-only quotes and cash reservations. Depth execution remains taker-only;
resting quotes fill only from trade prints, never from snapshots.

The [Kalshi paper book](kalshi-book.md) keeps notional books in PostgreSQL as
labelled sleeves of one paper balance, replayed from an append-only command
log, with `mantik kalshi-book` to create, show, pause and resume a book.
