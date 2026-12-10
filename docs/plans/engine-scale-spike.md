# Engine and gate runtime at stock-universe scale (Epic L spike #254)

**Decision recorded 2026-12-09. No production code changed by this spike;
the harnesses are retained tests gated behind `MANTIK_SCALE_BENCH=1`.**

## Question

At what universe size do the engine and the walk-forward gate stop fitting
a runtime budget, and what budget should gate runs declare?

## Method

Synthetic retained bars (flat $100 closes, availability clock = session
date), one equal-weight strategy re-targeting every session, pinned Go
1.26.9 via `mise exec`, 520 sessions, memory sources (no database, no
network). Harnesses: `TestScaleRuntimeWallClock` (engine) and
`TestGateScaleRuntimeWallClock` (gate preparation).

## Measured (engine, `engine.Run` wall clock, one run)

| Universe (assets) | Sessions | Wall | Fills |
| --- | --- | --- | --- |
| 1 | 520 | 41 ms | 1 |
| 10 | 520 | 387 ms | 10 |
| 100 | 520 | 3.4 s | 100 |
| 500 | 520 | 15.9 s | 500 |
| 1000 | 520 | 33.0 s | 1000 |

Growth is roughly quadratic in (assets × sessions) per session because the
view is rebuilt per decision and bars are re-read per asset
(`strategy.Build` clones the full history per session). The recorded
11-year single-asset figure (~45 s in the engine reference) is consistent:
1 asset × ~2,800 sessions.

Gate preparation (coverage + actions + digest over the same synthetic
set) measured 79 ms / 260 ms / 1.26 s at 10 / 100 / 500 assets before final
declaration validation (the synthetic gate used here does not itself pass
declaration validation at scale — candidates must all be distinct compiled
specs; see harness). Preparation is not the bottleneck; repeated engine
runs inside a gate (candidates × folds × roles) multiply the engine cost.

## Decision

- **Runtime budget:** a single gate programme (all candidates, folds and
  roles for one registered hypothesis) should fit **10 minutes** wall on
  the owner's machine. At measured rates that admits roughly:
  - 100 assets × 520 sessions × ~9 engine runs ≈ 30 s — comfortable.
  - 500 assets × 520 sessions × ~9 runs ≈ 2.4 minutes — fits, no headroom
    for a pre-2016 10-year window (×5 sessions ≈ 12 minutes — over).
  - 1000 assets is out of budget for any multi-candidate gate today.
- **Maximum declared universe now: 500 assets** for windows up to ~2 years,
  and **100 assets** for longer windows, until view rebuilding is
  incremental. Above those, gate preparation or the engine must refuse
  with a named runtime-budget reason rather than run unbounded.
- **Follow-up (not this spike):** incremental view construction (reuse bar
  slices across sessions instead of re-reading/cloning per decision) is the
  single change that moves these numbers; it belongs in its own work issue
  before any 1,000-asset cross-section gate (Epic L #261) is attempted.

## Limits of this measurement

Flat synthetic prices (no corporate actions, no dividends), memory source
(no storage round-trips), one machine, one run per cell. Real retained
PostgreSQL reads and action application will add a constant factor; the
*scaling shape* (quadratic in sessions×universe through view rebuilds) is
the load-bearing result, not the exact seconds.
