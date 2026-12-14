# Kalshi economic-release source (#400)

**Status: approved by the owner 2026-12-13 (#400; decision 6 in
`docs/plans/kalshi-decision-engine.md`). Built in #419: see
[the claims reference](../reference/kalshi-claims.md).** Observed 2026-12-13 (New York). Only
public pages, Kalshi's unauthenticated read API and public data files were
read. No account, key or contact address was used, and no request carried a
name or email. No forecast was computed and nothing was traded.

## Short answer

Use **weekly initial jobless claims** (Kalshi series `KXJOBLESSCLAIMS`),
forecast from the Department of Labor's own published numbers.

- It settles every week: about 52 events a year, 11 threshold markets each.
  Monthly CPI and payrolls give 12 events a year, and GDP gives 4.
- Each market settles on the advance figure in DOL's Thursday 08:30 New York
  release, and Kalshi says later revisions do not count.
- DOL information is public domain, with no key and no account.

One limit matters. No free outside forecaster covers claims. The forecast would
be Mantik's own model of the next advance figure, so the "free source" is the
data that calibrates it, not a forecast someone else made. Calibration alone
shows nothing about an edge over the market price.

The runner-up is the Cleveland Fed CPI nowcast. See
[Cleveland Fed](#cleveland-fed-inflation-nowcast).

## What Kalshi lists

Checked with `GET /trade-api/v2/series?category=Economics` and the events and
markets routes, no key.

| Series | Release | Frequency | Settled events seen | Settles on |
| --- | --- | --- | --- | --- |
| `KXJOBLESSCLAIMS` (older `KXJOBLESS`, `JOBLESS`) | Initial claims | Weekly | 68 (from 2025-08); 69 under `KXJOBLESS` | DOL advance figure |
| `KXCONTCLAIMS` | Continuing claims | Weekly | 16 | DOL advance figure (rules text) |
| `KXCPI`, `KXCPICORE` | CPI | Monthly | 66 for `KXCPI` | BLS |
| `KXPAYROLLS` (older `PROLLS`) | Payrolls | Monthly | 45 | BLS |
| `KXGDP` | GDP advance | Quarterly | 22 | BEA advance estimate |
| `KXFED` | FOMC decision | 8 a year | 22 markets over 2 events | Fed site |
| `KXFRM` | Freddie Mac 30-year rate | Weekly | 132 | Freddie Mac |
| `KXEIACRUDEW` | EIA crude stocks | Weekly | 126 markets over 10 events | EIA |

Event counts are the settled events the API returned, not a guarantee of
depth. A weekly series gives about 570 settled threshold markets a year, which
is what a calibration bucket needs. The weekly rows are claims, the Freddie
Mac rate and EIA crude stocks.

A weekly jobless-claims market quoted on 2026-12-10: `KXJOBLESSCLAIMS-26DEC10`
for the week ending 2026-12-05 opened 2026-12-03 13:30 UTC (08:30 New York)
and closed 2026-12-10 13:29 UTC (08:29 New York). Its rules read "at least
205,000 seasonally adjusted initial jobless claims", and it settled on 193,000.
So each market opens at the previous release and closes one minute before the
next.

## Candidates

### DOL weekly claims (recommended)

- Release: Unemployment Insurance Weekly Claims, Thursday 08:30 New York.
  The release header says "EMBARGOED UNTIL 8:30 A.M. (Eastern) Thursday".
  <https://www.dol.gov/newsroom/releases/eta/eta20261029> (search result,
  2026-10-29 edition). The page showed the advance figure for the week, and
  the prior week in a column of its own where the revision appears.
- History: `https://oui.doleta.gov/unemploy/csv/ar539.csv`, 13.4 MB CSV, state
  rows from 1986-02 to 2026-12-05, no key. It holds current, revised values,
  with no first-print vintages. Seasonal factors are revised each year, so its
  seasonally adjusted history is not point in time.
- First prints: Kalshi's settled `expiration_value` records the advance
  figure for each market it listed. DOL's release PDFs are archived by year
  (for example `https://oui.doleta.gov/press/2026/052826.pdf`). Mantik can
  retain each release as it comes, as it does for RTDSM.
