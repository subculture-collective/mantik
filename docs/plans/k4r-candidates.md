# Programme 3 candidates (`k4r-2026-12`)

Registered 2026-12-11 at the owner's request to test every idea. The four
entries of [`k4-2026-12`](k2-candidates.md) cannot run, so each one here tests
the same idea in a form the gate can run. The executable entries are
[`internal/programme/k4r.json`](../../internal/programme/k4r.json), frozen
before any of their data was read.

This is a new budget of four tests at 0.05/4, so a pass needs an alpha t of at
least 2.2414. Counting `k8-2026-12`, twelve ideas have now been tried. A pass
here is weaker evidence than its own t suggests.

| Entry | Replaces | Test | Window |
| --- | --- | --- | --- |
| `country-momentum` | `xs-momentum` | Hold the four country funds that rose most over the past year | 2000-01-03 to 2026-11-30, 6,768 sessions |
| `covered-call-fund` | `covered-call-spy` | Hold PBP, a fund that owns the S&P 500 and sells calls on it, against SPY | 2010-06-01 to 2026-11-30, 4,151 sessions |
| `country-long-short` | `hedged-pair` | Buy funds that rose over the year but fell last month; short the opposite in equal size | 2000-01-03 to 2026-11-30, 6,768 sessions |
| `country-lowvol` | `xs-lowvol` | Hold the four calmest country funds | 2000-01-03 to 2026-11-30, 6,768 sessions |

## Why country funds

The held entries pick among 100 of today's large US companies. A test on that
list favours companies that did well, and no free source gives the prices of
the ones that failed. The 17 country funds launched together in March 1996 and
all still trade, so the list favours no survivor. Two things are lost: 17
names instead of 100, and no claim about single stocks.

`covered-call-fund` was first registered from 2008-01-02. The gate refused that
window before reading any return, because Tiingo has no PBP row for 2010-05-06.
Its window was moved past that day before it ran.

The first run of `country-momentum` stopped at the gate's benchmark self-check,
before it claimed its test or any strategy ran. Over 28 years the dividends
that wait for payment moved the hold of EWD, which paid out 18% of its price in
August 2000, further from its reference than the check allowed. The check now
[leaves that wait out](../reference/portfolio-gates-and-risk.md).

The second run of the country entries stopped before claiming, at the
incubation budget. Their run inputs listed one whole share of each of the 17
funds, and that plan cost more than 5% of the $2,000 gate capital. Alpaca
trades all 17 in fractions, so the inputs now list, for each fund, the
smallest fraction worth at least $1, and the long-only plans fit.

## Results

Each entry runs once. A run that stops before it claims its slot spends
nothing. The full report, with the private evidence digests, is
[#304](https://github.com/subculture-collective/mantik/issues/304).

| Entry | Result |
| --- | --- |
| `covered-call-fund` | Ran 2026-12-11, failed: alpha t −1.666 against 2.2414, about −2.4% a year with a beta of 0.64. Also failed the stress-cost and neighbour checks. |
| `country-momentum` | Ran 2026-12-11, failed: alpha t −0.806 against 2.2414, about −1.1% a year with a beta of 0.95. Also failed the stress-cost and neighbour checks. |
| `country-lowvol` | Ran 2026-12-11, failed: alpha t −0.079 against 2.2414, about −0.1% a year with a beta of 0.80. Also failed the stress-cost and neighbour checks. |
| `country-long-short` | Ran 2026-12-12 with $100,000 declared, failed: alpha t −4.086 against 2.2414, about −4.0% a year with a beta of −0.01. Also failed the stress-cost and neighbour checks. |

`country-long-short` could not fit the incubation budget of the $2,000 gate
capital. It shorts, so it needs a margin account, and Mantik, like Alpaca,
treats a margin account with less than $2,000 of equity as a cash account. The
gate capital is a run input, not part of the frozen entry, so at the owner's
request the run declared $100,000, the paper account's cash. Its smallest plan
was one share short of each fund, $2,017.

It lost steadily rather than missing the bar by chance: its alpha t of −4.086
is significant in the wrong direction, and only 4 of its 27 calendar years
(2010, 2012, 2013 and 2023) had a positive alpha. Both neighbours lost too
(about −4.4% and −3.0% a year). The costs include the assumed 3% a year to
borrow and 8% on margin below. Even a pass could not have traded as
registered: on 2026-12-11 Alpaca would not short 10 of the 17 funds (EWA, EWD,
EWG, EWH, EWI, EWK, EWN, EWO, EWQ, EWU).

All four entries have now run and failed, so the programme's budget is spent.

## Assumptions

- Trades cost 1 bp in fees and 10 bps in slippage, twice that under stress.
  Country funds traded thinly in the early 2000s, so real costs may have been
  higher.
- `country-long-short` pays 3% a year to borrow any fund and 8% on margin.
  Neither is a broker's quote. It also shorts fractions of a share, which
  Alpaca does not allow.
- `covered-call-fund` tests the fund, whose returns include its fee, not
  Mantik's own option recipe.
