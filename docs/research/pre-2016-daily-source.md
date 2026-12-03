# Pre-2016 daily history source (K4, #159)

**Status: spike finished 2026-12-03; the owner has not decided yet.** Owner
decision 6 of 2026-12-03 asks for one free pre-2016 source with raw closes and
actions, cross-checked against a second source
([decision-engine evaluation](../plans/decision-engine-evaluation.md#owner-decisions-2026-12-03)).
No gate, walk-forward or backtest was run for this note, and no hypothesis
budget was spent. No account was created and no key or credential was used.
Every web source was read on 2026-12-03; links are listed under
[Sources](#sources).

## Short answer

- **Primary: Tiingo end-of-day, free Starter account.** It is the only free
  source found that documents raw closes, split and dividend records, and
  history back to each ETF's first session. It needs a free account and token:
  an owner step. Nothing from Tiingo's price API was read for this note.
- **Cross-check: issuer files, free and keyless.** State Street publishes NAV
  history for SPY and the nine sector ETFs from 2003-12-01 and a distribution
  workbook with ex, record and pay dates back to 1993. iShares publishes NAV
  and distributions for TLT from inception. The 2016–2017 overlap with
  retained Alpaca bars checks closes to the cent once a Tiingo token exists.
- **Not usable:** Yahoo Finance (its terms forbid automated collection, and
  its close is split-adjusted), the Alpha Vantage free tier (full daily history
  is premium) and Stooq (scripted downloads now meet a browser check and a
  captcha-issued key).
- **Scope:** start SPY and the nine sector ETFs at 2003-12-01, where both
  sources exist. That gives 5,786 sessions through 2026-11-30 against 2,743
  today. Going back to 1998 or 1993 needs a second price source this spike did
  not find.

## What Mantik needs from a source

Mantik stores raw bars and adjusts on read
([adjusted bars](../reference/adjusted-bars.md)). A source must give, per
session, the as-traded open, high, low and close, plus:

- splits as ex-date and `From` → `To` shares;
- cash dividends as amount, ex-date and **pay date**. `PayDate` is required,
  and total return credits the cash on that date;
- a clock for when each bar and action could have been known, which for old
  history is a reviewed publication rule, as with
  `alpaca-sip-daily-2015-ny-v1` (`internal/marketdata/publication.go`).

Coverage needs a bar on every session for every asset
(`marketdata.CheckCoverage`). The store accepts VWAP `0` and trade count `0`
(`internal/storage/daily_bars.go`). Outside `internal/storage`, only
`internal/alpaca` and `internal/marketdata` reference those two fields (grep at
`e253523`). So a source without them is usable.

## Sources compared

| Source | Raw closes | Splits and dividends | Pay dates | Free access | Private research use | Verdict |
| --- | --- | --- | --- | --- | --- | --- |
| Tiingo EOD | Documented: `close`, with `adjClose` separate | `splitFactor`, and `divCash` on the ex-date | Separate distributions endpoint; free-plan access unconfirmed | Free account and token; 50 requests/hour, 1,000/day, 500 symbols/month | "Internal and personal use only" | **Primary** |
| State Street (SPDR) files | No closes; NAV only, as-traded | Distributions workbook with ex, record and pay dates | Yes, on every row | Keyless download | Terms forbid reproduction without consent; private use not addressed | **Cross-check** for SPY and sectors |
| iShares fund download | No closes; NAV only | Distributions with ex, record and pay dates | Yes | Keyless download | Not read | **Cross-check** for TLT (IEF, EFA and EEM unchecked) |
| Yahoo Finance | No: close is split-adjusted | Events exist; dating unconfirmed | Not found | Unofficial endpoints | Terms forbid automated collection | Excluded; not fetched |
| Alpha Vantage free | Raw, but only the latest 100 sessions free | DIVIDENDS and SPLITS endpoints | Probably (field names unconfirmed) | Free key; 25 requests/day | Personal, non-commercial | Dividend check at most |
| Stooq | Adjustment toggles; default unconfirmed | No separate records found | Not found | Captcha-issued key since about March 2026 | Not found | Excluded |

### Tiingo end-of-day

- The daily prices endpoint returns `close` and a separate `adjClose`.
  "Both raw prices and adjusted prices are available", and `divCash` sits on
  the row whose date "will be the "exDate" for the dividend". `splitFactor`
  marks splits. The page names no pay, record or declaration date
  ([Tiingo EOD docs][tiingo-eod]). It never labels `close` itself as raw; that
  follows from the separate adjusted fields and is confirmed only when the
  junction check below runs.
- A separate distributions endpoint returns `exDate`, `paymentDate`,
  `recordDate`, `declarationDate`, `distribution` and a `permaTicker`. A splits
  endpoint returns `exDate`, `splitFrom`, `splitTo` and `splitStatus`. Both
  pages call these "Beta-enabled customers and enterprise customers"
  early-release products. They also say dividends and splits are "included for
  all customers with the End-of-Day endpoint entitlement" (dividends as of
  2023-08-28). Whether a free token can call them, and how far back
  `paymentDate` goes, is **unconfirmed** ([dividends][tiingo-div],
  [splits][tiingo-splits]).
- Free Starter plan: 50 requests an hour, 1,000 a day, 500 unique symbols a
  month, 1 GB a month, "30+ Years" of end-of-day history, "Internal Use Only":
  "you may not display or share the data with another person or organization"
  ([pricing][tiingo-pricing]). The API overview says "All accounts are free",
  "For Basic and Power accounts, data is for internal and personal use only",
  daily limits reset at midnight EST, and there is no per-minute limit
  ([overview][tiingo-overview]). The full terms redirect to `app.tiingo.com`,
  which refused automated reads (HTTP 403), so any further clauses are
  **unconfirmed**; the owner sees them when creating the account.
- First sessions come from the keyless supported-tickers file
  ([file][tiingo-tickers]; fetched 2026-12-03T17:16:20Z, SHA-256
  `76672c59785d5a9ca7d1116743dc387f42d58f204b95b4bbfd71134b2cc4611d`,
  109,471 rows). The file proves that Tiingo lists these dates, not that every
  session has a good bar.

  | Symbols | Tiingo first session |
  | --- | --- |
  | SPY | 1993-01-29 |
  | XLB XLE XLF XLI XLK XLP XLU XLV XLY | 1998-12-22 |
  | EFA | 2001-08-17 |
  | TLT, IEF | 2002-07-26 |
  | EEM | 2003-04-11 |
  | GLD | 2004-11-18 |

- **Delisted symbols.** The same file keeps ended listings as separate rows
  with their own dates. Examples: YHOO 1996-04-12 to 2017-06-26; DELL on
  Nasdaq 1988-08-17 to 2015-03-04 and again on NYSE from 2018-12-21; EMC
  1988-12-16 to 2016-09-15 and a new EMC from 2023-05-15. 1,127 US-exchange
  tickers appear more than once. Only 979 US-exchange rows end before 2016,
  and LEH is absent, so pre-2016 delisting coverage looks thin. A pre-2016
  stock cross-section from Tiingo would carry survivorship bias. Which listing
  the API returns for a reused ticker is **unconfirmed**. None of this affects
  the 15 ETFs here, which are all still listed.
- Whether `close` is the primary exchange's official close or the last
  consolidated sale is **unconfirmed**. The overlap check below will measure
  any difference from Alpaca's SIP close.

### Issuer files: State Street and iShares

- **State Street NAV history**, one keyless file per fund at
  `https://www.ssga.com/library-content/products/fund-data/etfs/us/navhist-us-en-<ticker>.xlsx`.
  It has date, NAV, shares outstanding and total net assets, and starts
  2003-12-01 for SPY, XLE, XLK and XLU (the four checked). NAV is on the
  as-traded basis: XLK's NAV is 291.04 on 2025-12-04 and 146.62 on 2025-12-05,
  the day of its 2-for-1 split. The file also holds NAVs for three days the
  exchange was closed (2012-10-29, 2012-10-30 and 2014-04-18), so it cannot
  define the session calendar.
- **State Street historical distributions**, one keyless workbook
  ([page][ssga-dist-page], [file][ssga-dist-file]). Columns: fund, ticker,
  CUSIP, ex-date, record date, payable date, dividend, short- and long-term
  capital gain, and frequency. SPY has 136 rows from ex-date 1993-03-19. The
  sector ETFs have 94–112 rows from 1999 (XLK from 1999-12-17, XLV from
  1999-12-20, the others from 1999-03-19). Every row has a payable date. GLD
  has no rows. SPY pays about six weeks after the ex-date (ex 2016-03-18, paid
  2016-04-29), which is why the pay date matters for total return.
- **iShares fund download** for TLT ([product page][ishares-tlt], download
  link taken from it). The "Historical" sheet has NAV per share from
  2002-07-22 (6,134 rows), and the "Distributions" sheet has 292 rows from
  ex-date 2002-09-03, with record, ex and payable dates and the amount split
  into income, capital gains and return of capital. The same download for IEF,
  EFA and EEM was **not checked**.
- **GLD**: the SPDR Gold Shares site offers a "Historical Archive (XLSX)"
  ([search result][gld-hist]). It was not opened, so its columns are
  **unconfirmed**.
- **Terms.** State Street's terms say "The whole or any part of this work may
  not be reproduced, copied or transmitted … without State Street Investment
  Management's express written consent", and do not mention private use or
  automated access ([SSGA terms][ssga-terms]). iShares terms were not read.
  Keeping a few files privately, outside Git, for checking is the reading
  assumed here. The owner should confirm it.
- **Limit.** NAV is not a closing price. It catches a wrong share basis,
  missing or extra sessions and gross price errors. It cannot confirm a close
  to the cent.

### Yahoo Finance

- The `close` field is "close price adjusted for splits"; the adjusted field
  covers "splits and dividend and/or capital gain distributions"
  ([Gow, 2025][gow]). Yahoo's own help page defines only the adjusted close,
  as "the closing price after adjustments for all applicable splits and
  dividend distributions" ([Yahoo help][yahoo-help]). XLB, XLE, XLK, XLU and XLY
  split 2-for-1 on 2025-12-05, so Yahoo's earlier closes for them are half the
  raw price.
- Yahoo's terms forbid accessing or collecting "data … using any automated
  means" (section 2(d), item 9), forbid commercial use, and forbid access by "a
  method other than the interface and the instructions that we provide"
  (section 2(e)) ([Yahoo terms][yahoo-terms]). Nothing was fetched from Yahoo.
- Pay dates and delisted handling were not found: **unconfirmed**.

### Alpha Vantage free tier

- `TIME_SERIES_DAILY` "returns raw (as-traded) daily time series … covering
  25+ years", but "The "full" outputsize is available to premium keys". A free
  key gets the latest 100 sessions, so it cannot supply pre-2016 bars
  ([docs][av-docs]).
- `DIVIDENDS` ("historical and future (declared) dividend distributions") and
  `SPLITS` carry no premium label in the docs, unlike
  `TIME_SERIES_DAILY_ADJUSTED`. Their field names are not on the page. A
  third-party client maps ex-dividend, declaration, record and payment dates
  and an amount ([client docs][av-client]), so pay dates are likely but
  **unconfirmed**.
- The free tier allows 25 requests a day ([support][av-support]).
  `LISTING_STATUS` lists active or delisted US stocks and ETFs as of any date
  after 2010-01-01 ([docs][av-docs]).
- The terms license "personal, non-commercial use". Use counts as commercial
  if it goes beyond "investment analysis, research, testing, monitoring, and
  any other activities that are private and individual in nature", or if done
  for a corporation and "not as an individual" ([terms][av-terms]).

### Stooq

- A keyless request for XLK 2016–2017 on 2026-12-03 returned a 796-byte HTML
  page that runs a JavaScript proof-of-work check, not CSV (SHA-256
  `377c6b0c94f8e42fe67f9f19010a5a2f904de697bff964bf537430bfb6f6ef5e`). The
  check was not bypassed.
- A pandas-datareader issue of 2026-04-13 reports that "As March 2026, Stooq
  requires an API key", obtained from a page behind a captcha
  ([issue 1012][stooq-issue]).
- Downloads have options to skip dividend and split corrections. One guide
  warns the dividend option "does not have an effect in every case"
  ([guide][stooq-guide]). Separate dividend records with pay dates, the
  default adjustment and the terms were not found: **unconfirmed**.

## Cross-check run on 2026-12-03

No candidate source offers keyless daily **closes** that its terms allow a
script to collect. The keyless State Street NAV files were therefore compared
with the retained Alpaca raw closes for 2016–2017. The brief allowed read-only
access to one journal,
`/home/onnwee/.local/state/mantik-j3b-20261202/backfill-journal/`. It holds
the nine sector ETFs and no SPY, so XLE, XLK and XLU were compared. Files were
fetched into the session scratchpad, not Git.

| Symbol | Sessions matched | Only in one source | Median gap | 95th percentile | Largest gap | Days over 25 bp |
| --- | --- | --- | --- | --- | --- | --- |
| XLE | 503 of 503 | 0 | 2.5 bp | 9.0 bp | 37.5 bp on 2016-06-24 | 1 |
| XLK | 503 of 503 | 0 | 2.7 bp | 7.9 bp | 18.2 bp on 2016-01-29 | 0 |
| XLU | 503 of 503 | 0 | 2.2 bp | 6.9 bp | 50.2 bp on 2016-03-16 | 1 |

The gap is |Alpaca close ÷ NAV − 1|. The mean signed gap is −0.01 to −0.15 bp,
so there is no bias. Both series are on the as-traded basis and share the same
503-session calendar. A 1% tolerance would therefore catch a missed 2-for-1
split (a 50% gap) and gross bad bars, with no false alarms in this sample.

What was used:

| Item | SHA-256 | Fetched (UTC) |
| --- | --- | --- |
| `navhist-us-en-xle.xlsx` | `64e92bf92938be8ef14ec6032c10fa215ef2fc0b4c0ae57a4b96f7918227bd88` | 2026-12-03T17:19:24Z |
| `navhist-us-en-xlk.xlsx` | `a738db90aee39130443ef35ad44914ed66908d93f32228fca3b824de8f69b1d3` | 2026-12-03T17:18:53Z |
| `navhist-us-en-xlu.xlsx` | `1ec57a9ffc8d4a1a5f0229729719b818b3e6bb43a53cd7a46f692aa8aab11a19` | 2026-12-03T17:19:24Z |
| `navhist-us-en-spy.xlsx` (calendar check) | `acbbafe559f305ea1c73e0b9dd031d0d9a155d28e4a2b999c9463ee08581d7b3` | 2026-12-03T17:19:24Z |
| `spdr-etf-historical-distributions.xlsx` | `8a300282cc92565346d8e0a9d0bacda343524d6c6e168fe331e8f13deb139837` | 2026-12-03T17:24:19Z |
| iShares TLT fund download | `5733289f7868f4601be402654e86c9604ac68c6d1565edf951a41df12314f043` | 2026-12-03T17:23:43Z |
| Tiingo `supported_tickers.zip` | `76672c59785d5a9ca7d1116743dc387f42d58f204b95b4bbfd71134b2cc4611d` | 2026-12-03T17:16:20Z |

Alpaca pages read, as recorded in the journal (SHA-256 of the original
response):

| Page | SHA-256 |
| --- | --- |
| XLE 2016 | `eace4926793f3d5f1c1defe9a91d2b2bdb0e8e63799765703dab5370af8553ee` |
| XLE 2017 | `0d348c5c423ae87842a68f056f22711638b6b66ff98aa00cce6f0cd689121b36` |
| XLK 2016 | `1c4d99dfb57b485968e6747f6284e3bd6c9d168b6e9a6b86f45639747e01378a` |
| XLK 2017 | `31a70a407db83bcdb5e5fec530a446d2ae38b0b34dabbc4c876929f9d2f70d78` |
| XLU 2016 | `e44da03f0b74a3683eb195c4170bb3252b13f4b0cbe1eaf8c97d08ab003afded` |
| XLU 2017 | `9b81118dec220e31e5c8898f4462e94d42a74850058449a2e00760b33fdbe787` |

Not done, and why:

- **Tiingo against Alpaca:** needs a Tiingo token.
- **SPY, TLT, IEF, GLD, EFA and EEM against Alpaca:** they are not in the
  journal the brief allowed.
- **EFA and EEM:** their NAV uses foreign closing prices, so the gap between
  close and NAV is probably much wider than above. This was not measured; their
  tolerance must be set from data, not copied from this table.

## Recommendation

1. **Primary source: Tiingo end-of-day**, free Starter plan. Take raw OHLC and
   volume, `divCash` and `splitFactor` from the daily endpoint, and pay dates
   from its distributions endpoint if a free token may call it.
2. **Cross-check source: issuer files.** For prices, use State Street NAV
   (SPY and sectors, from 2003-12-01) and iShares NAV (TLT from 2002; IEF, EFA
   and EEM to be confirmed). For dividends, use the State Street distributions
   workbook and the iShares distributions sheet. They also supply pay dates
   if Tiingo's distributions endpoint refuses a free token.
3. **Junction check: Tiingo against retained Alpaca closes**,
   2016-01-04 to 2017-12-29, before any pre-2016 bar is used.
4. **Scope:** each asset starts at the later of its Tiingo first session and
   its first issuer NAV date. For SPY and the nine sector ETFs that is
   2003-12-01. Earlier years stay out until a second price source for them
   passes review.
5. **Keep Alpaca as the source of record from 2016-01-04.** Tiingo bars for
   2016 onward are kept only for the junction check. The 2016 backfill floor in
   `internal/marketdata/backfill.go` stays for Alpaca; the new source gets its
   own path.

Tiingo data stays private: raw pages go in a private journal outside Git, as
the Alpaca pages do, and notes record hashes and statistics, never rows.

## Proposed publication rule (sketch)

Working name `tiingo-eod-pre2016-ny-v1`, for owner review like
`alpaca-sip-daily-2015-ny-v1`:

1. **Scope.** Raw Tiingo bars for sessions before 2016-01-04 only. A gate
   never reads a Tiingo bar dated 2016-01-04 or later.
2. **Bar clock.** The final bar for session D counts as available at 20:15
   New York on D, half days included: the same clock as the Alpaca rule, so the
   2015/2016 junction has one meaning. The values held were fetched in 2026,
   not as published at the time. The rule assumes they equal what was knowable
   at 20:15 on D, and the cross-checks bound that assumption.
3. **First revision only.** A later Tiingo correction is refused, as the
   Alpaca rule does, until reviewed.
4. **Admission.** A bar is used only if its date is an NYSE session, the asset
   has exactly one bar on every session in its declared range, and its close
   is within a declared tolerance of the issuer NAV (proposed 1% for SPY, the
   sectors, TLT, IEF and GLD; EFA and EEM to be set from data). A failing bar
   is refused, never repaired.
5. **Dividends.** Use Tiingo's amount and ex-date only when an issuer record
   has the same ex-date and a total distribution (dividend plus any capital
   gains) within 0.5% of it. The pay date comes from
   Tiingo's distributions endpoint or, failing that, the issuer record. With no
   pay date the action is refused, and the asset's admitted range starts after
   that ex-date, because earlier bars cannot be adjusted without it.
   `KnownAt` is 09:30 New York on the ex-date. Real announcements came
   earlier, and Mantik uses no action before its ex-date anyway, so this never
   lets information in early.
6. **Splits.** Take them from Tiingo `splitFactor` ≠ 1, confirmed by an
   issuer NAV step of the same ratio on the ex-date. Use the same `KnownAt`.
7. **No double counting.** Actions with an ex-date before 2016-01-04 come from
   this rule. Actions from 2016-01-04 come from Alpaca snapshots, as now.
8. **Junction gate (proposed thresholds).** Before any pre-2016 bar is used,
   Tiingo and Alpaca closes for 2016-01-04 to 2017-12-29 must cover the same
   sessions, match to the cent on at least 99% of them, and differ by no more
   than 0.1% on any.

## Expected session counts

The NYSE calendar was computed from holiday rules and the known closures
(1994-04-27, 2001-09-11 to 14, 2004-06-11, 2007-01-02, 2012-10-29 and 30,
2018-12-05, 2025-01-09). It reproduces all 2,743 retained Alpaca sessions from
2016-01-04 to 2026-11-30 and every State Street SPY NAV date from 2003-12-01 to
2015-12-31, apart from the three NAV-only days noted above. Dates before
2003-12 were not checked against data.

| Asset | From | Sessions before 2016 | Total to 2026-11-30 |
| --- | --- | --- | --- |
| SPY, nine sectors (cross-checked scope) | 2003-12-01 | 3,043 | 5,786 |
| TLT, IEF (cross-checked if IEF's file matches TLT's) | 2002-07-26 | 3,383 | 6,126 |
| EFA (from first session; NAV start unchecked) | 2001-08-17 | 3,615 | 6,358 |
| EEM (from first session; NAV start unchecked) | 2003-04-11 | 3,204 | 5,947 |
| GLD (NAV archive unconfirmed) | 2004-11-18 | 2,799 | 5,542 |
| SPY from its first session (needs a second price source) | 1993-01-29 | 5,774 | 8,517 |
| Nine sectors from their first session (needs a second price source) | 1998-12-22 | 4,284 | 7,027 |

A multi-asset gate starts at its latest member, because coverage needs every
asset on every session: all 15 ETFs together give 5,542 sessions from
2004-11-18. Today's history is 2,743 sessions. For scale, the evaluation note
puts the pass rate at a true appraisal ratio of 0.3 at about 6% on current
history and about 18% on 7,000 sessions.

## What the owner must do

1. **Create a free Tiingo account** and accept its terms ("internal and
   personal use only"). Keep the token in a current-user mode-0600 credentials
   file outside Git, as with Alpaca. Agents cannot do this step.
2. **Choose the scope:** 2003-12-01 for SPY and sectors (cross-checked), or
   earlier years. Earlier years need a second price source that passes review;
   Stooq with a captcha-issued key is the only lead, and its terms are unknown.
3. **Confirm the issuer-file reading:** keeping State Street and iShares files
   privately, outside Git, as a check.
4. **Review the publication rule sketch** above, including its tolerances.

Once a token exists, a follow-up issue can, without running any strategy:
confirm free-plan access and depth for Tiingo's distributions and splits
endpoints; run the junction check for the ten retained ETFs; confirm the
iShares downloads for IEF, EFA and EEM and the GLD archive; then build the
Tiingo journal, the separate pre-2016 backfill path, issuer readers, the rule
constant and synthetic-bar tests. Free-plan limits fit: 15 symbols × 4
endpoints is 60 requests, about two hours at 50 an hour.

If the token shows Tiingo is unusable (for example, if `close` turns out not
to be raw), no free source in this note qualifies. K9 then runs on 2016-onward
history, as #159 allows.

## Sources

All read on 2026-12-03.

- Tiingo end-of-day documentation: <https://www.tiingo.com/documentation/end-of-day>
- Tiingo dividends documentation: <https://www.tiingo.com/documentation/corporate-actions/dividends>
- Tiingo splits documentation: <https://www.tiingo.com/documentation/corporate-actions/splits>
- Tiingo pricing: <https://www.tiingo.com/about/pricing>
- Tiingo API overview: <https://www.tiingo.com/documentation/general/overview>
- Tiingo supported tickers file: <https://apimedia.tiingo.com/docs/tiingo/daily/supported_tickers.zip>
- State Street distributions page: <https://www.ssga.com/us/en/individual/resources/documents/etf-dividend-distributions>
- State Street historical distributions workbook: <https://www.ssga.com/library-content/products/fund-data/etfs/us/spdr-etf-historical-distributions.xlsx>
- State Street terms of use: <https://www.ssga.com/us/en/individual/terms-of-use>
- iShares TLT product page: <https://www.ishares.com/us/products/239454/ishares-20-year-treasury-bond-etf>
- SPDR Gold Shares historical data: <https://spdrgoldshares.com/usa/historical-data>
- Ian Gow, Stock returns on Yahoo Finance (2025-02-26): <https://iangow.github.io/notes/published/yahoo-returns.html>
- Yahoo help, adjusted close: <https://help.yahoo.com/kb/SLN28256.html>
- Yahoo terms of service: <https://legal.yahoo.com/us/en/yahoo/terms/otos/index.html>
- Alpha Vantage documentation: <https://www.alphavantage.co/documentation/>
- Third-party Alpha Vantage client, Dividend entity: <https://tudormobile.github.io/AlphaVantageAPI/api/Tudormobile.AlphaVantage.Entities.Dividend.html>
- Alpha Vantage support (free limits): <https://www.alphavantage.co/support/>
- Alpha Vantage terms of service: <https://www.alphavantage.co/terms_of_service/>
- pandas-datareader issue 1012, Stooq API key: <https://github.com/pydata/pandas-datareader/issues/1012>
- Chartoasis guide to Stooq downloads: <https://www.chartoasis.com/free-data-download-stooq-help-cop3/>

[tiingo-eod]: https://www.tiingo.com/documentation/end-of-day
[tiingo-div]: https://www.tiingo.com/documentation/corporate-actions/dividends
[tiingo-splits]: https://www.tiingo.com/documentation/corporate-actions/splits
[tiingo-pricing]: https://www.tiingo.com/about/pricing
[tiingo-overview]: https://www.tiingo.com/documentation/general/overview
[tiingo-tickers]: https://apimedia.tiingo.com/docs/tiingo/daily/supported_tickers.zip
[ssga-dist-page]: https://www.ssga.com/us/en/individual/resources/documents/etf-dividend-distributions
[ssga-dist-file]: https://www.ssga.com/library-content/products/fund-data/etfs/us/spdr-etf-historical-distributions.xlsx
[ssga-terms]: https://www.ssga.com/us/en/individual/terms-of-use
[ishares-tlt]: https://www.ishares.com/us/products/239454/ishares-20-year-treasury-bond-etf
[gld-hist]: https://spdrgoldshares.com/usa/historical-data
[gow]: https://iangow.github.io/notes/published/yahoo-returns.html
[yahoo-help]: https://help.yahoo.com/kb/SLN28256.html
[yahoo-terms]: https://legal.yahoo.com/us/en/yahoo/terms/otos/index.html
[av-docs]: https://www.alphavantage.co/documentation/
[av-client]: https://tudormobile.github.io/AlphaVantageAPI/api/Tudormobile.AlphaVantage.Entities.Dividend.html
[av-support]: https://www.alphavantage.co/support/
[av-terms]: https://www.alphavantage.co/terms_of_service/
[stooq-issue]: https://github.com/pydata/pandas-datareader/issues/1012
[stooq-guide]: https://www.chartoasis.com/free-data-download-stooq-help-cop3/
