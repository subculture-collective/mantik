# Options risk-model review (#84, before the #85 rerun)

**Status: approved by the owner on 2026-11-30 and implemented as
`protected-indicative-structures-v2`.** "Current" below means the v1 rules
this review replaced.

## Why this review

Issue #85 needs one real iron condor opened and closed on Alpaca paper. On
2026-11-30 every SPY condor tried was refused by `OptionBook` admission on the
dedicated $2,000 book. A funding sweep showed that the cheapest condor needs
about **$15–20 million** of equity to pass. A single long SPY put fails too.
So under the current measures, no option structure can trade on a $2,000 book.

The owner asked for a review of four parts of the model:
1. how offsetting legs count;
2. the gamma move size;
3. the position cap;
4. the cash-mode fallback.

This document gives the measurements, a recommendation for each part, and
the alternatives.

## Evidence

All numbers come from one GET-only Alpaca capture on 2026-11-30:
- SPY's Nov 27 close of 728.32;
- 908 SPY contracts expiring Dec 4 and Dec 11;
- the Nov 27 indicative option bars.

`options.Read` built the chain with these assumptions: rate 4%, yield 1.2%, maximum evidence age 96 hours. The
measurements ran offline against a private copy of `main` at `ab1fad8`, with
the proposed rules switched on by environment variables. The capture, harness,
prototype diffs and outputs are private evidence outside Git.
These are indicative estimates from one session. They are not executable
quotes, and they make no claim about profitability or qualification.

Dollar exposure of one contract of each structure, current measure (gross)
against netted within the package:

| Structure | Gross delta | Net delta | Gamma, 100% move, gross | Gamma, 10% move, net | Max loss | Current reserve |
|---|---|---|---|---|---|---|
| Condor Dec 11, 1 wide, 0.20 | $56,617 | $350 | $972,726 | $146 | $70 | $734 |
| Condor Dec 4, 1 wide, 0.10 | $28,259 | $677 | $844,435 | $323 | $77 | $295 |
| Condor Dec 11, 5 wide, 0.20 | $52,549 | $3,113 | $910,586 | $768 | $400 | $1,221 |
| Put vertical Dec 11, 1 wide | $28,386 | $466 | $390,299 | $50 | $88 | $496 |
| Long put Dec 11, 0.20 | $14,426 | $14,426 | $197,656 | $1,977 | $423 | $847 |

On a $2,000 book the caps are:
- delta: $400 (20% of equity);
- gamma: $100 (5%);
- position: $100 (5%);
- each sensitivity per underlying: $200 (10%).

## 1. Offsetting legs

**Current.** Every leg adds its absolute Greek to the total, so a condor's
long wings count as extra risk instead of offsetting its short legs. That
measures the legs as if each could fill on its own. For the condors measured,
gross delta is 40 to 160 times net delta.

**Recommended.** Within one lot, net the signed Greeks. Measure each lot at
the worst state its execution can actually reach:
- **Atomic package** (the `mleg` paper route): Alpaca fills every leg in its
  fixed ratio or none. The route already fails closed on any non-proportional
  child fill. The reachable states are "nothing" and "the whole package".
- **Sequential simulator** (indicative `OptionBook` fills): legs fill one at a
  time, longs first. The reachable states are the same protective-first fill
  sets that the reserve already enumerates.

Independent lots and pending orders still add gross, as now, because one can
fill without the other.

**Alternative.** Keep gross Greeks. Then no condor passes below roughly
$300,000, even with the other changes.

## 2. Gamma move size

**Current.** `0.5 × |gamma| × spot²`: the second-order loss from a **100%**
spot move. On SPY that is hundreds of thousands of dollars per contract. That
is a move no index has made in a day, and it is far beyond any loss a
defined-risk package can suffer.

**Recommended.**
- Measure gamma over a **15% move**: `0.5 × |net gamma| × (0.15 × spot)²`.
  That covers the S&P 500's largest one-day fall since the 1987 crash (about 12% on
  16 March 2020) with some room.
- **Bound each lot's gamma figure by that lot's reserve.** Every supported
  structure has a bounded loss that is already reserved, so a quadratic
  estimate above it overstates the risk.
- The 5% gamma cap and the 10% per-underlying cap are unchanged.

**Alternatives.**
- 10% move without the reserve bound: the balanced Dec 11 condor still fails
  gamma at $2,500 and $3,000, and passes at $4,000.
- Count only net *short* gamma, since long gamma gains from moves. This made
  no difference in the prototype; I don't recommend it now.
- Full revaluation under a grid of spot and volatility shocks (scenario risk)
  replacing the delta and gamma caps. This is more accurate, but it is a larger
  change than #85 needs.

## 3. Position cap and reserve

