# Research programme registry

A research programme is a fixed budget of hypotheses tested under one gate
policy. The first programme, `k8-2026-12`, follows owner decisions 5 and 9 of
2026-12-03: K = 8 hypotheses, counting the two already run, under
`backtest-gate-v3`. Each test runs at 0.05/8.

The registry is [`internal/programme/k8.json`](../../internal/programme/k8.json),
built into the binary. It records nothing about returns. It does not say any
hypothesis is profitable or will pass.

## What the registry fixes

When the programme is registered:

- **Programme**: name, K, the single search family (`k8-2026-12`), the policy,
  the Newey-West lag (5), the cash series and the daily return bound. Every
  run uses this family. An entry cannot choose another one. The cash series
  was FRED's `DTB3` until registry version 5, which moved it to the Federal
  Reserve Board's H.15 3-month bill rate, `RIFSGFSM03_N.B` (owner decision 25,
  [#198](https://github.com/subculture-collective/mantik/issues/198)).
  Hypotheses 3 to 6 ran with `DTB3` and stay as recorded.

For each hypothesis, before any of its data is read:

- the statement, citation and the citation's date with its basis;
- the proposer: `owner`, `agent` or `model`, with the model when known;
- the universe rule and its symbols, the signal, weights, cadence and benchmark;
- the neighbours, base first, and one expression recipe for each;
- the policy, the test window text, the forward window plan and open questions;
- one or more executable windows, each with its planned scored sessions and
  the power computed from them with `backtest.DeclaredPower`.

A test pins the SHA-256 of the programme header and of every entry. Changing
a registered entry fails `make verify`. Adding a hypothesis adds a pin and
raises the registry version. Each run records the registry version and the
entry digest it used.

Validation also checks what the gate would refuse: each entry's benchmark
(1 to 32 components, weights summing to 1, a `monthly` or `none` rebalance),
its recipes, and the citation rule below for every window. A recipe that reads
option chains is refused, because a run input cannot supply them.

An entry with a `hold` may not run, and its recipes, benchmark and citation are
not checked. The hold states the reason. It is not part of the entry's digest,
so lifting it leaves the frozen hypothesis unchanged.

Entries that ran before the registry existed are **spent**. They record their
gate, family, policy, date and result, count toward K and never run again.

## Current entries

| # | Name | State | Policy |
| --- | --- | --- | --- |
| 1 | `j3-spy-tsmom` | spent 2026-12-01, failed | `backtest-gate-v1` |
| 2 | `j3-sector-mom` | spent 2026-12-02, failed | `backtest-gate-v2` |
| 3 | `trend5-sma210` | ran 2026-12-05, failed (alpha t 0.730 against 2.4977; [#164](https://github.com/subculture-collective/mantik/issues/164#issuecomment-7441307397)) | `backtest-gate-v3` |
| 4 | `rp6-invvol63` | ran 2026-12-06, failed (alpha t 1.157 against 2.4977; [#164](https://github.com/subculture-collective/mantik/issues/164#issuecomment-7452015206)) | `backtest-gate-v3` |
| 5 | `lowvol-sector3` | ran 2026-12-06, failed (alpha t 1.171 against 2.4977; [#164](https://github.com/subculture-collective/mantik/issues/164#issuecomment-7452015206)) | `backtest-gate-v3` |
| 6 | `tom-spy` | ran 2026-12-06, failed (alpha t −0.173 against 2.4977; also `cost_stress` and `neighbour_sensitivity`; [#164](https://github.com/subculture-collective/mantik/issues/164#issuecomment-7452015206)) | `backtest-gate-v3` |
| 7 | `cpi-filter-spy` | ran 2026-12-06, failed (alpha t 1.984 against 2.4977; [#164](https://github.com/subculture-collective/mantik/issues/164#issuecomment-7466181753)) | `backtest-gate-v3` |
| 8 | `tbill-filter-spy` | ran 2026-12-06, failed (alpha t −0.889 against 2.4977; also `cost_stress` and `neighbour_sensitivity`; [#164](https://github.com/subculture-collective/mantik/issues/164#issuecomment-7466181753)) | `backtest-gate-v3` |

Slots 7 and 8 hold hypotheses that use information beyond prices (owner
decision 21). The owner approved `cpi-filter-spy` (7) and `tbill-filter-spy`
(8) on 2026-12-06 (decision 24). All eight slots are registered. Budget from
the registry file: 8 registered, 0 unregistered, 2 spent before the registry;
the runs of hypotheses 3 to 8 are recorded in the database, not the file.

**Programme result (2026-12-06): K = 8 is spent with no pass.** Every
hypothesis ran once and failed. Under decision 5b, 1.0's natural window (#28)
may run with nothing admitted, and that is reported.

Hypothesis 3 is imported from
[its plan note](../plans/k-h3-multi-asset-trend.md); a test checks that its
text fields appear in the note word for word. Its citation is the Spring 2007
journal issue, recorded as 2007-06-30, the last day of that quarter. The SSRN
posting date is still unchecked and stays an open question.

Hypothesis 3 has two windows. `from-2008` scores from 2008-01-02 and needs
pre-2016 history. `from-2016` applies only if K4 records that no usable free
source exists. Both use a 252-session warm-up, the largest of the three
neighbours, because the gate scores every neighbour on the same sessions. In
the 2016 window that puts the first scored session at 2017-01-03 on the
2,743-session calendar, not after the 210 sessions the note mentions.

Hypotheses 4 and 5 are imported from
[the candidates note](../plans/k-candidates-h4-h6.md). Its design sections
hold the owner-approved designs; its registration section records the
proposer, citation dates, neighbour names, window conditions, benchmark
weights and forward plans. A test checks every text field against the note
word for word, checks each recipe's expression and weights on synthetic bars,
and recomputes the note's power table.

| # | Recipe (base) | Window | Warm-up | Power at 0.3 / 1.0 |
| --- | --- | --- | --- | --- |
| 4 | `div(1, std(return(close, 1), 63))`, normalised to gross 1.0, monthly, six assets | `from-2008`: 2008-01-02 to 2026-11-30, 4,758 sessions | 127 | 0.1162 / 0.9677 |
| 5 | `mul(−1, std(return(close, 1), 252))`, `top: 3`, monthly, nine sectors | `from-2000`: 2000-01-03 to 2026-11-30, 6,768 sessions | 253 | 0.1728 / 0.9964 |

Hypothesis 4's citation is dated 2005-09-30 (the September 2005 white paper)
and hypothesis 5's 1991-06-30 (the Spring 1991 journal issue); both precede
their windows. Both benchmarks are equal weight to 12 decimal places: a
declared weight carries at most 12 places and the weights must sum to exactly
1, so 1/6 and 1/9 are rounded, with the remainder on the first components.
Hypothesis 5 needs the nine sectors' Tiingo history from December 1998: its
253-session warm-up does not fit in 1999's 252 sessions.

Hypothesis 6 is imported from the same note in the same way, after the
engine gained the `next_session` calendar field (#187). Its recipes hold SPY
at weight 1 when the session the decision fills in is one they name, and
nothing otherwise, re-targeting daily. Its benchmark is SPY alone, bought and
held. A test also checks, on a synthetic 2026 calendar, which sessions each
recipe holds.

| # | Recipe | Held sessions | Window | Warm-up | Power at 0.3 / 1.0 |
| --- | --- | --- | --- | --- | --- |
| 6 | `tom-spy` (base) | last + first three | `from-1993`: 1993-03-01 to 2026-11-30, 8,497 sessions | 1 | 0.2249 / 0.9995 |
| | `tom-spy-last1-first2` | last + first two | same | | |
| | `tom-spy-last2-first3` | last two + first three | same | | |

Its citation is dated 1988-12-31, the end of the year of Lakonishok and
Smidt's issue. The engine fills at the open, so each window earns SPY's move
from the open of the month's last session to the open of the next month's
fourth, not Lakonishok and Smidt's close of the second-to-last session to the
close of the third; see
[which returns a position earns](strategy-specs.md#which-returns-a-position-earns).
SPY's Tiingo rows from 1993 and the cash rates are retained
([#192](https://github.com/subculture-collective/mantik/issues/192)). The
owner's approval of candidate C on 2026-12-05 covered that download with
single-source labelling, so the bars before 2011 carry the label as the
2006–2010 bars do under owner decision 16. Its run must check SPY's
buy-and-hold tracking before it claims the slot.

Hypothesis 7 is imported from
[the candidates note for slots 7 and 8](../plans/k-candidates-h7-h8.md) in the
same way. It reads CPI (`PCPI`) from the Philadelphia Fed's real-time data set
through the `macro` op (#200), in the one vintage known at each decision under
`philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`. It holds SPY at weight 1
unless 12-month inflation is above its value 12 months earlier (6 or 18 for
the neighbours), and re-targets monthly. Its benchmark is SPY alone, bought and held. A test also
checks, on synthetic vintages that lack one month, when each recipe holds SPY.

| # | Recipe | Inflation compared with | Window | Warm-up | Power at 0.3 / 1.0 |
| --- | --- | --- | --- | --- | --- |
| 7 | `cpi-filter-spy` (base) | 12 months earlier | `from-1998`: 1998-12-01 to 2026-11-30, 7,042 sessions | 1 | 0.1809 / 0.9974 |
| | `cpi-filter-spy-lag6` | 6 months earlier | same | | |
| | `cpi-filter-spy-lag18` | 18 months earlier | same | | |

Its citation is dated 1977-11-30, the end of the month of Fama and Schwert's
issue. A macro-only expression adds no bar warm-up. The first scored decision,
on 1998-12-01, reads the first `PCPI` vintage, 1998:M11. The `PCPI` workbook
is retained only after registration, under #199's `rtdsm-fetch`. BLS published
no CPI for October 2025; the note records how a missing month is handled.

Hypothesis 8 is imported from the same note in the same way, after strategies
could read the cash-rate series through the `cash_rate` op
([#205](https://github.com/subculture-collective/mantik/issues/205)). Its
registration also moved the programme's cash series to the Board's H.15
(registry version 5), so the rule reads the series the gate pays on idle
cash. It holds SPY at weight 1 unless the newest known 3-month bill rate is
above its mean over the latest 252 observations (126 or 189 for the
neighbours), and re-targets monthly. Its benchmark is SPY alone, bought and
held. A test also checks, on a synthetic rate series with gaps, when each
recipe holds SPY and that the base recipe refuses a decision before 252 rates
are known.

| # | Recipe | Mean over | Window | Warm-up | Power at 0.3 / 1.0 |
| --- | --- | --- | --- | --- | --- |
| 8 | `tbill-filter-spy` (base) | 252 observations | `from-1994`: 1994-01-03 to 2026-11-30, 8,283 sessions | 1 | 0.2184 / 0.9994 |
| | `tbill-filter-spy-mean126` | 126 observations | same | | |
| | `tbill-filter-spy-mean189` | 189 observations | same | | |

Its citation is dated 1989-12-31, the end of the month of Breen, Glosten and
Jagannathan's issue. A `cash_rate`-only expression adds no bar warm-up; the
gate keeps enough rates before the first decision for the longest mean. The
Board's rates are retained only after registration.

## Model and agent hypotheses

Owner decision 9: a hypothesis proposed by an agent or a model may use
historical data only when it cites a publication dated before the window's
first scored session. `programme --action run` refuses it otherwise, before
reading any bar. An owner's hypothesis needs no citation date.

## Commands

Show the registry, its budget and its digests. With a database, it also shows
the runs recorded so far:

```sh
mise exec -- go run ./cmd/mantik programme --action show
mise exec -- go run ./cmd/mantik programme --action show --hypothesis trend5-sma210 --database-env MANTIK_GATE_DATABASE_URL
```

A second programme, `k4-2026-12` (K=4: cross-sectional momentum, covered-call
hold, a hedged momentum/reversal pair, and cross-sectional low volatility;
see `docs/plans/k2-candidates.md`), is selected explicitly. All four entries
are on hold since 2026-12-11, because the gate cannot run any of them; the
registry gives each entry's reason. No slot is spent.

A third programme, `k4r-2026-12` (K=4), tests the same four ideas in forms the
gate can run: three on country funds and one on a covered-call fund. See
[its plan](../plans/k4r-candidates.md).

**Programme result so far (2026-12-11):** `covered-call-fund`,
`country-momentum` and `country-lowvol` each ran once and failed (alpha t
−1.666, −0.806 and −0.079 against 2.2414;
[#304](https://github.com/subculture-collective/mantik/issues/304)).
`country-long-short` has not run: a margin plan cannot fit the $100
incubation budget, and the owner decides whether to run it with more capital
or close its slot.

```sh
mise exec -- go run ./cmd/mantik programme --action show --programme k4-2026-12
```

Run one hypothesis once:

```sh
mise exec -- go run ./cmd/mantik programme --action run --input /path/to/run.json --database-env MANTIK_GATE_DATABASE_URL --bars-database-env MANTIK_BACKFILL_DATABASE_URL --actions-journal /path/to/alpaca-journal
```

The run input holds only data facts, never hypothesis settings:

| Field | Meaning |
| --- | --- |
| `hypothesis`, `window` | The registered entry and one of its windows |
| `as_of` | Read clock for retained bars, actions and cash rates |
| `publication_rule` | The reviewed rule for the retained bars |
| `calendar` | Exchange session dates covering the window and its warm-up |
| `asset_ids` | Each registered symbol's retained asset ID |
| `balance` | Gate capital |
| `minimum` | Each candidate's minimum trade plan |

The command:

1. refuses a spent, held, unregistered or already-run hypothesis, and an agent
   or model hypothesis without an earlier citation;
2. reads the retained bars, checks each asset still carries its registered
   symbol, and picks the window's sessions from the calendar;
3. builds the `backtest-gate-v3` walk-forward input from the registry and runs
   the same computed source review as
   [`strategy-gate --action walk-forward`](portfolio-gates-and-risk.md#walk-forward-from-retained-backfill-bars);
4. claims the run in `mantik_programme_runs`, then declares the gate, runs
   every attempt and evaluates it;
5. records the decision status, or `error` with the reason.

A refused source review records nothing, so the hypothesis can run after the
data is fixed. Once claimed, the slot is spent: a second run of the same
hypothesis is refused, whatever its window or input, and a failed run or
evaluation stays recorded as `error`. Claims and outcomes cannot be changed or
deleted.

The gate and experiment ID is `<programme>-<hypothesis>`, for example
`k8-2026-12-trend5-sma210`.
