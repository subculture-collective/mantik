# Daily engine

`internal/engine` runs one [strategy](strategy-interface.md) through trading
days. `engine.Run(ctx, config)` returns every session's book, every fill and
the decision left unfilled at the end. The same code is meant to drive paper
trading later.

Use [`engine.RunTrial`](strategy-trials.md) for research attempts that must
count toward the statistical gates. It retains a start before execution,
daily returns as the engine runs, and the final outcome, including failures.
`Run` remains the low-level simulator without registry writes.

## A run

| Field | Meaning |
| --- | --- |
| `Strategy` | The strategy to run. |
| `Source` | Adjusted bars as of a clock, such as [`marketdata.Read`](adjusted-bars.md) with each asset's corporate actions. |
| `Assets` | The assets the strategy trades. |
| `Start`, `End` | Sessions whose decision time falls in this range run. Earlier bars still count toward warm-up. |
| `InitialCash` | Starting cash, as a plain decimal. |
| `Cost` | The cost model. |
| `Deposits` | Optional deposit schedule. The book opens at `Start`. |
| `Account` | `cash` (the default) or `margin`; see [account rules](account-rules.md). |
| `Unlevered` | Long-only gross at most one (1.0 is allowed), with buys clipped to settled cash including costs, identically for cash and margin. |
| `SettlementDate` | Optional calendar override returning the later UTC settlement date for a trade date. |

The engine reads each asset as of `End` to lay out sessions, raw prices and
corporate actions. A session is a bar date. Its decision time is fixed at
16:30 New York on that date, half an hour after the regular close and past the
SIP feed's 15-minute embargo, so a later correction to a bar never moves a
decision. A bar that becomes available after 16:30 is not in that session's
view. The strategy itself only ever sees a view built as of its decision time,
and every fill happens after the decision it carries out.

## Each session

1. **Corporate actions** that went ex since the previous session apply to the
   holdings in ex-date order, dividends before splits on a shared date. A
   dividend is earned on the shares held before its ex-date, including any
   earlier split between the two sessions.
2. **Dividends** become receivable assets (or short liabilities) when earned.
   Those whose pay date has arrived move to cash; unpaid amounts remain
   unavailable for orders.
3. **Settlement and deposits.** Sale proceeds due by this session settle.
   Deposits scheduled at or before this session's open are added as settled cash.
4. **Fills.** The previous session's decision fills at this session's raw
   open. Each asset's target shares are its weight times the equity at the
   open, divided by the open. An asset without a bar this session keeps its
   order for the next one. No fill ever uses a price from the session that
   made the decision. Reductions of existing positions run first, then other
   orders, with assets sorted within each group. Every fill must pass the
   account rules, including its fees and slippage. A refusal consumes the
   target and records its date, decision date, asset, shares and reason code in
   `Result.Refusals`; the strategy must decide again to retry. By default, orders are accepted or refused in full; a 100% cash target must
   leave room for costs. With `Unlevered`, buys are clipped to settled-cash
   affordability including costs, without borrowing on a margin account.
   When unsettled sale proceeds, rather than costs or the whole balance, cut a
   buy short, the engine records an `unsettled_funds` refusal for the unfilled
   shares and keeps the target pending. It fills on a later session once the
   cash settles, even if the strategy holds its positions in between; a new
   decision replaces it. A buy cut short only by its costs is dropped as
   before.
5. **Mark.** Equity is cash plus shares at the close, or at the last close for
   an asset without a bar, plus earned unpaid dividends (negative for shorts). The daily return is time-weighted (see below).
6. **Decision.** Once every asset has at least `Warmup` bars (at least one),
   the strategy decides. A decision is the complete target set: held assets
   it leaves out are sold.

