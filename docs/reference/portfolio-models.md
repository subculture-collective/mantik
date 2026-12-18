# Stock screening models

The service evaluates fixed long-only rules against daily bars available
at a single cutoff. The rules produce paper proposals. Only the portfolio
manager can select a funded winner under a separate standing policy.

## Identity and history

`PortfolioModelConfig.StrategyID()` selects one of four strategy IDs.

| Mode | Intraday | Swing |
| --- | --- | --- |
| `mean_reversion` | `stock-mean_reversion-intraday-v1` | `stock-mean_reversion-swing-v1` |
| `momentum` | `stock-momentum-intraday-v1` | `stock-momentum-swing-v1` |

All four use strategy version `stock-daily-model-v1`. A model digest covers
the asset, the fixed parameters, the source digest, the price range and
the evaluation. The service verifies it before each decision. The standing
policy pins the complete schedule, including each rule.

The reader selects the latest visible revision for each retained session
of an asset. The screen excludes the current New York day and bounds the
window to `MaxHistorySessions` (at most 1,000). Duplicate dates, malformed
prices and conflicting asset identities invalidate the sample. Entry also
requires the previous trading session's close and a model built within
two hours. An unsupported listing or missing history leaves that symbol idle.

## Historical screen

The default template uses 80 to 252 bars and considers a pullback of 25 to
150 basis points from the prior close, with a $5 price floor. Momentum uses
the equivalent positive range. The default stop is 1.25% below entry and
the target is 1.90% above it. Each side pays a modeled spread of five basis
points and fees of two basis points. Operators supply the actual configuration.

Replay considers historical opens in the declared range. It takes the
stop first if a bar touches both barriers and uses a worse opening price
for a gap through the stop. The default swing horizon is three trading
sessions including entry. Set `MaxHoldingSessions` to zero and specify
`IntradayHolding` for a timed intraday plan. Daily bars only support a
session-close proxy for that timer. The model records this limitation.

The default screen requires at least 12 historical examples, positive
mean net returns in all four chronological groups, a strict majority of
wins and at most 1,000 basis points of cumulative drawdown. Examples may
overlap. These are retrospective screening statistics. They cannot
establish independent returns, execution quality, or future profitability.

## Current decision

The current ask must fit the same price range, with displayed depth and
a usable bid. The screen deducts spread above the modeled allowance from
the historical mean. It skips nonpositive estimates, rounds the protective
stop up and the target down to whole cents, and expires an entry 30 seconds
after quote observation or at the session close, whichever comes first.

Intraday exits are due by the earlier of the strategy timer or two minutes
before close. Swing plans count exchange sessions and use the same two-minute
buffer on the final day. The plan also has an independent wall-clock bound.
A deadline triggers a protective obligation. A sale still needs a current
bid and independently reconciled, owned inventory.
