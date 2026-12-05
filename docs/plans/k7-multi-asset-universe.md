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
