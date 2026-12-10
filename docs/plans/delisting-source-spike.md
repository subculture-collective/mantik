# Delisting-return source with availability clocks (Epic L spike #255)

**Decision recorded 2026-12-09. No ingestion code in this spike.**

## Question

Which available source provides delisting dates and delisting returns with
point-in-time availability clocks (no look-ahead), and what
coverage/licence limits apply?

## Why it matters

Gate coverage today needs a bar on every session, which admits survivors
only. A stock cross-section gated honestly needs (a) membership intervals
and (b) a delisting return applied once when a member leaves, known only
at its availability clock. The PIT universe (#89) computes membership from
prior bars and labels every report `possibly_survivor_biased: true`
(`docs/reference/stock-universe.md`); it deliberately adds no delisting
source.

## Candidates examined (against repo evidence, no new purchases)

| Source | Delisting dates | Delisting returns | Availability clocks | Verdict |
| --- | --- | --- | --- | --- |
| Alpaca assets (active/inactive lists) | Incomplete: the inactive list omits some delisted companies (recorded 2026-11-15: 19,150 inactive of 33,556 assets incl. TXSE); no historical listing/delisting dates exposed (`internal/alpaca/assets.go`) | No: bars end at delisting (TWTR verified to 2022-10-27 with clamped end); no terminal return field | Asset list is a today snapshot; bars carry publication clocks but no delisting event clock | **Reject as the delisting source.** Usable only as today's reference catalogue, already labelled survivor-biased. |
| Tiingo end-of-day (chosen gate source, decision 15) | Metadata gives start/end dates per ticker; end date is not distinguished as delisting vs coverage end | No terminal-return field; adjusted series follows CRSP method for splits/dividends but a delisted symbol's final return beyond its last close is not supplied | Publication rule `tiingo-eod-daily-2015-ny-v1` (20:15 NY) covers bars; no delisting-event availability clock | **Reject for delisting returns.** Remains the bar/action source. |
| DoltHub `post-no-preference/stocks` | No delisting table found in the pre-2016 evaluation; prices start 2011 | No | No event clocks | **Reject.** |
| CRSP / Compustat (the canonical academic source) | Yes (dlstdate, dlret) | Yes (dlret, with -30% convention etc.) | Academic vintages, not a live availability feed | **Not available** without a paid licence/institutional access; no such account exists in this programme (owner decision needed, out of spike scope). |
| Exchange/listing feeds (NASDAQ Trader symbol directory files) | Listing/delisting files exist for current symbols; historical delisted files are partial and undocumented for returns | No returns | File publication clocks undocumented | **Reject** on returns + clocks. |

## Decision

**No acceptable free source with point-in-time delisting returns exists
today, so #261 (PIT membership with delisting returns in gate coverage) is
scoped out until one appears.** Concretely:

1. Gate datasets keep today's contract: membership from prior bars,
   `possibly_survivor_biased: true`, and cross-sections labelled
   survivor-biased. Nothing in #261 may claim otherwise.
2. If the owner later obtains CRSP (or equivalent) access, #261's retained
   shape is fixed now: per-member `(asset_id, join_date, leave_date,
   leave_known_at, delisting_return)` rows, applied once at `leave_known_at`
   in the gate's session loop, with missing returns reported unavailable
   rather than invented (consistent with the #259 earnings pattern).
3. Alpaca inactive-list discovery stays out of the gate path; it may only
   ever label a catalogue as incomplete, never as membership truth.

Revisit trigger: an owner-approved paid source, or a free source publishing
both delisting returns and event availability clocks with a licence that
permits private storage (the test Tiingo passed in decision 14).
