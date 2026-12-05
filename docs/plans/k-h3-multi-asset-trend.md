# Programme hypothesis 3: multi-asset trend filter

**Status: approved by the owner on 2026-12-04 ("register it, use recommended
options"), with the equal-weight five-asset benchmark, and run only after
pre-2016 history lands. Ran once on 2026-12-05 from 2008-01-02 and failed
`pooled_alpha` (alpha t 0.730 against 2.4977); the result is on #164.** The design below is frozen. It is
imported unchanged as entry 3, `trend5-sma210`, of the
[programme registry](../reference/research-programme.md) (#163). This is
the third of the K = 8 hypotheses in the discovery programme (Epic K #154).
It would count toward #108 only through that programme: #108 stays blocked
until a gate-passed strategy runs a forward window (owner decision 2,
2026-12-03). No bar for the assets below was read to write this note.

## Why this hypothesis

The two spent hypotheses were both long-only equity books scored against
equity benchmarks: a SPY long/flat filter and sector momentum. The decision
engine evaluation found that neither showed alpha (t = +0.35 after T-bills,
and −0.19), and that the old gate rewarded market exposure rather than skill.

This one asks a different question: does a simple trend rule add value
relative to its own assets? It is scored against a buy-and-hold portfolio of
the same assets, so lower market exposure is neither rewarded nor punished.
Under `backtest-gate-v3`, idle cash earns the dated T-bill rate (#157), so
being out of the market is no longer a free loss.

It also uses the multi-asset long-only book chosen in owner decision 8,
and is the first hypothesis that does not depend on SPY.

## Hypothesis

Holding each asset class only while its price is above its 10-month moving
average, and holding T-bills otherwise, earns positive alpha over an
equal-weight buy-and-hold of the same asset classes, after costs.

**Citation:** Mebane T. Faber, "A Quantitative Approach to Tactical Asset
Allocation", *The Journal of Wealth Management*, Spring 2007 (SSRN working
paper 962461). The exact SSRN posting date must be checked before
registration; the test window below starts after the journal date either way.

**Proposer:** agent (Claude, at the owner's request of 2026-12-04). Owner
decision 9 applies: a citation dated before the test window, run once in
code, counted in K, proposer recorded.

## Design

| Field | Proposal |
| --- | --- |
| Universe | Faber's five classes, as ETFs: SPY (US stocks), EFA (developed ex-US stocks), IEF (7–10 year Treasuries), VNQ (US REITs), DBC (commodities). All five have traded since February 2006 or earlier and still trade, so the set has no survivorship gap in the window. K7 (#162) must include them. |
| Signal | For each asset, at each monthly re-target: in if the close is above the mean of the last 210 closes (about 10 months), out otherwise. |
| Weights | 1/5 of equity per "in" asset. An "out" asset's fifth stays in cash at the T-bill rate. Weights are **not** renormalised across the "in" assets. |
| Cadence | `cadence: monthly` (#172): re-target on the first session of each calendar month, using the bars available at that decision, and hold in between. Faber used the month-end close, one session earlier. This was settled on 2026-12-04, after K6 defined the cadence and before any bar for these assets was read. |
| Benchmark | Equal-weight buy-and-hold of the five ETFs, rebalanced monthly, total return (owner decision, 2026-12-04). |
| Policy | `backtest-gate-v3` (#158): one pooled record, total return over the T-bill rate, alpha t-test on the benchmark at 5% across K = 8. |
| Test window | From 2008-01-02, once pre-2016 history lands (K4 #159, K5 #160). Only if K4 finds no usable free source: the first monthly re-target after the 210-session warm-up from 2016-01-04. Both end 2026-11-30. |
| Costs | Base 1 bps fee + 5 bps slippage; stress 2 + 10 bps. |
| Account | Cash, unlevered, long only, gross up to 1.0 (needs K6). |
| Family | The programme's single search family, fixed at registration (#163). |

### Neighbours

| Name | Moving average |
| --- | --- |
| `trend5-sma210` (base) | 210 sessions (10 months) |
| `trend5-sma168` | 168 sessions (8 months) |
| `trend5-sma252` | 252 sessions (12 months, the engine's window cap) |

All three use the same universe, weights, cadence and benchmark.

## What the engine must do first

Today this strategy cannot be expressed as stated:

1. **Fixed weights.** Expression scores are normalised to the declared gross
   (`internal/strategy/spec/spec.go:441-443`). With one asset "in", it would
   take the whole book instead of one fifth. K6 (#161) must add a way to cap
   each asset's weight without renormalising, or this hypothesis cannot run.
2. **Moving average.** `mean(close, 210)` exceeds the per-asset work budget
   today; K6's budget from the real asset count fixes that.
3. **Monthly cadence and gross 1.0.** Also K6.
4. **T-bill cash return.** K2 (#157).
5. **Benchmark series.** v3 must accept a declared multi-asset benchmark,
   not only one ETF (#158).
6. **Data.** Bars and complete corporate actions for all five ETFs (K7), and
   ideally pre-2016 history (K5).

## Power

At K = 8, a pass needs an alpha t of about 2.5. The chance of passing for a
given true appraisal ratio (annual alpha divided by residual volatility),
assuming normal returns:

| True appraisal ratio | 2008–2026 (about 18.9 years) | 2016–2026 (about 10 years) |
| --- | --- | --- |
| 0.3 | 12% | 6% |
| 0.5 | 37% | 18% |
| 1.0 | 97% | 74% |

Pre-2016 history roughly doubles the chance of detecting a modest edge. That
makes K4 and K5 worth finishing before this runs.

## What to expect

Later published updates of this rule describe its main effect as smaller
drawdowns, with returns close to buy-and-hold. That suggests a realistic
appraisal ratio nearer 0.3 than 1.0, so **the likely outcome is a recorded
failure** even on the longer history. That figure is my reading, not a
measurement.

Two known risks to the test's honesty:

- **Hindsight.** It is widely known that trend rules did well in 2008 and
  2022, and both are in the window. Choosing this rule over others is
  partly informed by that. The forward window remains the untainted test.
- **Concentrated luck.** A pass driven by one or two crises would be real
  alpha in the regression but a fragile basis for a forward window. The
  report should show alpha with and without 2008 and 2022, as a diagnostic,
  not a check.

## Forward window plan after a pass

The strategy trades monthly, so a 126-session window gives about six
decisions. Under the new forward assessment (owner decision 7), it would be
scored on daily marked returns against an exposure-matched benchmark. That is
a consistency check, not a significance test. Sizing must fit the
incubation budget (J5 #166): five ETFs at one fifth of a $125 sleeve needs
fractional shares.

## Owner decisions, 2026-12-04

1. **Registered as hypothesis 3.** It spends one of the six remaining slots.
2. **Benchmark:** the equal-weight five-asset mix, rebalanced monthly. The
   60/40 SPY/IEF alternative was rejected because it mixes a timing test with
   an asset-mix test.
3. **History:** wait for pre-2016 history (K4 #159, K5 #160), and test from
   2008-01-02. If K4 records that no usable free source exists, the 2016
   window applies, as #164 already provides.

## What this does not claim

This is a design, not evidence. Nothing here says the strategy is profitable
or will pass.
