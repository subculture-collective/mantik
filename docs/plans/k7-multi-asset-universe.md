# K7: multi-asset ETF universe rule

**Status: declared on 2026-12-04 for #162, before any bar for this backfill was
requested.** This note fixes which assets are retained. It is not a strategy, a
result or a registration. Programme hypothesis 3
([multi-asset trend filter](k-h3-multi-asset-trend.md)) uses five of its six
members.

## Rule

The set holds one US-listed ETF for each of these asset-class sleeves:

1. US large-cap equity.
2. Developed international equity, excluding the US and Canada.
3. Intermediate US Treasuries.
4. US real estate investment trusts.
5. Broad commodities.
6. Gold.

A fund is eligible only if it has traded since before 2016, preferably since
2006 or earlier, and still trades. It must cover its sleeve broadly: no
single-country, single-sector, leveraged or inverse fund. Where hypothesis 3
already names a fund for a sleeve, that fund is the member.

## Members

| Symbol | Sleeve | Launched | Why this fund |
| --- | --- | --- | --- |
| SPY | US large-cap equity | January 1993 | Named by hypothesis 3. The oldest US ETF. |
| EFA | Developed international equity | August 2001 | Named by hypothesis 3. |
| IEF | 7–10 year US Treasuries (bonds) | July 2002 | Named by hypothesis 3. |
| VNQ | US REITs | September 2004 | Named by hypothesis 3. |
| DBC | Broad commodities | February 2006 | Named by hypothesis 3. The youngest member. |
| GLD | Gold | November 2004 | Fills the gold sleeve #162 asks for. A physically backed trust with a long record. |

Launch months are from commonly published fund records and are not verified
against a retained source here. The backfill's coverage report checks only the
period from 2016.

## Why the set is this small

Each added asset adds data to verify, corporate actions that can refuse a gate
and room to choose assets after seeing results. Six members cover the sleeves
the issue names (equity, bond, gold and international) and everything
hypothesis 3 needs.

Not included: emerging-market equity (such as EEM), long Treasuries (TLT),
aggregate or corporate bonds (AGG, LQD) and US small caps (IWM). Nothing
registered needs them. Adding a member needs an amendment to this note,
committed before that fund's bars are read for the new purpose.

## Survivorship and hindsight

This set is **possibly survivor-biased**, and gate declarations must keep
saying so.

- The members were chosen in December 2026 from funds known to still trade and
  to be large and liquid. A fund that closed since 2006 could not be chosen.
- All six traded before the earliest window the programme declares
  (2008-01-02), so no member joins or leaves inside a window. That removes
  entry and exit effects within the set, not the hindsight in picking it.
- The choice of sleeves, and of a fund within each sleeve, is informed by
  knowing how these asset classes have since behaved. Gold and commodities are
  included with that knowledge.
- DBC and GLD are not ordinary 1940 Act funds: DBC is a futures pool and GLD a
  grantor trust. Their returns include roll and storage effects of those
  structures.
- Results on this set say nothing about funds an investor might have picked
  instead.

## What was read before this rule

No bar for EFA, IEF, VNQ, DBC or GLD was read to write this note. SPY bars have
been retained and used by earlier experiments (#108), so SPY is not untouched
data. The hypothesis 3 note already fixed five of the six members.

## Retention

Raw daily SIP bars from 2016-01-01 and corporate-action pages for the six
symbols are retained privately, outside Git, through
[`bars-backfill`](../reference/daily-backfill.md). Retaining them is not
evidence of coverage before 2016, of historical publication time or of any
strategy's performance. Pre-2016 history is #159 and #160.

## Retained coverage, observed 2026-12-04

Added after the rule above and after the backfill. Counts and dates only; no
strategy, gate, backtest or signal ran on these bars, and no return, trend or
average was computed from them. The report and the data are private.

**Bars: complete.** Each of the six symbols has 2,746 first-revision daily bars,
one for every session of Alpaca's calendar from 2016-01-04 to 2026-12-03.

**Action pages: retained.** 129 process-date windows cover 2016-01-01 to
2026-12-03 without a break, and all 129 page chains terminate. They hold 242
records, all cash dividends.

**Action coverage: complete from 2016, with assumed pay dates.** Alpaca lists
88 dividends with ex-dates from 2016-02-01 to 2019-12-23 without a payable
date. On those records the process date equals the ex-date; on all 154 later
records it equals the payable date, days or weeks after the ex-date, so the
process date cannot stand in for it. Before #182, `backtest.GateActions`
refused any calendar starting before 2019-12-24. Re-checked on 2026-12-05 with
the owner-approved pay-date rule `ex-date-median-pay-lag-v1` (#182), the action
review is complete for 2016-01-04 to 2026-11-30 (2,743 sessions) for all six
symbols, with no refused record and no uncovered session.

| Symbol | Dividends in calendar | Assumed pay dates | Ex-dates assumed | Median lag (sessions) | From records |
| --- | --- | --- | --- | --- | --- |
| SPY | 41 | 14 | 2016-06-17 to 2019-12-20 | 29 | 27 |
| EFA | 22 | 8 | 2016-06-22 to 2019-12-16 | 4 | 14 |
| IEF | 129 | 47 | 2016-02-01 to 2019-12-19 | 4 | 82 |
| VNQ | 43 | 16 | 2016-03-21 to 2019-12-18 | 3 | 27 |
| DBC | 7 | 3 | 2018-12-24 to 2019-12-23 | 4 | 4 |
| GLD | 0 | 0 | none | none | 0 |

The assumed dates set only when the cash arrives in a run, never the amount.
They are an assumption, not provider facts.

**Gaps the gate does not detect.** Complete page chains do not show that the
provider listed every action. Judged from each fund's payment pattern:

- SPY has no record for March 2016 or June 2018, and IEF none for August 2016.
- DBC has records on both 2018-12-24 and 2018-12-26 with the same rate, which
  looks like one distribution listed twice.
- IEF has no record for early December 2026. Pages are queried by process date,
  so a dividend paid after the last window is missing even when its ex-date is
  earlier. Use these pages for calendars ending by 2026-11-30.

Tiingo's pre-2016 backfill (#160) will cross-check these dividends; the three
suspected gaps above are listed there.

With the pay-date rule, these pages pass action coverage for hypothesis 3's
2016 fallback window. Its 2008 window still needs data from before 2016 (#159,
#160). Passing coverage says nothing about any strategy's results.
