# Programme candidates for hypotheses 7 and 8

**Status: approved and registered 2026-12-06 (#201).** D is hypothesis 7 and E
is hypothesis 8 ([Registration](#registration-2026-12-06)). No RTDSM data, cash
rate or bar was read to write this note. Both ran once on 2026-12-06 and failed
`pooled_alpha` (alpha t 1.984 and −0.889 against 2.4977); the results are on
#164.

## Where the programme stands

Six of the K = 8 slots are spent, and all six failed. Each used only prices of
the funds it traded. The owner held slots 7 and 8 for hypotheses that use
information beyond prices (decision 21) and accepted the Philadelphia Fed's
real-time data set (RTDSM) under
`philly-rtdsm-monthly-vintage-next-month-0930-ny-v1` (decisions 22 and 23).
Its accepted series are payrolls (`EMPLOY`), industrial production (`IPT`) and
CPI (`PCPI`). See the [source note](../research/non-price-data-source.md).

Strategy definitions cannot name an asset, so a macro signal cannot say "hold
gold when inflation rises". With these data, a candidate is a switch on one
fund: hold it or hold T-bills.

## What the published record supports

I looked for work dated before each test window (decision 9) that links these
series to later stock returns:

- **Real activity (payrolls, production).** Stock prices lead production rather
  than follow it (Fama, *Journal of Finance* 45(4), September 1990; Schwert,
  same issue). Expected returns are high near troughs and low near peaks (Fama
  and French, *Journal of Financial Economics* 25(1), November 1989). A rule
  that leaves stocks when production or payrolls fall acts after prices have
  moved and runs against that finding. None is proposed.
- **Inflation.** Fama and Schwert ("Asset returns and inflation", *Journal of
  Financial Economics* 5(2), November 1977) found stock returns negatively
  related to expected inflation over 1953–1971, using the T-bill rate as the
  expected-inflation proxy. Fama (1981) and Geske and Roll (1983) read the link
  as a proxy for real activity, not a cause. I read this finding in secondary
  sources only; the abstract was not available.
- **The short rate.** Breen, Glosten and Jagannathan ("Economic Significance of
  Predictable Variations in Stock Index Returns", *Journal of Finance* 44(5),
  December 1989), abstract: "Knowledge of the one-month interest rate is useful
  in forecasting the sign as well as the variance of the excess return on
  stocks. The services of a portfolio manager who makes use of the forecasting
  model to shift funds between bills and stocks would be worth an annual
  management fee of 2% of the value of the assets managed." Their sample is
  1954–1986. Campbell ("Stock Returns and the Term Structure", *Journal of
  Financial Economics* 18(2), 1987) used the short rate relative to its recent
  average.
- **Doubts.** Pesaran and Timmermann (*Journal of Finance* 50(4), September
  1995) found such switching exploitable in the volatile 1970s but not the
  1960s; later replications found it weaker in the 1990s. Goyal and Welch
  (NBER working paper 10483, May 2004) found that common predictors failed out
  of sample.

No published rule before 2006 uses payrolls or production alone. The two
candidates below follow the inflation and short-rate findings.

## How a pass is judged

As for hypotheses 3–6: `backtest-gate-v3`, one pooled record, total return over
the dated T-bill rate, an alpha t-test against SPY, critical t 2.4977, costs of
1 + 5 bps with a stress test at 2 + 10 bps. SPY bars come from Tiingo from 1993.

| Candidate | Window | Years | AR 0.3 | AR 0.5 | AR 1.0 |
| --- | --- | --- | --- | --- | --- |
| D | 1998-12-01 to 2026-11-30 | 28.0 | 18% | 56% | about 100% |
| E | 1994-01-03 to 2026-11-30 | 32.9 | 22% | 64% | about 100% |

The columns are the chance of passing at that true appraisal ratio, assuming
normal returns.

## Candidate D: inflation filter on SPY (`cpi-filter-spy`)

**Hypothesis.** Holding T-bills while 12-month CPI inflation is above its level
12 months earlier, and SPY otherwise, earns positive alpha over holding SPY.

**Citation.** Eugene F. Fama and G. William Schwert, "Asset returns and
inflation", *Journal of Financial Economics* 5(2), 115–146, November 1977.

| Field | Proposal |
| --- | --- |
| Universe | SPY |
| Signal | Inflation = `PCPI` 12-month change in the vintage known at the decision. Score 0 if it is above its value 12 months earlier in the same vintage, else 1 |
| Expression | `where(gt(return(M, 12), lag(return(M, 12), 12)), 0, 1)` with `M` = `{"op": "macro", "field": "PCPI"}`, `fixed_weight` 1 |
| Cadence | monthly |
| Benchmark | SPY total return |
| Window | 1998-12-01 to 2026-11-30; the first `PCPI` vintage, 1998:M11, is known on 1998-12-01 |
| Neighbours | Compare with inflation 6 or 18 months earlier |
| Engine work | None: the `macro` field exists (#200) |
| Data work | Retain the `PCPI` workbook with `rtdsm-fetch` (#199) after registration |

**What to expect.** It uses Fama and Schwert's direction with realised CPI
inflation, not their T-bill proxy. It changes position only a few times a year,
so costs matter little. I have not worked out how it would have done in any
year, but the owner and I know the broad inflation and market history of the
period, so the choice is not blind. I'd put its chance of passing below the 0.3
column.

## Candidate E: short-rate filter on SPY (`tbill-filter-spy`)

**Hypothesis.** Holding T-bills while the 3-month T-bill rate is above its
average over the last 252 observations, and SPY otherwise, earns positive alpha
over holding SPY.

**Citation.** William Breen, Lawrence R. Glosten and Ravi Jagannathan,
"Economic Significance of Predictable Variations in Stock Index Returns",
*Journal of Finance* 44(5), 1177–1189, December 1989. Also John Y. Campbell,
"Stock Returns and the Term Structure", *Journal of Financial Economics* 18(2),
373–399, 1987.

| Field | Proposal |
| --- | --- |
| Universe | SPY |
| Signal | The gate's 3-month T-bill series as known at the decision. Score 0 if the latest rate is above its 252-observation mean, else 1 |
| Expression | `where(gt(R, mean(R, 252)), 0, 1)` with `R` = `{"op": "cash_rate"}`, `fixed_weight` 1 |
| Cadence | monthly |
| Benchmark | SPY total return |
| Window | 1994-01-03 to 2026-11-30; the gate reads rates from 1992, so that 252 are known at the first decision |
| Neighbours | 126- and 189-observation means |
| Engine work | An op that reads the gate's cash-rate series as known at the decision (#205) |
| Data work | The gate's cash rate moves from FRED's DTB3 to the Federal Reserve Board's H.15 (#198, owner decision 25), and E reads that series |

**What to expect.** It follows the paper with the clearest published switching
result, and its window is the longest available. It uses the 3-month rate,
not the paper's one-month rate, and a simple threshold, not their regression.
Broad history again works against it: rates fell through 2001–2002 and 2008,
so it would have held SPY through both bear markets. I'd put its chance of
passing below the 0.3 column too.

## Not proposed, and why

- **Payroll or production filters.** No pre-2006 publication supports a simple
  rule, and the mainstream finding runs the other way.
- **Inflation filter on bonds (IEF).** Fama and Schwert found government bonds
  hedged expected inflation, so the published support is mixed.
- **Cross-asset inflation rotation** (gold and commodities when inflation
  rises). It needs asset-specific weights, which definitions cannot express,
  and its main citation (Gorton and Rouwenhorst, *Financial Analysts Journal*,
  2006) postdates the six-ETF window's start.

## Recommendation

Register both. K is fixed at 8, so an unused slot does not lower anyone else's
bar; it is simply lost when the programme closes. Both are cheap once #199 and
#200 exist. Both are long shots, and neither result should be read as more
than one pre-registered test.

If the owner prefers not to spend the engine work on E, register D alone. Slot
8 could then close unused under decision 5b.

## Owner decisions, 2026-12-06

1. **Approved:** D as hypothesis 7 (`cpi-filter-spy`) and E as hypothesis 8
   (`tbill-filter-spy`).
2. **E, engine work:** an op that reads the gate's cash-rate series (#205).
3. **T-bill source (#198):** the gate's 3-month T-bill rate moves from FRED's
   DTB3 to the Federal Reserve Board's H.15 release, under
   `frb-h15-tb3-second-weekday-1700-ny-v1`, which keeps the FRED rule's clock.
   E reads that series. No new FRED fetches; retained DTB3 rows and past runs
   stay as recorded.

These are owner decisions 24 and 25 in the
[decision engine evaluation](decision-engine-evaluation.md#owner-decisions-2026-12-03).

## Registration, 2026-12-06

D is entry 7 of the [programme registry](../reference/research-programme.md).
Its text comes from the design section above and from this section, which
records what that section leaves open. E is registered the same way once #205
and #198 have merged, before any of the Board's T-bill rates is read.

D uses `backtest-gate-v3` and the costs above, in a cash account, unlevered and
long only. It re-targets with `cadence: monthly` (#172) at the first decision
of each calendar month, 16:30 New York on the month's first session, fills at
the next session's open and holds in between.

### Hypothesis 7, `cpi-filter-spy`

**Proposer:** agent (Claude, at the owner's request; approved by the owner on
2026-12-06).

**Citation date:** 1977-11-30. The journal issue is dated November 1977. The
last day of that month is recorded, so the date is not earlier than
publication.

| Name | Inflation compared with |
| --- | --- |
| `cpi-filter-spy` (base) | 12 months earlier |
| `cpi-filter-spy-lag6` | 6 months earlier |
| `cpi-filter-spy-lag18` | 18 months earlier |

Expression, base: score `where(gt(return(M, 12), lag(return(M, 12), 12)), 0,
1)` with `M` = `{"op": "macro", "field": "PCPI"}`, `fixed_weight` 1, gross 1,
long only. The neighbours replace the outer lag of 12 with 6 or 18.
`return(M, 12)` is the CPI level over its level 12 months earlier, minus one,
both read from the one vintage known at the decision (#200). SPY is held at
weight 1 when the score is 1, and the book is in T-bills otherwise.
Benchmark: SPY alone at weight 1, bought and held.

**Window `from-1998`:** The `PCPI` workbook is retained under
`philly-rtdsm-monthly-vintage-next-month-0930-ny-v1` with every vintage from
1998:M11, and SPY's Tiingo rows and the cash rates cover the window. A
macro-only expression adds no bar warm-up, so the recipes need one session,
scoring starts on 1998-12-01 and covers 7,042 sessions.
`backtest.DeclaredPower` on those sessions gives 0.1809 at an appraisal ratio
of 0.3, 0.5578 at 0.5 and 0.9974 at 1.0.

**Open:**

- A re-target at 16:30 New York on a month's first session reads the vintage
  dated the month before, which the rule makes known at 09:30 that day. That
  vintage normally holds CPI through two months before the decision month:
  the December re-target sees October's CPI, released in mid-November.
- BLS published no CPI for October 2025: it collected no prices from October 1
  to November 12, 2025, during the federal shutdown. If the RTDSM vintages
  leave that month blank, the `macro` op reads it as missing, a comparison
  that needs it has no score, and the recipe holds T-bills until the next
  re-target. On the usual release timing, only `cpi-filter-spy-lag6` needs
  October 2025 inside the window, at its June 2026 re-target. Whether RTDSM
  leaves the month blank is unchecked, because no workbook is read before
  registration.
- While the October 2025 gap was checked on 2026-12-06, a search summary
  showed the headline 12-month CPI rate for November 2025. No other CPI value
  or vintage was read before registration.

**Forward window plan:** The strategy can change position only at a monthly
re-target, so a 126-session window gives about six decisions and may hold SPY
or T-bills throughout. Under the new forward assessment (owner decision 7), it
would be scored on daily marked returns against an exposure-matched
benchmark. That is a consistency check, not a significance test. The paper
runtime cannot read RTDSM vintages yet (#200), so a forward window needs that
work first. Sizing must fit the incubation budget (J5 #166): a $125 sleeve
fully in SPY needs fractional shares.

### Hypothesis 8, `tbill-filter-spy`

Registered after #205 (the `cash_rate` op) and #198 (the Board's H.15 as the
cash source) merged, and before any of the Board's T-bill rates was retained.
From registry version 5 the programme's cash series is the Board's
`RIFSGFSM03_N.B` under `frb-h15-tb3-second-weekday-1700-ny-v1` (owner decision
25), for hypotheses 7 and 8 alike. Hypotheses 3 to 6 ran with FRED's DTB3 and
stay as recorded.

**Proposer:** agent (Claude, at the owner's request; approved by the owner on
2026-12-06).

**Citation date:** 1989-12-31. The journal issue is dated December 1989. The
last day of that month is recorded, so the date is not earlier than
publication. Campbell's 1987 paper is earlier still.

| Name | Mean over |
| --- | --- |
| `tbill-filter-spy` (base) | 252 observations |
| `tbill-filter-spy-mean126` | 126 observations |
| `tbill-filter-spy-mean189` | 189 observations |

Expression, base: score `where(gt(R, mean(R, 252)), 0, 1)` with `R` =
`{"op": "cash_rate"}`, `fixed_weight` 1, gross 1, long only, `cadence:
monthly`. The neighbours replace 252 with 126 or 189. `cash_rate` (#205) is the
run's cash series in percent per year as the Board publishes it, on a discount
basis; offset 0 is the newest rate known at the decision, and a mean counts
observations, so dates without a rate are skipped. SPY is held at weight 1
when the score is 1, and the book is in T-bills otherwise. Benchmark: SPY
alone at weight 1, bought and held.

**Window `from-1994`:** The Board's 3-month bill rates (`RIFSGFSM03_N.B`) are
retained under `frb-h15-tb3-second-weekday-1700-ny-v1` from 1992 or earlier, and SPY's
Tiingo rows cover the window. A `cash_rate`-only expression adds no bar
warm-up, so the recipes need one session, scoring starts on 1994-01-03 and
covers 8,283 sessions. `backtest.DeclaredPower` on those sessions gives
0.2184 at an appraisal ratio of 0.3, 0.6439 at 0.5 and 0.9994 at 1.0.

**Open:**

- The rule uses the 3-month secondary-market rate on a discount basis, as the
  Board publishes it, not Breen, Glosten and Jagannathan's one-month rate, and
  a trailing mean, not their regression forecast.
- Under the rule, a re-target at 16:30 New York reads at offset 0 the newest
  rate dated at least three weekdays before the decision session: a Thursday
  re-target reads Monday's rate.
- A `cash_rate` read the series cannot serve, such as after a gap of more than
  10 days, stops the run instead of choosing a position (#205).
- The gate has paid FRED's copy of this rate (DTB3) on idle cash since #157,
  so DTB3 levels were inputs to the runs of hypotheses 3 to 6. Their reports
  show no rate level, and no run computed this signal. Whether an agent looked
  at DTB3 levels during #157 and #158 was not recorded. While H.15's release
  timing was checked on 2026-12-06, the release page showed the rates for
  2026-11-27 to 2026-12-03.

**Forward window plan:** The strategy can change position only at a monthly
re-target, so a 126-session window gives about six decisions and may hold SPY
or T-bills throughout. Under the new forward assessment (owner decision 7), it
would be scored on daily marked returns against an exposure-matched
benchmark. That is a consistency check, not a significance test. The paper and
incubation runtimes refuse a definition that reads `cash_rate` (#205), so a
forward window needs that work first. Sizing must fit the incubation budget
(J5 #166): a $125 sleeve fully in SPY needs fractional shares.
