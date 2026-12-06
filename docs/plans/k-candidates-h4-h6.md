# Programme candidates for hypotheses 4–6

**Status: approved by the owner on 2026-12-05 ("register all three, go with
your recommendations").** Candidates A, B and C become hypotheses 4, 5 and 6.
Their design sections below are frozen. All three were imported into the
registry (`internal/programme/k8.json`) unchanged on 2026-12-05, as entries
4, 5 and 6, the way hypothesis 3 was; [Registration](#registration-2026-12-05)
records what the registry adds. C was registered after the engine's calendar
field (#187) existed. No bar was read to write this note. All three ran once
on 2026-12-06 and failed `pooled_alpha` (alpha t 1.157, 1.171 and −0.173
against 2.4977); the results are on #164.

## Where the programme stands

Three of the K = 8 slots are spent, and all three failed:

| # | Hypothesis | Kind | Alpha t |
| --- | --- | --- | --- |
| 1 | `j3-spy-tsmom` | trend timing on SPY | +0.35 (after T-bills) |
| 2 | `j3-sector-mom` | cross-sectional momentum on sectors | −0.19 |
| 3 | `trend5-sma210` | trend timing on five asset classes | +0.73 |

All three were trend or momentum rules. Hypothesis 3 mostly lowered market
exposure, which the gate does not reward. The candidates below test three
different ideas instead: risk balance, low volatility and a calendar effect.

I propose registering three now and keeping two slots in reserve, so a later
idea with better data or a better citation still has room.

## How a pass is judged

Every candidate uses `backtest-gate-v3`: one pooled record, total return over
the dated T-bill rate, and an alpha t-test against a benchmark made of the same
assets, at 5% across K = 8 (critical t 2.4977). Costs are the registered base
of 1 bps fee + 5 bps slippage, with a stress test at 2 + 10 bps. Bars and
actions come from Tiingo under `tiingo-eod-daily-2015-ny-v1`, with pay dates
from `ex-date-median-pay-lag-v1`. A citation must be dated before the test
window (owner decision 9); each candidate's window starts after its citation,
and a longer window raises its power.

Chance of passing for a given true appraisal ratio (annual alpha divided by
residual volatility), assuming normal returns:

| Window | Years | 0.3 | 0.5 | 1.0 |
| --- | --- | --- | --- | --- |
| from 2008 | 18.9 | 12% | 37% | 97% |
| from 2000 | 26.9 | 17% | 54% | about 100% |
| from 1993 | 33.8 | 23% | 66% | about 100% |

## Candidate A: risk parity across six asset classes (`rp6-invvol63`)

**Hypothesis.** Weighting six asset classes by the inverse of their recent
volatility earns positive alpha over an equal-weight mix of the same assets.

**Citation.** Edward Qian, "Risk Parity Portfolios: Efficient Portfolios
Through True Diversification", PanAgora Asset Management, September 2005; and
"On the Financial Interpretation of Risk Contribution: Risk Budgets Do Add Up",
*Journal of Investment Management* 4(4), 2006.

| Field | Proposal |
| --- | --- |
| Universe | SPY, EFA, IEF, VNQ, DBC, GLD (the K7 universe, all retained from 2006) |
| Signal | Score = 1 / std(daily return, 63 sessions); weights are the scores normalised to gross 1.0 |
| Cadence | monthly |
| Benchmark | Equal-weight six ETFs, rebalanced monthly |
| Window | 2008-01-02 to 2026-11-30 (DBC's history sets the start) |
| Neighbours | 42- and 126-session volatility windows |
| Engine work | None: `div`, `std` and `return` exist |
| Data work | None |

**What to expect.** It will hold mostly IEF, so its beta to the benchmark will
be low. Bonds did well from 2008 to 2020 and badly in 2022; that is widely
known, so choosing this rule is partly informed by hindsight. A pass would
largely be a bet on the bond–equity mix rather than on timing skill. I'd put
its chance of passing at about the 0.3–0.5 rows above.

## Candidate B: low-volatility sectors (`lowvol-sector3`)

**Hypothesis.** Holding the three least volatile of the nine original sector
ETFs earns positive alpha over an equal-weight mix of all nine.

**Citation.** Robert A. Haugen and Nardin L. Baker, "The Efficient Market
Inefficiency of Capitalization-Weighted Stock Portfolios", *Journal of
Portfolio Management* 17(3), Spring 1991. Later support: David C. Blitz and
Pim van Vliet, "The Volatility Effect: Lower Risk Without Lower Return",
*Journal of Portfolio Management* 34(1), Fall 2007.

| Field | Proposal |
| --- | --- |
| Universe | XLB, XLE, XLF, XLI, XLK, XLP, XLU, XLV, XLY (all launched December 1998, all still trading) |
| Signal | Score = −std(daily return, 252 sessions); `top: 3`, equal weight |
| Cadence | monthly |
| Benchmark | Equal-weight nine sector ETFs, rebalanced monthly |
| Window | 2000-01-03 to 2026-11-30, the first month after a 252-session warm-up from Tiingo's first rows |
| Neighbours | 126- and 189-session volatility windows |
| Engine work | None |
| Data work | Tiingo backfill of the nine sectors from 1998 (about 9 requests). Alpaca action backfill for their pay-date lags. Decide how to treat XLF's 2016 real-estate spin-off, which Tiingo records as a cash dividend |

**What to expect.** This is the only candidate unrelated to the market's
direction. The low-volatility effect is well documented, but at sector level
it is weaker than among single stocks, and the strong run of technology after
2010 worked against it. The 2000 start gives it the second-best power. The
sector momentum test (hypothesis 2) used the same sectors from 2016, so the
owner and I have seen some of this data.

## Candidate C: turn of the month on SPY (`tom-spy`)

**Hypothesis.** Holding SPY only from the last trading day of each month
through the third trading day of the next, and T-bills otherwise, earns
positive alpha over holding SPY.

**Citation.** Josef Lakonishok and Seymour Smidt, "Are Seasonal Anomalies
Real? A Ninety-Year Perspective", *Review of Financial Studies* 1(4), 1988.
Earlier: Robert A. Ariel, "A Monthly Effect in Stock Returns", *Journal of
Financial Economics* 18(1), 1987.

| Field | Proposal |
| --- | --- |
| Universe | SPY |
| Signal | In on the last trading day of the month and the first three trading days of the next (Lakonishok and Smidt's window); out otherwise |
| Cadence | daily |
| Benchmark | SPY total return |
| Window | 1993-03-01 to 2026-11-30, from Tiingo's first SPY month |
| Neighbours | Windows of last day + first two days, and last two days + first three days |
| Engine work | A calendar field: trading day of the month, counted from each end. It is the same for every asset, so it works for all stocks |
| Data work | Tiingo SPY from 1993; DTB3 rates from 1993; a decision on how 1993–2010 single-source bars are labelled (already supported) |

**What to expect.** In the market about a fifth of the time, so beta is about
0.2. It trades about 24 round trips a year, so the cost stress test matters.
The effect is well known and later studies found it weaker after publication.
It has the best power here because its citation is old and SPY's history is
long.

## Not proposed, and why

- **Cross-asset relative momentum (top 2 of 6 by 12-month return).** A fourth
  trend rule after three failures; the citations that fit are mostly after
  2008.
- **Weekly short-term reversal on sectors.** Turnover would eat most of any
  edge at ETF level.
- **Anything needing non-price data** (valuations, yields, earnings). Mantik
  has no such source yet.

## Owner decisions, 2026-12-05

1. **Registered:** A as hypothesis 4 (`rp6-invvol63`), B as hypothesis 5
   (`lowvol-sector3`) and C as hypothesis 6 (`tom-spy`). Two slots stay in
   reserve.
2. **B, XLF's 2016 spin-off:** XLF's September 2016 distribution of XLRE
   shares is treated as the cash dividend Tiingo records, at Tiingo's amount.
   A holder could sell the XLRE shares, so treating their value as cash keeps
   XLF's total return right, and the benchmark holds XLF too.
3. **C, calendar field:** approved as engine work under Epic K. C is
   registered once the field exists, before any SPY bar from before 2006 is
   read.

These are owner decisions 18 to 20 in the
[decision engine evaluation](decision-engine-evaluation.md#owner-decisions-2026-12-03).

## Registration, 2026-12-05

A, B and C are entries 4, 5 and 6 of the
[programme registry](../reference/research-programme.md). Their text comes
from the design sections above and from this section, which records what those
sections leave open.

Both use `backtest-gate-v3` and the costs above, in a cash account, unlevered
and long only. Each recipe re-targets with `cadence: monthly` (#172), on the
first session of each calendar month, and holds in between. The registered
expressions compile for six and nine assets within the lookback and work
budgets.

### Hypothesis 4, `rp6-invvol63`

**Proposer:** agent (Claude, at the owner's request; approved by the owner on
2026-12-05).

**Citation date:** 2005-09-30. The white paper is dated September 2005. The
last day of that month is recorded, so the date is not earlier than
publication. The 2006 journal paper is also dated before the window.

| Name | Volatility window |
| --- | --- |
| `rp6-invvol63` (base) | 63 sessions |
| `rp6-invvol42` | 42 sessions |
| `rp6-invvol126` | 126 sessions |

Expression: score `div(1, std(return(close, 1), 63))`, gross 1, long only.

**Window `from-2008`:** The six ETFs' Tiingo history from 2006 is retained (K5
#160, K7 #162). The largest neighbour needs 127 sessions of warm-up. Scoring
covers 4,758 sessions.

**Benchmark weights:** equal weight across six has no exact decimal form, and
declared weights must sum to exactly 1 with at most 12 places. SPY, EFA, IEF
and VNQ carry 0.166666666667, and DBC and GLD carry 0.166666666666.

**Forward window plan:** The strategy trades monthly, so a 126-session window
gives about six decisions. Under the new forward assessment (owner decision
7), it would be scored on daily marked returns against an exposure-matched
benchmark. That is a consistency check, not a significance test. Sizing must
fit the incubation budget (J5 #166): six ETFs at unequal weights in a $125
sleeve may need fractional shares.

### Hypothesis 5, `lowvol-sector3`

**Proposer:** agent (Claude, at the owner's request; approved by the owner on
2026-12-05).

**Citation date:** 1991-06-30. The journal issue is dated Spring 1991. The
last day of that quarter is recorded, so the date is not earlier than
publication. The later support (Fall 2007) is dated after the window starts
and does not date the hypothesis.

| Name | Volatility window |
| --- | --- |
| `lowvol-sector3` (base) | 252 sessions |
| `lowvol-sector3-vol126` | 126 sessions |
| `lowvol-sector3-vol189` | 189 sessions |

Expression: score `mul(−1, std(return(close, 1), 252))`, `top: 3`, gross 1,
long only. Ranking uses the raw score, so the three least volatile sectors are
held at one third each.

**Window `from-2000`:** The nine sector ETFs' Tiingo history from 1998 is
retained, with Alpaca action records for their pay-date lags. XLF's 2016 XLRE
distribution counts as the cash dividend Tiingo records (owner decision 19).
Scoring covers 6,768 sessions.

**Open:** The volatility of 252 one-session returns needs 253 closes, so the
warm-up is 253 sessions. 1999 has 252 sessions, so at least one retained
session from December 1998 is needed. Without it the run refuses instead of
moving the first scored session.

**Benchmark weights:** XLB carries 0.111111111112 and the other eight carry
0.111111111111, for the same reason as hypothesis 4.

**Forward window plan:** The strategy trades monthly, so a 126-session window
gives about six decisions. Under the new forward assessment (owner decision
7), it would be scored on daily marked returns against an exposure-matched
benchmark. That is a consistency check, not a significance test. Sizing must
fit the incubation budget (J5 #166): three ETFs at one third of a $125 sleeve
each may need fractional shares.

### Hypothesis 6, `tom-spy`

**Proposer:** agent (Claude, at the owner's request; approved by the owner on
2026-12-05).

**Citation date:** 1988-12-31. The journal issue is dated 1988; Oxford
Academic lists volume 1, issue 4 as October 1988. The last day of 1988 is
recorded, so the date is not earlier than publication. Ariel's 1987 paper is
earlier still.

| Name | Held sessions |
| --- | --- |
| `tom-spy` (base) | last day + first three days |
| `tom-spy-last1-first2` | last day + first two days |
| `tom-spy-last2-first3` | last two days + first three days |

Expression, base: score `where(lt(next_session(trading_day_of_month_from_end),
1.5), 1, where(lt(next_session(trading_day_of_month), 3.5), 1, 0))`, gross 1,
long only, re-targeted daily. The neighbours replace 1.5 and 3.5 with their
own counts plus one half. `next_session` (#187) is the session at whose open
the decision fills, counted from either end of its month on the exchange
calendar. SPY is held through the listed sessions, from the open of the
first to the open of the session after the last (see Open), and the book is
in T-bills otherwise. Benchmark: SPY alone at weight 1, bought and held.

**Window `from-1993`:** Tiingo's SPY rows and DTB3 rates from 1993 are
retained, with the bars before 2011 labelled single-source. The recipes need
one session of warm-up, so scoring starts on 1993-03-01 and covers 8,497
sessions. `backtest.DeclaredPower` on those sessions gives 0.2249 at an
appraisal ratio of 0.3, 0.6575 at 0.5 and 0.9995 at 1.0. The power table
above shows 23% at 0.3 because it rounds the window to 33.8 years.

**Open:**

- The engine fills at the open, so each window earns SPY's move from the open
  of the month's last trading day to the open of the fourth trading day of the
  next, not Lakonishok and Smidt's close of the second-to-last day to the
  close of the third. Both cover the trading hours of the same four sessions
  and the three nights between them; the engine leaves out the night before
  the last day and adds the night after the third (#187).
- The calendar counts an unscheduled closure only from its own date (#187).
  In October 2012 (Hurricane Sandy) all three recipes miss the month's last
  session, and the last-two-days neighbour also misses October 26; in April
  1994 (President Nixon's funeral) that neighbour misses April 28.
- Owner decision 16 accepts Tiingo alone for 2006-12-29 to 2010-12-31. The
  same acceptance and single-source label are needed for SPY from 1993 before
  this window runs.
- "What to expect" above says about 24 round trips a year. A round trip is
  one buy and one sell, so the rule makes about 12 round trips (24 trades) a
  year. The design is unchanged.

**Forward window plan:** The strategy holds SPY over four sessions at each
turn of the month, so a 126-session window gives about six windows: about 24
sessions in SPY and six round trips. Under the new forward assessment (owner
decision 7), it would be scored on daily marked returns against an
exposure-matched benchmark. That is a consistency check, not a significance
test. Sizing must fit the incubation budget (J5 #166): a $125 sleeve fully in
SPY needs fractional shares.

## What this does not claim

This is a design, not evidence. Nothing here says any strategy is profitable
or will pass.
