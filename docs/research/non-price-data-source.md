# Non-price data source (#195)

**Status: proposed, awaiting the owner. Observed 2026-12-06 (New York).** No
signal was computed, no retained bar or database was read, and no value was
compared with a return or price. Pages were read for terms and metadata. A few
series pages showed their latest value in the fetch summary; none was used.
No account or key was created, and no request carried a name or email.

## Short answer

No source is clearly usable today. Each has one blocker only the owner can
settle.

- **FRED and ALFRED** give the best publication dates (vintages), but FRED's
  legal page prohibits storing, caching or archiving its content without the
  Bank's written consent, and the API needs a key. See [FRED](#fred-and-alfred).
  Mantik already stores DTB3 from FRED, so this also needs a look.
- **SEC EDGAR** has exact filing dates, no key and an open reuse statement, but
  needs a User-Agent with contact details and, for index-level use, historical
  index membership that is not free. See [EDGAR](#sec-edgar-xbrl).
- **Shiller's monthly data** has no stated licence, monthly averages, revised
  earnings and no first-release values. It does not meet the issue's
  first-publication requirement. See [Shiller](#shillers-monthly-s-p-500-data).

Recommendation: ask the owner to decide the FRED licence question first. If
FRED consent or acceptance is given, use ALFRED vintages for a few
revised economic series under the rule proposed below. If not, the fallback is
the EDGAR route (owner supplies a contact address), or the options in
issue #195's last outcome item. I did not find a free source that clearly beats
these (see [Other sources](#other-sources)).

## Comparison

| | FRED / ALFRED | SEC EDGAR XBRL | Shiller monthly file |
| --- | --- | --- | --- |
| First publication known | Yes for vintages (ALFRED). Daily market series: only an update time, not a vintage | Yes: `filed` date per fact (unverified, see below) | No |
| Start vs 2006-12-29 | Series-dependent; not checked per series | XBRL facts begin about 2009 (unverified), after the window start | Monthly from 1871 (page says) |
| Licence for private storage | Prohibited without written consent (quoted below) | "free to access and reuse" (quoted below) | None stated; disclaimer only |
| Rate limit | Unpublished; "may be set ... at any time" | 10 requests per second | None stated |
| Key or account | API key required; keyless vintage access not shown | None, but a declared User-Agent | None |
| Verdict | Best data, licence blocks | Usable only with owner contact and membership data | Not usable for point-in-time |

## FRED and ALFRED

### Keys and vintages

Checked 2026-12-06.

- The API page for `series/observations` lists `api_key` as "32 character
  alpha-numeric lowercase string, required"
  (<https://fred.stlouisfed.org/docs/api/fred/series_observations.html>). The
  `series/vintagedates` page says the same.
- Vintages come from `realtime_start`, `realtime_end`, `vintage_dates` and
  `output_type`. `output_type=4` returns the initial release only. CSV output
  comes as a zip with a README. One request holds at most 1,000 vintage dates
  for most series in CSV, and 450 for daily series with `output_type=2`.
- The legal page says "In order to use the FRED® API, you must have register
  for an API Key." (<https://fred.stlouisfed.org/legal/>). Only the owner may
  create the account.
- **Keyless vintage access is not shown.** The keyless graph CSV
  (`/graph/fredgraph.csv`) that `internal/marketdata/fred.go` uses is not
  documented to take a vintage parameter. A web search found nothing confirming
  one. I tried three graph-CSV requests with a generic client name, including
  plain DTB3 over HTTP/1.1 and one ALFRED graph URL. All timed out or reset from
  this host, so the endpoint's current behaviour, with or without vintage
  parameters, is **unverified**. ALFRED's website offers a manual download form
  (its help points to "Download Data Help"); I did not use it.
- The only vintage start seen in documentation is the example series GNPCA,
  whose first vintage returned is 1958-12-21. How far back vintages go for
  UNRATE, PAYEMS, INDPRO or CPIAUCSL is **unverified**: reading it needs the
  key, and I did not make one.

### Licence

The legal page, section "Prohibitions for FRED® Services and FRED® Content",
opens with "You may not, without the Bank's prior written consent" and lists
"Store, cache, or archive any portion of the FRED® Services or FRED® Content".
It also bars incorporating FRED content into "any database, compilation,
archive, cache, or other medium". The API terms repeat the storage bar. The
only exception the page states is the Bank's written consent: no carve-out for
personal use or public-domain data was found. The page also says FRED serves
"the public for non-commercial, educational, and personal uses" and that "Data
series available through the FRED® API, may be owned by third parties and
subject to copyright restrictions."
Source: <https://fred.stlouisfed.org/legal/>, read 2026-12-06 through a fetch
summary, so the exact full wording should be read by the owner.

Mantik already retains FRED's DTB3 (`internal/marketdata/fred.go`). Under this
reading that retention also needs consent. This is a finding for the owner, not
a change I made.

### Third-party and limited series

Series pages checked 2026-12-06:

- **BAMLH0A0HYM2** (ICE BofA high yield spread): "Copyright, 2023, ICE Data
  Indices. Reproduction of this data in any form is prohibited except with the
  prior written permission of ICE Data Indices." Notes also say that from April
  2026 the series holds only 3 years, so it cannot cover 2006 onward.
- **BAA10Y** (Moody's Baa minus 10-year): "MOODY'S INFORMATION MAY NOT BE COPIED
  OR OTHERWISE REPRODUCED."
- **T10Y3M** and **PAYEMS** carry the generic line "Data in this graph are
  copyrighted. Please review the copyright information in the series notes
  before sharing." T10Y3M's tags say "Copyrighted: Citation Required".
- S&P and Wilshire series were not checked.

### Publication time

- **PAYEMS** (BLS Employment Situation): FRED showed it last updated 2026-12-04
  at 07:50 CST (page time zone as shown). "All data are subject to revision."
  This fits a same-morning release, but BLS's own release times were not read.
- **T10Y3M** and **BAA10Y**: FRED showed updates at 16:02 CST on 2026-12-04, with
  the next release 2026-12-07. T10Y3M's latest observation was dated 2026-12-04,
  BAA10Y's 2026-12-03. So FRED posts these after 17:00 New York, and whether
  each carries the same-day or the previous day's value differs by series.
  T10Y3M says "All data are subject to revision." Whether its past values were
  ever revised is **unverified**.
- For revised series (UNRATE, PAYEMS, INDPRO, CPIAUCSL), the vintage date is
  the first day FRED held that value, not a release time. I did not read the
  vintage lists.

## SEC EDGAR XBRL

Checked 2026-12-06.

- **Endpoints:** `companyfacts` (all facts for one CIK) and `frames` (one fact
  across companies for a period), at `data.sec.gov`. The API page says "These
  APIs do not require any authentication or API keys to access." Updates arrive
  "in real-time as filings are disseminated", with a processing delay under a
  minute; bulk ZIPs such as `companyfacts.zip` are rebuilt nightly about 03:00 ET
  (<https://www.sec.gov/search-filings/edgar-application-programming-interfaces>).
- **Filing date:** each fact in the JSON carries the filing's `filed` date and
  accession number as I know the format. The API page does not describe the
  fields, so this is **unverified** here. I fetched no company data.
- **Restatements:** a later filing can restate an earlier period. If the file
  keeps every filing's value, first-publication values are recoverable.
  Unverified.
- **Start:** large filers began XBRL in 2009 and all in 2011 (from memory,
  **unverified**), so the gate window from 2006-12-29 is largely not covered.
  Financial-statement facts before about 2009 are not in these APIs.
- **Licence:** "All Government-created content on sec.gov and EDGAR public
  filing content are free to access and reuse."
  (<https://www.sec.gov/os/webmaster-faq#developers>, via fetch summary).
- **Rate limit:** "our current maximum access rate is 10 requests per second."
- **User-Agent:** the SEC asks clients to "declare your user agent in request
  headers", with a sample of a company name and an admin email
  (<https://www.sec.gov/search-filings/edgar-search-assistance/accessing-edgar-data>).
  The agent must not send the owner's personal email, so **this is an owner
  decision** and a blocker for any request beyond documentation pages. I made
  none. Whether a role address or project name alone is accepted is
  unverified.
- **Driving an ETF universe:** company facts must be aggregated over index
  members as of each date. SPY needs S&P 500 membership history, and sector
  ETFs need sector membership history. No free, licensed point-in-time
  membership list was found. Using today's members gives survivorship bias, so
  an index aggregate from EDGAR alone is not point-in-time. The six-ETF set has
  no company-level equivalent.

## Shiller's monthly S&P 500 data

Checked 2026-12-06.

- The page (<https://shillerdata.com/>) says the file holds US market data
  since 1871 with monthly prices, dividends, earnings, interest rates and CPI.
  It states prices are "monthly averages of daily closing prices".
- No licence, copyright or update schedule is stated for the file. The only
  usage text found is the site-wide disclaimer: "The user of this information
  assumes the entire risk of any use made of the information provided herein."
  Permission to store it is therefore **unverified**. The older Yale page
  (`econ.yale.edu/~shiller/data.htm`) reset the connection and was not read.
- Earnings in the file are interpolated and revised, and it keeps no first
  release (from memory, **unverified**). Monthly averages are not a known-at-date
  price. By the issue's test, this source fails: first publication is not known.

## Other sources

- **Primary agencies** (BLS, BEA, Treasury, Federal Reserve Board H.15) publish
  most of the same series. Some US government content is public domain, but I
  did not read any agency's terms, vintages or archives. Whether they keep
  first-release history in a form a backtest can use is **unverified** and
  would be a follow-up spike.
- No paid feed was considered.

## Proposed publication rule

For the recommended source, ALFRED vintages (only if the owner settles the
licence and creates a key):
`alfred-vintage-next-weekday-1700-ny-v1`.

1. A revised series value counts as known at **17:00 America/New_York on the
   first weekday after its ALFRED vintage date** (`realtime_start`). The
   vintage date is a date, not a time, so the rule waits a full weekday.
2. Use only the first vintage that contains the observation
   (`output_type=4`). A later revision is a new vintage and counts from its own
   clock; the earlier value stays what it was.
3. A series with no vintage history is refused, not given the latest value.
4. As in the existing cash rule, an earlier receipt stays proof. A receipt
   before the vintage date itself is refused.
5. Daily market series with no revisions (such as T10Y3M) would reuse
   `fred-dtb3-second-weekday-1700-ny-v1`, which is conservative against the
   16:02 CST posting seen above. Its fit to each such series is **unverified**.
6. A series whose page carries third-party restrictions (ICE BofA, Moody's) is
   out of scope.

If instead EDGAR is chosen, the analogous rule would be
`sec-edgar-filed-next-day-0900-ny-v1`: a fact counts as known at 09:00 New York
on the first weekday after its `filed` date, using the first filing that
reports it. This is a sketch; EDGAR's acceptance time was not studied.

## Owner decisions needed

1. **FRED storage.** Accept FRED's storage prohibition risk, get the Bank's
   written consent, or drop FRED. This also covers the DTB3 data already held.
2. **FRED key.** Create the free API key (only the owner can) and keep it out
   of Git, or choose a source that needs none.
3. **EDGAR contact.** Name the contact address or role for the SEC User-Agent,
   or drop EDGAR.
4. **Index membership.** If EDGAR is used for ETF-level signals, decide how to
   get historical membership, or accept limiting it to a fixed list.
5. **Fallback.** If none of these is acceptable, choose between price-only
   hypotheses for slots 7 and 8 and closing the programme under decision 5b.

## Not verified

- Whether FRED's keyless graph CSV accepts any vintage parameter (requests
  timed out or reset).
- How far back vintages go for UNRATE, PAYEMS, INDPRO and CPIAUCSL.
- FRED rate limits (none published beyond "may be set").
- Exact start dates of any series.
- EDGAR JSON fields, restatement handling and XBRL coverage start.
- Whether the SEC accepts a project or role name as a User-Agent.
- The Shiller file's licence, update timing, earnings revision, and the Yale
  page.
- S&P and Wilshire series terms.
- Primary agencies' terms and archives.
- The full wording of FRED's prohibition (read through a summary).