**Current.** The position cap is 5% of equity, applied to the lot's reserve.
The reserve is **maximum loss plus worst partial loss**. For a 1-wide condor
the worst partial state is "only the long wings filled", which loses their
whole premium. That gives $70 + $664 = $734.

For a long put, the full position is also the worst partial state, so its
premium is counted twice: a $423 premium gets an $847 reserve.

**Recommended.** Keep the 5% position cap. Change the reserve to the **maximum
loss over the states the execution can reach**:
- **Atomic package:** the whole package's maximum loss including fees, about
  $70–77 for a 1-wide condor. The route's fee pool for three rounds is
  unchanged.
- **Sequential simulator:** the maximum over the protective-first vertices,
  not their sum. The existing convexity argument already shows that the
  vertices bound every intermediate quantity. This also removes the long-option
  double count.

This changes the wording of #84's closed acceptance criterion ("maximum loss
plus the worst partial fill"). The owner needs to approve that.

**Residual risk to accept.** The atomic route's close fallback buys back short
legs before selling longs. If it stops after the buybacks, the book holds owned
long options. Those can lose their current mark, beyond the opening maximum
loss. The fallback already requires each buyback to fit the dedicated cash at
its limit and keeps protection until every short is closed. The drawdown
brakes cover the owned longs. The reserve does not.

## 4. Cash-mode fallback

**Current.** A margin book whose marked equity is below $2,000 gets cash-account
permissions, which forbid spreads. This mirrors the real FINRA Rule 4210
minimum equity for margin accounts. The dedicated book opens at exactly $2,000,
so the order's own fees put it below that line.

**Recommended.** Keep the rule unchanged. Open a new dedicated #85 funding
ledger in `synthetic_schedule` mode when the owner approves this design. Its
first scheduled $500 lands on the first Friday on or after the opening, at
06:00 Central, without backdating. Run #85 after that, at $2,500.

Done 2026-11-30: ledger `issue85-mleg-20261130` opened at 20:42:52Z (private,
outside Git). Its first deposit is due 2026-12-04 06:00 CT.

**Alternatives.**
- Test the threshold before the order's own entry costs. Equity then drops
  below $2,000 at the fill, and the per-fill recheck flags the lot. I don't
  recommend it.
- Drop the threshold. That removes a real broker rule. I don't recommend it.

## Projected effect

The prototype applied recommendations 1–3: netting within the atomic package,
a 10% move bounded by the reserve, and the maximum-loss reserve. A 15% move
gives the same admission results: the bounded gamma figure cannot exceed the
reserve, and the position cap already keeps the reserve under 5% of equity.
Admission results for one contract:

| Structure | $2,000 | $2,500 | $5,000 |
|---|---|---|---|
| Condor Dec 11, 1 wide, delta-balanced (699/698 puts, 757/758 calls) | cash fallback only | **passes** | passes |
| Condor Dec 4, 1 wide, 0.10, delta-balanced | cash fallback only | **passes** | passes |
| Condor Dec 11, 1 wide, 0.20 by delta (net delta $350) | underlying, cash fallback | underlying | passes |
| Condor Dec 11, 5 wide, 0.20 | position, sleeve, delta, gamma, underlying | same | position, delta, gamma, underlying |

Under the current rules, the same balanced condors fail position, delta, gamma,
theta and underlying at every level up to $4,000. Wider condors and long
options stay refused on a small book, which is intended: their reserves exceed
5% of equity.

## Implementation, after approval

One PR, size M:
- `internal/options`: compute the reserve as the maximum over reachable
  states, with an explicit execution mode (`atomic` or `sequential`). Bump
  `StructureVersion` to `protected-indicative-structures-v2` so retained v1
  evidence is never re-read under the new rules.
- `internal/engine`: per-lot netted Greeks at reachable states; gamma over a
  15% move, bounded by the lot's hold. Independent lots stay gross.
  `OptionConfig` names the execution mode.
- `internal/mlegpaper`: admit with the atomic mode.
- `internal/risk/options.go`: update the documented measures. The cap
  fractions are unchanged.
- Docs: `option-structures.md`, `alpaca-mleg-paper.md`, the plan's options
  bullet, and the #84 record.
- Tests: worked netting and reachable-state cases, the long-option reserve,
  the reserve bound on gamma, sequential partial fills still bounded,
  independent lots still gross, and refusal below the $2,000 margin minimum.

Then run `make verify`, the race tests for `internal/options`,
`internal/engine` and `internal/mlegpaper`, and a fresh admission sweep.

## #85 rerun, after the PR merges and the deposit lands

1. Capture a fresh chain the same morning.
2. Pick a delta-balanced 1-wide SPY condor that passes admission on the
   dedicated $2,500 ledger.
3. Open it through `alpaca-paper --action mleg-open` during regular hours.
4. Close it through `--action mleg-close`, and attach the full evidence to
   #85.

This is still paper execution evidence only.
