# #108 second gate experiment: US sector momentum (draft)

**Status: approved by the owner on 2026-12-02 ("run it now with SPY
benchmark, per-fold DSR").** Decisions 1–3 below are settled: run now, SPY
benchmark, per-fold DSR under `backtest-gate-v2`. Decision 4 (the forward
window) is needed only after a pass. The design is fixed here before the data
for the nine ETFs is backfilled or examined.

## Why a new experiment

The first #108 gate, `j3-spy-tsmom-20261201`, failed once and is recorded. Its
deflated Sharpe ratio (DSR) on the base candidate was 0.405–0.791 across four
504-session test folds. The SPY long/flat filter beat cash but trailed SPY in
every fold. A read-only recompute (#148) showed that no fold reached 0.95 even
with no search penalty, so that failure is genuine and is not retried.

#148 found that `backtest-gate-v1` deflated the Sharpe ratio by every registry
start (36) instead of by the 3 configurations tried. `backtest-gate-v2` (#150)
fixes the count; this experiment would use it.

## Hypothesis

US sector returns show intermediate-horizon momentum: sectors with the
highest 12-month return, skipping the latest month, tend to keep
outperforming over the following months (industry momentum; Moskowitz and
Grinblatt, 1999). A long-only portfolio of the strongest sectors should beat
SPY after costs.

This also moves #108 off a single asset, towards the owner's requirement that
Mantik trade a stock universe rather than SPY alone.

## Design

| Field | Proposal |
| --- | --- |
| Universe | The 9 original Select Sector SPDR ETFs: XLB, XLE, XLF, XLI, XLK, XLP, XLU, XLV, XLY. All traded through the whole window, so the set has no survivorship gap. XLRE (2015) and XLC (2018) are excluded because they lack full coverage. |
| Data | Alpaca SIP daily bars 2016-01-04 to 2026-11-30 (2,743 sessions), backfilled into the existing owned bars database under publication rule `alpaca-sip-daily-2015-ny-v1`, with the same coverage and point-in-time checks as the first gate. |
| Policy | `backtest-gate-v2` (needs #150 merged). |
| Benchmark | **SPY** (proposed). The gate then requires positive costed excess over SPY in every fold, not only over cash. |
| Folds | Expanding walk-forward, train 504, **test 1,100**, purge 5, embargo 5. This gives exactly 2 folds: test 2018-01-10 to 2022-05-23 and 2022-06-01 to 2026-10-19. |
| Costs | Base 1 bps fee + 5 bps slippage; stress 2 + 10 bps, as before. |
| Account | Cash, unlevered, $2,000 balance, long only, gross 0.9. |
| Family | Keep `j3-spy-tsmom` (the name is historical), so its 3 earlier configurations count. Under v2 the DSR's N becomes 6. |

### Candidates

Each candidate is an expression with `gross 0.9`, `long_only`, `universe`. The
signal is the cross-sectional rank of the 12-1 or 9-1 month return, and the
portfolio holds the top-ranked sectors equally. With 9 assets the ranks are
k/9, so a threshold of 0.7 selects the top 3 and 0.6 the top 4.

| Name | Score | Strategy ID (compiled 2026-12-02) |
| --- | --- | --- |
| `sector-mom-12-1-top3` (base) | `where(gt(rank(return(lag(close,21),231)),0.7),1,0)` | `strategy-fe28a97c…77ce` |
| `sector-mom-9-1-top3` | `where(gt(rank(return(lag(close,21),168)),0.7),1,0)` | `strategy-8a476f9f…1599` |
| `sector-mom-12-1-top4` | `where(gt(rank(return(lag(close,21),231)),0.6),1,0)` | `strategy-e980fa88…dba6` |

All three compile (warmup 253, 190 and 253 sessions). A 15-1 neighbour is not
expressible, because one window node is capped at 252 sessions.

## What passing requires

The gate requires DSR ≥ 0.95 in **every** test fold. The daily Sharpe ratio
needed, using the neighbour dispersion observed in the first gate (0.010–0.0175):

| Test sessions | N | Needed daily Sharpe | Annualised |
| --- | --- | --- | --- |
| 504 | 36 (v1, first gate) | 0.095–0.111 | 1.5–1.8 |
| 1,100 | 6 (v2, this proposal) | 0.063–0.072 | 1.0–1.15 |

Published long-only sector momentum is usually well below an annualised Sharpe
of 1 after costs. **The likely outcome is another recorded failure.** That is
still useful evidence, but it raises the family's N to 6.

## Decisions for the owner

1. **Run this experiment, or wait for a stronger hypothesis.** Running costs
   three more configurations in the family.
2. **Benchmark: SPY (proposed) or cash.** SPY is the useful bar; cash is
   easier and repeats the first gate's weakness.
3. **Per-fold or pooled DSR.** The standard DSR is computed on the whole
   out-of-sample record; the current gate requires it in each fold separately.
   A pooled test over about 2,200 sessions would need an annualised Sharpe near
   0.7. That would be a new policy (`backtest-gate-v3`) and must be decided
   before declaring, never after a result. I am not proposing it as the
   default.
4. **Forward window after a pass.** The approved #108 window (7-day maximum
   holding, 1-day exit lead) does not suit a strategy that holds sectors for
   months. A pass would need a revised window and assessment plan before it is
   declared.

## Procedure once approved

1. Merge #150 and build `cmd/mantik` from `main` into a new private directory.
2. Backfill the nine ETFs into the owned bars database (GET-only Alpaca SIP
   daily bars, retained receipts). Check coverage against the 2,743-session
   calendar.
3. Write the walk-forward input with the decisions above. Run the read-only
   pre-declare check used before the first gate. Fix only input errors, never
   the candidates.
4. Run `strategy-gate --action walk-forward` **once**, then `--action
   evaluate`, and record the result on #108 whatever it is.

## What this does not claim

This is a design, not evidence. Nothing here says the strategy is profitable
or will pass.
