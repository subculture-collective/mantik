# Non-price data source (#195)

**Status: accepted 2026-12-06 (owner decisions 22 and 23): RTDSM and
`philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`. Observed 2026-12-06
(New York).** No signal was computed, no retained bar or database was read,
and no value was compared with a return or price. Pages and documentation were
read for terms and metadata; no data file was downloaded. A few FRED series
pages showed their latest value in a fetch summary; none was used. No account
or key was created, and no request carried a name or email.

## Short answer

Use the Philadelphia Fed's Real-Time Data Set for Macroeconomists (RTDSM). It
is the only source checked that meets every test in #195 without a key, an
account or a contact address:

- Each monthly vintage is the data just after that month's release, so
  everything in it was public by the end of its month.
- Payroll employment, industrial production and monthly CPI have monthly
  vintages that start well before 2006-12-29.
- Its terms allow research use and do not forbid storing the files.

The owner still has to accept those terms, as with Tiingo (decision 14). See
[RTDSM](#philadelphia-fed-real-time-data-set-rtdsm).

The other sources each have a blocker:

- **FRED and ALFRED** have exact vintages, but FRED's terms forbid storing its
  content without the St. Louis Fed's written consent, and vintages need an API
  key. This also affects the DTB3 series Mantik already stores (#198). See
  [FRED](#fred-and-alfred).
- **SEC EDGAR** has filing dates, no key and an open reuse statement. It needs a
  User-Agent with contact details, its XBRL facts start after the gate window
  opens, and index-level use needs historical index membership that is not
  free. See [EDGAR](#sec-edgar-xbrl).
- **Shiller's monthly file** has no stated licence, uses monthly average
  prices, and has no first-release values. It fails the first-publication test.
  See [Shiller](#shillers-monthly-s-p-500-data).

## Comparison

| | RTDSM (Philadelphia Fed) | FRED / ALFRED | SEC EDGAR XBRL | Shiller monthly file |
| --- | --- | --- | --- | --- |
| First publication known | Yes: each monthly vintage is the data just after that month's release | Yes for ALFRED vintages; daily market series show only an update time | Yes: `filed` date per fact (unverified) | No |
| Start vs 2006-12-29 | Monthly vintages from 1962–1998 by variable (below) | Not checked per series | XBRL facts from about 2009 (unverified) | Monthly from 1871 (page says) |
| Licence for private storage | Research use allowed; storing not forbidden (quoted below) | Forbidden without written consent (quoted below) | "free to access and reuse" | None stated; disclaimer only |
| Rate limit | None published; "excessive access" barred | Not published; "may impose or adjust" | 10 requests per second | None stated |
| Key or account | None | API key for vintages | None, but a declared User-Agent | None |
| Format | One `.xlsx` workbook per variable | CSV or JSON through the API | JSON | `.xls` |
| Verdict | Recommended | Licence blocks | Needs owner contact and membership data | Not point-in-time |

## Philadelphia Fed Real-Time Data Set (RTDSM)

Checked 2026-12-06 from this host. Main page:
<https://www.philadelphiafed.org/surveys-and-data/real-time-data-research/real-time-data-set-for-macroeconomists>.

### What it holds

Each workbook has observation dates in rows and vintage dates in columns. Each
column is "the entire time-series history of the variable that would have been
available to someone at the vintage date shown in the column header" (general
documentation, `gen_doc_nonNIPA.pdf`). The per-variable pages state, for the
series checked:

| Variable | Code | Vintages | First vintage |
| --- | --- | --- | --- |
| Nonfarm payroll employment | `EMPLOY` | Monthly | 1964:M12 |
| Industrial production, total | `IPT` | Monthly | 1962:M11 |
| CPI, monthly vintages | `PCPI` | Monthly | 1998:M11 |
| Unemployment rate | `RUC` | Quarterly (monthly observations) | 1965:Q4 |

Other variables include core CPI, capacity utilisation, housing starts, M1, M2
and national accounts series; their vintage frequency and start were not
checked. Each payroll, production and CPI page also offers a "first-, second-,
and third-release values" workbook. The payroll and unemployment pages link a
spreadsheet of Employment Situation release dates.

There are no market series (yields, spreads, valuations). A hypothesis that
needs those needs another source.

### Vintage date

Quarterly and monthly vintages are timed differently.

- **Quarterly vintages** (`RUC`, quarterly CPI, national accounts): "We tried
  to time the vintages as close as possible to the 15th of the middle month of
  each quarter, and we do not incorporate the data of any release published
  after the 15th." (`gen_doc_nonNIPA.pdf`)
- **Monthly vintages** follow each release, not the 15th. Payrolls: "the
  vintages for nonfarm payrolls are collected each month, and the day
  corresponding to the monthly vintage date depends on the day that the data
  are released" (`specific_documentation_employ.pdf`). Industrial production:
  "we drop the significance of the 15th day", and release dates "have varied
  from the 12th to the 18th" (`doc_ip.pdf`). CPI: "Monthly vintages reflect the
  data available shortly after the U.S. Bureau of Labor Statistics (BLS)
  releases its monthly report on consumer prices", which comes "around the
  middle of each month" (`Specific_Documentation_PCPI.pdf`).

The vintage names (`EMPLOY06M12`, `IPT06M12`, `PCPI06M12`) carry the month but
not the day. Each monthly vintage holds that month's release, so everything in
it was public by the end of the month. The industrial production documentation
says exact release days are on the Federal Reserve Board's pages; the payroll
page links an Employment Situation release-date spreadsheet. Neither was read.

### Terms

The Philadelphia Fed's "Online Terms of Use and Privacy Notice"
(<https://www.philadelphiafed.org/about-us/privacy-notice>), under "Appropriate
Use":

- "The content provided on this website may be used for informational,
  educational, and research purposes only."
- "Some of the content on this website may be copyrighted. Permission to use
  such copyrighted material must be obtained from the owner."
- "You may not access this website in a manner that could interfere with or
  disrupt the site. … you may not engage in excessive access to the website in
  a way that could adversely affect the site for others."

The RTDSM page adds: "The data set may be used by macroeconomic researchers to
verify empirical results, to analyze policy, or to forecast." The site footer
reads "Copyright 2026. All rights reserved." Nothing found forbids storing the
workbooks. Whether the bank treats the compiled vintages as its copyrighted
material is **unverified**; the owner should read these terms, as with Tiingo.

### Access

The workbooks are linked from each variable's page under
`/-/media/FRBP/Assets/Surveys-And-Data/real-time-data/data-files/xlsx/`. Pages
and PDFs were fetched from this host without a key, account or contact header.
The site sets the files' update schedule: "All data are updated at the end of
each month." Mantik has no `.xlsx` reader today; ingestion needs one.

## FRED and ALFRED

### Keys and vintages

Checked 2026-12-06.

- The API page for `series/observations` lists `api_key` as "32 character
  alpha-numeric lowercase string, required"
  (<https://fred.stlouisfed.org/docs/api/fred/series_observations.html>). The
  `series/vintagedates` page says the same.
- Vintages come from `realtime_start`, `realtime_end`, `vintage_dates` and
  `output_type`. `output_type=4` returns the initial release only.
- The legal page says "In order to use the FRED® API, you must have register
  for an API Key." Only the owner may create the account.
- **Keyless vintage access is not shown.** The keyless graph CSV that
  `internal/marketdata/fred.go` uses is not documented to take a vintage
  parameter. Requests from this host to the graph CSV and to the legal page
  timed out or were reset on 2026-12-06, so its current behaviour is
  **unverified**.
- How far back vintages go for UNRATE, PAYEMS, INDPRO or CPIAUCSL is
  **unverified**: reading it needs the key.

### Licence

From <https://fred.stlouisfed.org/legal/>, read in full on 2026-12-06 through a
fetch tool (this host could not reach it):

- Full terms, "Prohibitions for FRED® Services and FRED® Content": "You may not,
  without the Bank's prior written consent:" … "Store, cache, or archive any
  portion of the FRED® Services or FRED® Content" … "incorporate any FRED®
  Content in any database, compilation, archive, cache, or other medium."
- Summarized terms: "All use of FRED data—including non-commercial,
  educational, and personal use—is subject to the following prohibitions."
- API prohibitions: "Use the FRED® API in connection with storing, caching, or
  archiving any portion of the FRED® Services or FRED® Content", and "Use the
  FRED® API to engage in the wholesale downloading or accessing of FRED®
  Services or FRED® Content".
- Permissions: "you are free to use FRED for your own non-commercial,
  educational, and personal uses", and the general licence allows downloading a
  copy "solely for your personal, non-commercial use". Neither is stated as an
  exception to the storage ban.
- Third-party series: "Series with a copyright notice are owned by third
  parties and have special restrictions."

Mantik already stores FRED's DTB3. That is tracked in #198; this spike changed
nothing.

### Third-party and limited series

Series pages checked 2026-12-06:

- **BAMLH0A0HYM2** (ICE BofA high-yield spread): "Reproduction of this data in
  any form is prohibited except with the prior written permission of ICE Data
  Indices." From April 2026 the series holds only 3 years, so it cannot cover
  2006 onward.
- **BAA10Y** (Moody's Baa minus 10-year): "MOODY'S INFORMATION MAY NOT BE COPIED
  OR OTHERWISE REPRODUCED."
- **T10Y3M** and **PAYEMS** carry "Data in this graph are copyrighted. Please
  review the copyright information in the series notes before sharing."
- S&P and Wilshire series were not checked.

### Publication time

- **PAYEMS**: FRED showed it updated 2026-12-04 at 07:50 CST. BLS's own release
  times were not read.
- **T10Y3M** and **BAA10Y**: FRED showed updates at 16:02 CST on 2026-12-04, so
  FRED posts them after 17:00 New York. Whether each carries the same day's or
  the previous day's value differs by series.

## SEC EDGAR XBRL

Checked 2026-12-06.

- **Endpoints:** `companyfacts` and `frames` at `data.sec.gov`. "These APIs do
  not require any authentication or API keys to access." Bulk ZIPs are rebuilt
  nightly at about 03:00 ET
  (<https://www.sec.gov/search-filings/edgar-application-programming-interfaces>).
- **Filing date:** each fact is believed to carry its filing's `filed` date and
  accession number. The API page does not describe the fields, so this is
  **unverified**. No company data was fetched.
- **Restatements:** if every filing's value is kept, first-publication values
  are recoverable. Unverified.
- **Start:** large filers began XBRL in 2009 and all filers by 2011 (from
  memory, **unverified**), so most of the gate window from 2006-12-29 is not
  covered.
- **Licence:** "All Government-created content on sec.gov and EDGAR public
  filing content are free to access and reuse."
  (<https://www.sec.gov/os/webmaster-faq#developers>, via fetch summary).
- **Rate limit:** "our current maximum access rate is 10 requests per second."
- **User-Agent:** the SEC asks clients to "declare your user agent in request
  headers", with a sample of a company name and an admin email. The agent must
  not send the owner's personal email, so this is an owner decision. No request
  was made.
- **ETF universes:** company facts must be added up over each fund's members as
  of each date. No free, point-in-time S&P 500 or sector membership list was
  found, and today's members give survivorship bias. The six-ETF set has no
  company-level equivalent.

## Shiller's monthly S&P 500 data

Checked 2026-12-06.

- <https://shillerdata.com/> describes US market data since 1871 with monthly
  prices, dividends, earnings, interest rates and CPI. Prices are "monthly
  averages of daily closing prices".
- No licence or update schedule is stated; the only usage text is a site-wide
  disclaimer. The older Yale page reset the connection and was not read.
- Earnings are interpolated and revised, with no first release kept (from
  memory, **unverified**). The source fails the first-publication test.

## Other sources

- **Primary agencies** (BLS, BEA, Treasury, Federal Reserve Board H.15) publish
  most of the same series. Their terms and archives were not read. They matter
  most for #198 (a DTB3 replacement) and for market series RTDSM lacks, such as
  Treasury yields.
- No paid feed was considered.

## Proposed publication rule

For RTDSM: `philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`.

1. A monthly vintage dated month M counts as known at **09:30
   America/New_York on the first NYSE session of month M+1**. The vintage holds
   that month's release, whose day varies by series and is not in the file, so
   the rule waits until the month has ended.
2. Each observation's value is the one in the first vintage that contains it.
   A revision counts from its own vintage's clock; the earlier value stays what
   it was.
3. Only variables with monthly vintages starting before 2006-12-29 are in
   scope: `EMPLOY` (1964:M12), `IPT` (1962:M11) and `PCPI` (1998:M11).
   Quarterly-vintage variables such as `RUC` are refused under this rule.
4. Months when a release was delayed past its month (for example during the
   2013 and 2025 federal shutdowns) are checked against the release-date
   sources before registration. A vintage that holds a release from after its
   month is refused.
5. Each retained workbook keeps its download time and SHA-256, as for Tiingo
   and DTB3. A vintage first seen in a download after its rule time still
   counts from the rule time, because the vintage date is the publisher's.

The rule costs up to about four weeks against the actual release: payrolls come
out early in the month. Exact release days (the Employment Situation
spreadsheet, the Board's industrial production pages) could support a tighter
rule later. It is not proposed here.

If the owner prefers FRED instead, the analogous rule would be
`alfred-vintage-next-weekday-1700-ny-v1`: a value counts as known at 17:00 New
York on the first weekday after its ALFRED vintage date, using the first
vintage that contains it. For EDGAR it would be
`sec-edgar-filed-next-day-0900-ny-v1`. Both are sketches.

## Owner decisions needed

1. **Source.** Choose RTDSM, after reading the Philadelphia Fed's terms quoted
   above. Or choose FRED (needs written consent or accepted risk, plus a key),
   EDGAR (needs a contact address and membership data), or neither.
2. **Rule.** Accept `philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`, or
   amend it.
3. **If no source is acceptable:** spend slots 7 and 8 on price-only
   hypotheses, or close the programme under decision 5b.

The DTB3 question is separate (#198).

## Not verified

- How RTDSM dated monthly vintages in months when a release slipped past its
  month (2013 and 2025 shutdowns).
- Whether the Philadelphia Fed treats the compiled vintages as copyrighted.
- Vintage frequency and start for RTDSM variables other than the four listed.
- Whether FRED's keyless graph CSV accepts a vintage parameter.
- How far back ALFRED vintages go for UNRATE, PAYEMS, INDPRO and CPIAUCSL.
- EDGAR JSON fields, restatement handling and XBRL coverage start.
- Whether the SEC accepts a project or role name as a User-Agent.
- The Shiller file's licence, update timing and earnings revisions.
- S&P and Wilshire series terms; primary agencies' terms and archives.