Fills happen at 09:30 New York on their session, which is the time the
strategy sees them in its book. A target decided on session D therefore first
earns the next session's open-to-open return; see
[which returns a position earns](strategy-specs.md#which-returns-a-position-earns).

## Deposits

`DepositSchedule{Amount, EveryWeeks}` adds `Amount` of cash every
`EveryWeeks` weeks on Fridays at 06:00 America/Chicago, by wall-clock time, so
the UTC time moves with daylight saving. The first deposit is the first Friday
06:00 at or after the book opens. `DefaultDeposits` is $500 every other
Friday. `DepositSchedule.Due(opened, through)` lists the deposits in a range.

Each deposit's ID is its scheduled date, such as `deposit-2026-01-09`. The
engine applies each one exactly once, as settled cash before the open of the
first session at or after its scheduled time. A deposit that falls on a
holiday or in a gap between bars arrives before the next session's open. Its
`EffectiveAt` stays the scheduled time and `AppliedOn` names the session.
Replaying a run applies the same deposits on the same sessions. A deposit
scheduled after the last session's open is not applied.

## Returns

A session's return is time-weighted and split at the open, where deposits
arrive. The book is valued at the open before the deposits, using each held
asset's open, or its last close if it has no bar. The return from the previous
close to that value is chained with the return from that value plus the
deposits to the close. `TWR` chains the daily returns from the first session. A deposit
therefore never counts as profit: on a day when prices do not move, the
return is zero with or without one, and an overnight gap is not diluted by
the deposit. Earned unpaid dividends enter both open/close valuation, so a
flow between ex-date and payment cannot distort TWR. They remain unspendable
until payment.

## Cash interest

When a run is given a dated cash-rate series (`Config.CashRates`), positive
settled cash earns it before each session's open: the rate known at the
previous session's 16:30 decision time, converted from the bill rate's discount basis
to a money-market yield, simple ACT/360 over the calendar days
since that session. Short-sale proceeds stay collateral, as in the
[account rules](account-rules.md): the market value of any shorts is taken off
the settled cash first. The day records `cash_interest`; the result and trial
settings record `cash_rate`. Margin debits are not charged. A run without a
series earns nothing. A flat book's daily return then equals the gate's cash
reference, up to rounding at 12 decimal places. See [Dated cash rates](cash-rates.md).

## Versions

Results and registered settings bind engine version
`daily-equity-receivables-v8`. v8 debits declared financing interest on
debit settled balances (ACT/365 over the gap) and enforces a declared gross
leverage ceiling at fills with `gross_leverage_exceeded` refusals (#257);
a declared ceiling also widens the decision bound to the 4× margin outer
limit. v7 debits declared per-asset borrow rates on
short positions before each session's open (ACT/365 over the gap, at the
previous close) and, in terms mode (non-nil `BorrowRates`), refuses
short-increasing fills in assets without terms with
`borrow_terms_unavailable` (#256); each `Day` reports its `borrow_fees`.
v8 was corrected in place for #267: cash interest leaves out short proceeds,
and financing stops on the day sale proceeds settle. Neither can change a cash
or unlevered long-only run, and a new version would have stopped their declared
gates from running.
A run without borrow rates accrues and refuses exactly as
v6. v6 pays the T-bill rate as the bill's
money-market yield, y = 360·d/(360 − 91·d), instead of its discount rate d
(#158), so the same rates credit slightly more interest; a run without rates
computes the same numbers as v4 and v5. v5 added cash interest (#157). v4 keeps an unlevered buy clipped by
unsettled cash pending and records the clip as a refusal (#161). A strategy
that re-targets every session fills as under v3; one that holds between
scheduled re-targets now completes the clipped buy. v3 had the same accounting
rules as v2 and marked results from after 2026-12-03, when walk-forward gate
runs began passing declared splits and dividends to the book (#152). Gate
records bound to v2 through v5 keep their decisions; their declarations can no
longer be run.

## Costs

`CostModel` has a `Version`, `FeeBps` and `SlippageBps`. A fill's price is the
open moved against the trade by `SlippageBps`; its fee is `FeeBps` of the
fill's notional. Every result records the cost model that produced it.
`DefaultCost` is `next-open-bps-v1`: no commission, as on Alpaca, and five
basis points of slippage each way.

## Results

The engine keeps shares, split-adjusted prices and the chained return at
a fixed 18 decimal places, rounded half away from zero after every step except
order quantities, which truncate toward zero to avoid a rounding overdraft.
Cash arithmetic is exact; fill fees round to 18 places. Exact
fractions would grow without bound over a long run. Results are rendered to
12 decimal places. Assets and dates are processed in sorted order. The same
inputs therefore give byte-identical JSON. An 11-year daily run of one asset
with rebalancing every session takes about 45 seconds.

`Result.Diagnostics` restates the run without changing it: the session count,
worst daily return and its date, turnover (traded notional divided by mean
closing equity), mean gross exposure at the close, closes with no position,
unlevered buys reduced or skipped for lack of settled cash, and cost paid.
`RunTrial` retains them with a completed outcome.

Each day includes the effective account type, settled and unsettled cash,
total overnight buying power, maintenance requirement, margin excess and
maintenance shortfall. Buying power is total permitted exposure, not unused
order capacity. Market losses are reported without forcing liquidation.

## Limits

- One strategy per run, with no sleeves. The capital distributor (#73) comes
  later. Strategy weights still sum to at most 100% gross; the account module
  separately supports the 2x overnight and intraday limits.
- Ordinary equities only for margin calculations. Instrument-specific house
  requirements, non-marginable securities, borrow availability and costs,
  financing interest, and option collateral need their own policy before use.
- Fractional shares, with no minimum order size.
- Fills use the latest stored revision of each bar and the corporate actions
  known at `End`.
- Each decision rebuilds the view from the source, so run time grows with the
  square of the number of sessions.

See the [SPY engine accounting check](spy-engine-check.md) for the retained
real-price cash/margin comparison and independent reference.

Unpaid short-dividend liabilities reduce account-rule equity and margin
capacity during admission; positive receivables never grant buying power
before payment.
