# Managed capital

`portfolio.EvaluateCapital` chooses the reported equity of one managed paper
portfolio. It returns no buying-power or order authority. Callers still apply
the existing immutable `portfolio.Budget`, shared-account cash checks, venue
limits, settlement constraints, and broker preflight before funding an entry.

## Modes

| Mode | Managed equity |
| --- | --- |
| `broker` | Fresh point-in-time broker equity. |
| `capped` | The lesser of fresh broker equity and a declared cap. |
| `simulated` | Declared starting capital plus realized net results from the bound books. |

Simulation ignores deposits, withdrawals, marks, broker equity and
activity outside the bound books. It therefore compounds only the
retained result stream belonging to the portfolio. A loss can reduce capital
to zero, which refuses further entries. It cannot create debt or borrow from a
parent account.

Every calculation carries the original evidence source and observation time.
Broker-based modes reject stale or future evidence. Simulation rejects missing,
duplicate, unreviewed, late, or overflowing results. Results are sorted by
close time and stable ID before replay, including when two close at the same
time. `Source` is a nonempty immutable source label, and `AccountID` and each
result ID use Mantik's ordinary paper-account identifier grammar. The function
makes no network requests and is deterministic for a frozen evidence set.

This is managed-account accounting. It does not claim qualification or
profitability and it does not expand a standing-paper policy by itself.

## Screened paper schedules

The optional `Managed` field belongs alongside `Sizing` on the runtime schedule.
An automatic policy must pin the identical value under `Schedule.Managed`.
Omitting the field keeps earlier schedules unchanged. This example starts
with $1,000 in simulated equity and sets a maximum of $5 per entry at that
equity. Amounts are USD millionths and rates are basis points.

```json
{
  "Capital": {"Mode": "simulated", "StartingMicros": 1000000000},
  "Framework": "cash",
  "Risk": {
    "ReserveBPS": 2000, "StockBPS": 7000, "KalshiBPS": 1000,
    "StockPositionBPS": 500, "KalshiPositionBPS": 100,
    "TradeRiskBPS": 50, "DailyLossBPS": 200, "DrawdownBPS": 1000
  },
  "RequireBrokerSettlement": false,
  "LossLimitsOnly": false
}
```

Each review reads Alpaca paper balances and replays the bound stock book
and promoted simulator sleeve. The simulated calculation uses the released
average cost of stock sales and the simulator's change in cash plus remaining
cost basis after fills and official settlements. Reviewed means the native
book replay reconciled. It conveys no strategy approval. The runtime rebuilds
the high-water mark and New York day opening equity from those results after
restart. By default, open inventory consumes risk at cost. Unrealized gains do not
raise simulated equity.

The [risk ceilings](managed-risk.md) can only tighten existing budget,
venue, account, position and order limits. With a $900 standing reserve,
the example's $200 reserve leaves the $900 restriction in force. The
standing turnover cap still applies unless a separate policy explicitly
selects `LossLimitsOnly` with `MaxSessionMicros` zero. Even then, each entry
must fit outstanding risk and the original account ceilings. Protective
reductions continue independently.

## Supplemental broker evidence

For broker and capped modes, omit starting capital, supply a positive
`Capital.MaxAge` in nanoseconds within the budget freshness window, and
set `CapMicros` only in capped mode. Configure the private runtime's
`BrokerControlsFile` to point to a trusted adapter's current JSON reading.
It must include the bound `AccountID`, UTC `ObservedAt`, and flow-adjusted
`DayOpeningMicros` and `HighWaterMicros` for this account. Apply the same
cap to both reference levels. These modes use Alpaca equity across the
account, including holdings outside the managed book.

The same file supplies optional [settlement evidence](settlement-reconciliation.md)
under `Settlement` and a complete broker-wide `Legacy` window for
[legacy PDT checks](account-compliance.md). The adapter must authenticate
those inputs. The runtime cannot reconstruct them from a balance or the
latest page of orders. Missing required inputs, stale timestamps and account
mismatches prevent new commitments. Never commit private configuration or
receipts. The dashboard reads the latest review without contacting Alpaca.

## Moving from a pilot to proportional limits

For example, a $1,000 simulated portfolio can reserve 20% and assign
70% to stocks and 10% to simulated contracts. The stock ledger needs
$700 of actual paper funding and the simulator needs $100. Increasing
the budget alone leaves the old ledger limits in place. Allocating
$625 to an unused $75 stock slice brings it to $700 without adding to
realized returns or transferring money at the broker.

With a 0.5% trade limit, a 2% daily loss limit and a 10% drawdown limit,
the initial allowances are $5, $20 and $100 respectively. The 5% stock
and 1% contract position ceilings are separate. Open risk and pending
orders consume headroom. With `Managed.LossLimitsOnly` enabled and
`MaxSessionMicros` zero, closing a position releases its open risk
while realized losses continue to count. Independent venue, account
and settlement rules can still reduce or refuse an entry.

## Sizing the main stock screen

`Managed.StockRisk` requires the standing automatic screen, a simulated
balance, a shared cash book, settlement checks, loss limits, protection
and reevaluation. Keep at least 20% in reserve. Only this path replaces
the legacy incubation pool with an explicit stock ceiling. It gives no
new authority to trials, manual orders, research or margin accounts.

For the $1,000 example, the stock ceiling is $700. Each stock can use
up to $50, each strategy up to $200 and each entry up to $5 of estimated
loss. Three strategies can therefore commit at most $600 even with a
$700 stock budget. A $50 purchase with $2 of estimated loss consumes $50
of purchasing capacity and $2 of the $20 concurrent risk allowance.
Daily loss, drawdown, broker cash, settlement and tighter approved limits
can each leave less room. The screen never needs to spend the whole budget.

For each share, start with the distance from ask to the protective stop.
Add the largest of 1%, average true range as a percentage of the previous
close, and the largest downside opening gap. Use up to 20 completed
sessions from the model's training data. Add twice the larger of the
quoted and configured spread, then the estimated exit fee. Cap the result
at the ask. Round loss up and add the whole entry fee allowance once.
The estimate can understate a loss if a stop fills late or prices gap.

Limit the request by displayed depth on both sides and size down against
cash, risk, strategy and symbol limits. Check the quote again before
submission. Reserve the entire purchase including fees. Retain the loss
per share with the approved plan. Count pending orders and open shares
once, including unresolved submissions. Release risk on confirmed
cancellation or sale, keeping the fee allowance until the last share
leaves. Without a verified loss amount, charge full cost. Missing
ownership blocks new funding. Simulated contracts always risk full cost.
