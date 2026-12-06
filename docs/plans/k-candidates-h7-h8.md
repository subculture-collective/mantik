# Programme candidates for hypotheses 7 and 8

**Status: proposed 2026-12-06, awaiting the owner (#201).** No RTDSM data, cash
rate or bar was read to write this note. RTDSM retention (#199) and the
`macro` field (#200) merged on 2026-12-06; nothing is registered until the
owner approves.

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
| Expression | `where(gt(rate, mean(rate, 252)), 0, 1)`, `fixed_weight` 1, where `rate` reads the cash-rate series |
| Cadence | monthly |
| Benchmark | SPY total return |
| Window | 1994-01-03 to 2026-11-30, after a year of rates from 1993 |
| Neighbours | 126- and 189-observation means |
| Engine work | #200 extended so a definition can read the cash-rate series, not only RTDSM |
| Data work | None beyond the DTB3 question in #198: the rule should read whichever T-bill series the gate uses after that decision |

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

## Owner decisions needed

1. Approve D as hypothesis 7 and E as hypothesis 8, or D alone.
2. If E is approved: extend #200 to read the cash-rate series, and decide #198
   (which T-bill source the gate and E use) before E is registered.