- Terms: "Content on this website which is in the public domain may be used
  without the prior permission of the U.S. Department of Labor"
  (<https://www.dol.gov/general/aboutdol/copyright>). The same page warns
  that "Not all materials on this website were created by the federal
  government". `dol.gov`
  refused `curl` from this host (403 from its edge), so the page was read through
  a search result, not fetched byte for byte.
- Markets a year: about 52 events, 570 thresholds.

### Cleveland Fed inflation nowcast

- Covers CPI, core CPI, PCE and core PCE; monthly, quarterly and yearly.
  "Updated each business day", about 10:00 New York time
  (<https://www.clevelandfed.org/indicators-and-data/inflation-nowcasting>).
- Data: the page's charts load
  `/-/media/files/webcharts/inflationnowcasting/nowcast_month.json` (7.7 MB),
  `nowcast_quarter.json` and `nowcast_year.json`. The month file has one entry
  per target month, 162 of them, from 2013-10 to 2026-12. Each holds a daily
  nowcast series labelled `MM/DD`, with the year only in the `subcaption`.
  This is a chart feed, not a documented download. It has no stated schema.
  The User's Guide describes only the charting tool.
- Dating: each point is that day's nowcast, so the date label is the
  publication date. The label has no time. The guide says nowcasts of a month
  run until the official release.
- Terms: none found. The page shows only "© 2026 Federal Reserve Bank of
  Cleveland" and a Privacy Policy link. I could not find a terms of use page
  (guessed URLs returned 404). Private research use is not forbidden, and not
  allowed in writing either.
- Markets a year: CPI and core CPI together give 24 events, with the
  Kalshi `KXCPI` and `KXCPICORE` thresholds, so about 250 threshold markets.
  Most pay-offs are on the monthly change to one decimal.

### Atlanta Fed GDPNow

- File: `GDPTrackingModelDataAndForecasts.xlsx` (11 MB). The
  `TrackingArchives` sheet has one row per nowcast date and quarter-end, with
  1,910 rows from about 2014-05; `TrackingDeepArchives` goes back to 2011.
  Dates are Excel serials.
- Terms (<https://www.atlantafed.org/en/terms-of-use>): "The Bank hereby grants
  permission to reproduce Bank-owned content (print and digital) offered
  through our website without limitation as to number, provided that such
  reproductions are not for commercial gain or monetary profit and that
  appropriate attribution to the Federal Reserve Bank of Atlanta is made on all
  such reproductions." Private research use fits.
- Markets a year: `KXGDP` has 4 events. Too few to calibrate.

### NY Fed Staff Nowcast

The page is a single-page app. I found no download link and no history
description. Its terms say "the New York Fed intends for Website visitors to
have permission to use and share Content"
(<https://www.newyorkfed.org/privacy/termsofuse>). Not evaluated further:
quarterly GDP only, 4 events a year.

### Philadelphia Fed SPF and RTDSM

RTDSM is already accepted (decisions 22 and 23). It holds data vintages, not
forecasts: `EMPLOY` and `PCPI` are the same releases Kalshi settles on, but
monthly. Use them as extra inputs, not as the source. The Survey of
Professional Forecasters is quarterly, so it cannot calibrate a weekly or
monthly market. I did not check its terms.

### CME FedWatch

Not checked in depth. It is CME's implied probability from futures, and CME's
market data is licensed. `KXFED` has 8 events a year. Excluded.

### Kalshi's own market history

Kalshi's own price history is a baseline for any series, not a forecast
source. Mantik already reads the Kalshi API. Compare each model with the
market's closing price for the same threshold and keep the Brier score of
both.

### Weekly rows that are not claims

`KXFRM` (Freddie Mac PMMS) settles weekly, but Freddie Mac's content terms
grant a licence for "automatically updated data" on a website, and the
general default is "prior written consent". I would not rely on that for a
stored private history without asking. `KXEIACRUDEW` (EIA crude stocks) is
also weekly and EIA data is federal, but it is energy, not an economic release,
and was not evaluated.

## Publication rule

Name: `dol-claims-advance-thursday-0830-ny-v1`.

1. The value for week ending Saturday `S` is knowable at the embargo time of
   DOL's release for that week, normally Thursday `S + 5` at 08:30 New York.
   Holiday weeks move the release, so take the time from the retained
   release, not from a rule of thumb.
2. A forecast for week `S` may use only values whose release time is before
   the forecast time. The latest usable value is the advance figure for `S -
   7`, from the release of Thursday `S - 2`, and the revised figure for `S -
   14` from the same release.
3. Revised and seasonally re-based values are never used for a forecast that
   was made before them. Settlement uses the advance figure only, as Kalshi's
   rules say.
4. The truth for scoring is the first published advance figure, taken from
   Kalshi's `expiration_value` for the event and checked against the retained
   DOL release.
5. A market's forecast time is any time from its open (the previous
   release) to its close (one minute before the next one). The earliest
   forecast per market is the one scored, as with weather.

## What this does not settle

- Whether a model of claims can beat Kalshi's price. It only gives enough
  settled markets to find out.
- How many first-print values exist before 2025-08. Kalshi's older series
  lists 69 events from 2021, and the gap to 2025 was not checked.
- Whether DOL's archive of release PDFs reaches back to 2021, and its
  numbering.
- The Cleveland Fed's terms, and whether its chart feed was ever revised
  after publication. Its history is a file read today, so it cannot prove
  what was published on the day.
- Which seasonally adjusted figures the `ar539.csv` columns hold. Read its
  layout before using it.
- The terms of the Philadelphia Fed SPF, CME FedWatch and the NY Fed
  nowcast's data file.
