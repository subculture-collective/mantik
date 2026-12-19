# Proportional limits for managed paper capital

`portfolio.EvaluateRisk` calculates ceilings for **new exposure** across stocks
and Kalshi. It grants no permission, reserves no cash and cannot block a
protective reduction. Apply the tighter of these limits and the existing
[paper budget and venue constraints](portfolio-capital.md). Keep independent
eligibility, settlement, cash, fee and order checks in force.

## Inputs

Use integer USD micros (1,000,000 per dollar) and basis points (10,000 per
100%). Supply current [managed equity](managed-capital.md), the day's opening
equity and the high-water mark on the same accounting basis. All three must
be positive. The peak must include the opening and current observations.
The caller establishes the day boundary, adjusts for external cash flows and
checks freshness before evaluation.

`OpenRiskMicros` is the outstanding worst-case loss across pending and deployed
exposure, including fees. It must be nonnegative. Zero means the caller
confirmed no outstanding risk. The integer input cannot distinguish an omitted
value from a confirmed zero, so callers must reject incomplete evidence.

Every rate must be between 0 and 10,000 inclusive. Trade risk, daily loss and
drawdown rates must be positive. A zero venue or position cap disables new
exposure there. The reserve may cover the entire balance. Invalid evidence or
policy returns an error and zero limits. Callers must stop increases on error.

## Calculation

- Apply the reserve, venue, position and trade rates to current equity. Round
  the reserve up and all ceilings down to whole micros. Cap each venue at
  equity after reserve and each position at its venue cap. The two venue caps
  may overlap. Their combined use must fit the single budget after reserve.
- `DailyLossMicros` is the positive part of opening equity minus current equity.
  `DrawdownMicros` is peak minus current equity. Apply the daily loss rate to
  opening equity and the drawdown rate to the peak, then subtract each actual
  loss from its respective ceiling. A gain adds no extra daily loss allowance.
- Take the smaller remaining allowance and subtract open risk once. Share
  `RemainingRiskMicros` across all new entries in the [allocation](portfolio-allocation.md).
  For the [approved stock screen](managed-capital.md#sizing-the-main-stock-screen),
  the stressed loss including fees must fit the trade ceiling. For every other
  entry the full cost including fees must fit `TradeRiskMicros`, the
  smaller of the trade ceiling and remaining risk. Never round up to a venue
  minimum or count a proposed exit as released capacity.

For example, with a $100 opening balance, a $110 peak and $99.50 current
equity, a 3% daily limit leaves $2.50 and a 10% drawdown limit leaves $0.50.
If outstanding risk is $0.40, all new entries together have $0.10 of risk
left. Even a 1% trade limit allows at most $0.10 including fees.

## Halts

A halt sets both trade and remaining risk to zero. The returned reserve,
venue and position caps and actual losses remain available for inspection.
The first applicable reason wins.

| Reason | Condition |
| --- | --- |
| `daily_loss_limit` | Positive daily loss reaches or exceeds its ceiling. |
| `drawdown_limit` | Positive drawdown reaches or exceeds its ceiling. |
| `insufficient_capital` | A loss allowance or trade cap rounds to zero, or neither venue can support a one-micro position. |
| `open_risk_limit` | Outstanding risk consumes or exceeds the remaining allowance. |

An empty reason clears only this calculation. It cannot lift an existing
pause or authorize a trade.
