# Programme 2 candidates (`k4-2026-12`)

> **On hold since 2026-12-11.** The gate cannot run any of these entries, so
> `programme --action run` refuses them. No slot is spent. The owner decides
> what replaces them. The reasons:
>
> - **All four:** the benchmark has no rebalance rule, which the gate needs. The
>   window sets no `history_from`, so no month start has the warm-up before it.
> - **`xs-momentum`, `hedged-pair`, `xs-lowvol`:** the benchmark has 100
>   components against a limit of 32. The pool is the constituents of
>   2026-12-11, which favours survivors, and the delisting returns they rely on
>   are not applied.
> - **`hedged-pair`:** it is registered as long and short, but its gate is an
>   unlevered cash account and its recipe's `top: 20` holds only long positions.
> - **`covered-call-spy`:** it was proposed by an agent and its citation has no
>   date, so it may not use historical data. A run input cannot supply option
>   chains. The recipe's reserve limit cannot fund one contract at SPY's price,
>   so it would never trade.
>
> The sections below keep the registered plan.

Owner-approved 2026-12-11. The first programme (`k8-2026-12`, eight
hypotheses: SPY time-series momentum, sector momentum, multi-asset trend,
inverse-vol risk parity, sector low-vol, turn-of-month, CPI filter,
T-bill filter) spent its full K=8 budget with no gate-v3 pass. This
programme registers four economically distinct candidates chosen for
mechanisms the first programme could not test honestly, at K=4
(one-sided critical t ≈ 2.24 at the pooled 2,491-session window, vs
2.50 at K=8). Registration freezes the hypotheses below before any of
their data is read by a gate run; the executable form is
`internal/programme/k4.json` (validated by `programme.Parse`).

Common terms, inherited from `k8-2026-12`: policy `backtest-gate-v3`,
Newey-West lag 5, cash series `RIFSGFSM03_N.B`, daily return bound 0.25,
account `cash`, unlevered except where a recipe says otherwise. Base
cost 1bp fee / 5bp slippage, stress cost 2bp / 10bp. Test window for
every hypothesis: scored sessions from the first month start after a
252-session warm-up from 2016-01-04 through 2026-11-30 (2,491 planned
sessions; power at alpha 0.3 ≈ 0.097, at alpha 1.0 ≈ 0.817 — see the
registry windows). Minimum plans are fractional and must fit the 5%
incubation budget (#166) at any later forward declaration.

## 1. `xs-momentum` — cross-sectional momentum

Monthly top-quintile (top 20 of a 100-name large-cap pool, rank band 10)
by trailing 252-session return lagged 21 sessions (neighbours: lag 1,
126-session lookback). Benchmark: equal-weight buy-and-hold of the same
pool, monthly rebalanced. The pool is today's constituents and delisting
returns (#261) are not applied, so a result would favour survivors. K=8's
momentum tests were single-asset timing filters with a handful of
independent bets. Citation: Jegadeesh & Titman (1993).

## 2. `covered-call-spy` — covered-call hold

The library covered-call hold recipe on SPY (neighbours: gross 0.7,
weekly cadence). Scored against SPY buy-and-hold total return through
the retained indicative options history (#258) and options gating
(#263), with borrow/financing costed. Negative-skew payoff: the
declared drawdown ceiling is the binding risk control, and the
candidate is registered with that expectation stated, not hidden.
Open risk recorded in the registry: indicative options depth before
2020 is unverified; the gate coverage check refuses missing sessions,
and if coverage forces a shorter window the window must be
re-registered before any run.

## 3. `hedged-pair` — long momentum / short reversal

Monthly dollar-neutral pair: long top-quintile 252-session momentum
(lagged 21), short top-quintile 21-session reversal, gross 1 absolute
(neighbours: 126-session momentum, 5-session reversal). Benchmark:
equal-weight pool buy-and-hold. Borrow costs (#256) and financing
(#257) are charged by the engine; names without borrow terms refuse
new shorts by account rule. Citation: Asness, Moskowitz & Pedersen
(2013).

## 4. `xs-lowvol` — cross-sectional low volatility

Monthly lowest-volatility quintile (63-session return volatility,
neighbours 126/252) of the same pool. Distinct from the spent K=8
`lowvol-sector3`: stock-level selection on the point-in-time pool, not
sector rotation. Citation: Ang, Hodrick, Xing & Zhang (2006).

## What happens after registration

No entry runs while it is on hold. Gate runs happen only through
`mantik programme --programme k4-2026-12 --action run` with a run input
(retained bars backfilled for the pool, minimum plans per candidate). A forward declaration may be made only
for a candidate whose gate decision passes, and only after the #169
rehearsal window completes (#108's own blocker list). Nothing in the
registry asserts profitability; spent hypotheses count toward K
exactly as in the first programme.
