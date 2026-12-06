# RTDSM monthly vintages

Mantik can retain monthly vintages from the Philadelphia Fed's Real-Time Data
Set for Macroeconomists (RTDSM) for programme slots 7 and 8 (#199). Owner
decisions 22 and 23 (2026-12-06) accepted the source and the publication rule
`philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`. The source comparison and
the terms are in the research note `docs/research/non-price-data-source.md`
(#195).

Following the hypothesis 6 precedent (decision 20), hypothesis 7 was
registered (K13) before its data was read. The `PCPI` workbook was retained on
2026-12-06, after registration: one response, SHA-256
`fb53489950fd362a4f23174d3ccd338c29552cf31f978608ed81997656032f79`, with 337
vintages from 1998-11 to 2026-11. `EMPLOY` and `IPT` have not been retained.
All tests use synthetic workbooks built from the documented layout.

## Series

Only these series are accepted. Each has monthly vintages starting before the
gate window opens on 2006-12-29.

| Series | Variable | Units | First vintage | Workbook |
| --- | --- | --- | --- | --- |
| `EMPLOY` | Nonfarm payroll employment | Thousands of employees, seasonally adjusted | 1964:M12 | `employMvMd.xlsx` |
| `IPT` | Industrial production, total | Index, seasonally adjusted; base period varies across vintages | 1962:M11 | `iptMvMd.xlsx` |
| `PCPI` | Consumer price index | Index, seasonally adjusted | 1998:M11 | `pcpiMvMd.xlsx` |

Quarterly-vintage variables such as `RUC` are refused. Because the `IPT` base
period changes between vintages, compare `IPT` levels only within one vintage,
for example as growth rates.

## Fetch and retention

```sh
mise exec -- go run ./cmd/mantik rtdsm-fetch --database-url "$MANTIK_BACKFILL_DATABASE_URL" --series EMPLOY
```

`rtdsm-fetch` sends one GET to
`https://www.philadelphiafed.org/-/media/FRBP/Assets/Surveys-And-Data/real-time-data/data-files/xlsx/<code>MvMd.xlsx`.
The request has no credentials, cookies or contact header. In one transaction
the command retains:

- the workbook byte for byte, its SHA-256, the request URL and the receipt time
  (`mantik_rtdsm_responses`, migration `0132`);
- one row per vintage and observation month, with the value and the workbook it
  came from (`mantik_rtdsm_values`).

A workbook may be at most 32 MiB, and one XML part inside it at most 256 MiB
uncompressed. Rows never change: triggers refuse updates, deletes and
truncation, and the database checks each body against its hash. Retaining the
same body again writes nothing, so the first receipt stays the proof.

A later workbook repeats the earlier vintages. Each vintage is retained once and
stays bound to the workbook it first came from. A later workbook must repeat a
retained vintage exactly, with the same months and values. If one value differs,
or a month is added or dropped, the whole workbook is refused and nothing is
written. A changed past vintage needs an owner decision. Retained data stays in
the database, never in Git.

## Workbook layout

The parser reads `.xlsx` with Go's standard library (zip and XML, shared and
inline strings, numeric and error cells). It expects the layout in the
Philadelphia Fed's documentation:

- one worksheet;
- a header row: a text label over the observation column, then one column per
  vintage named `<CODE>yyMm` or `<CODE>yyMmm`, such as `EMPLOY89M6` or
  `EMPLOY64M12`, in increasing order. Two-digit years from 60 are 19yy, and
  earlier ones are 20yy;
- one row per observation month, labelled `yyyy:mm` as text, in consecutive
  months;
- a number in each cell a vintage holds. A blank cell, an empty string or
  `#N/A` (as text or as an error cell) is a month the vintage does not hold and
  stays missing. Early vintages start at different months.

The parser refuses the whole file if it finds anything else: another
worksheet, an unknown or out-of-order header, a gap in the months, text or an
unexpected error in a value cell, a value that is not a positive decimal
(exponents are refused), a value outside the vintage columns, or a vintage with
no values. The layout has not been checked against a real workbook; if the real
file differs, the fetch fails safely and the parser is changed in the run step.

## Publication rule

`philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`, from the research note:

1. A monthly vintage dated month M counts as known at **09:30
   America/New_York on the first NYSE session of month M+1**
   (`internal/exchangecalendar`). For example, vintage 2006:M12 is known at
   09:30 on 3 January 2007: 1 January was a holiday and 2 January a closure
   for President Ford's funeral.
2. Each observation's value is the one in the first vintage that contains it.
   A revision counts from its own vintage's clock.
3. Only `EMPLOY`, `IPT` and `PCPI` are in scope.
4. A vintage that holds a release from after its own month is refused (see
   [below](#rule-item-4-releases-after-the-vintage-month)).
5. Each retained workbook keeps its download time and SHA-256. A vintage first
   seen in a download after its rule time still counts from the rule time.

How Mantik applies the rule:

- A vintage's `KnownAt` is always its rule clock. A late receipt (every
  backfill) counts from the rule clock. A receipt between the end of the month
  and the rule clock does not make the vintage known earlier.
- A workbook received before its latest vintage month ended in New York is
  refused when it is fetched. A retained vintage whose workbook was received
  before the vintage month ended is refused when it is read.
- An observation dated in or after its vintage month is refused by the parser,
  the store and the database.
- The NYSE calendar starts in 1993, so the rule gives no clock for vintages
  before 1992:M12. Those vintages can be retained but not read.

## Read API

In `internal/marketdata`:

- `ReadRTDSMVintage(ctx, store, series, t, asOf)` returns the latest vintage of
  `series` known at `t` under the rule, from what was retained at `asOf` (the
  gate's read clock). The result `RTDSMVintage` has `Series`, `Rule`,
  `Vintage` (YYYY-MM), `KnownAt`, `ResponseSHA256` and `Observations` (month
  and value text, in month order). It refuses when that vintage was not
  retained by `asOf`; it never falls back to an older vintage. It also refuses
  a `t` before the series' first vintage is known, and a receipt before the
  vintage month ended.
- `RTDSMVintageKnownAt(t)` returns the vintage month known at `t`, and
  `RTDSMVintageClock(vintage)` returns a vintage's clock.

Under rule item 2, the first-release value of month L is its value in the first
vintage that holds L, normally vintage L+1. A reader that wants first releases
reads successive vintages and takes each one's latest month.

In `internal/storage`, `RTDSMStore` has `RetainRTDSM`, `RTDSMVintage(ctx,
series, vintage, asOf)` (one vintage's values as retained at `asOf`, with no
rule applied) and `RTDSMResponse`.

## Rule item 4: releases after the vintage month

The workbooks do not record release days. The documentation says each monthly
vintage reflects the data just after that month's release. Its notes on
first-, second- and third-release values say that during the October 2013
shutdown, "we decided to postpone our collection of the data until the new
observations became available. (The delay was a couple weeks.)" A vintage
collected that way can hold a release from the next month.

Mantik enforces part of this now: no vintage may hold an observation dated in
or after its own month. The rest needs release dates, which have not been read.
When real data is retained, before #164 runs slots 7 and 8:

1. For each series and each vintage M that the hypotheses read, take the latest
   observation month L the vintage holds (normally M−1).
2. Look up the release date of L in the release-date sources: the BLS
   Employment Situation release-date spreadsheet linked from the payroll page
   for `EMPLOY`; the Federal Reserve Board's G.17 release dates for `IPT`; the
   BLS CPI release dates for `PCPI`.
3. If that release came out after the end of month M, the vintage is refused.
   Check the 2013 and 2025 federal shutdowns first.
4. Record the release dates read, their sources and the refused vintages in the
   run-step PR. Add the refused vintages to the code there, so that a read of a
   refused vintage fails, before any hypothesis reads the data.

The check was done for `PCPI` on 2026-12-06, before hypothesis 7 ran, for the
336 vintages it reads (1998-11 to 2026-10). Release dates came from the BLS CPI
release archive (<https://www.bls.gov/bls/news-release/cpi.htm>); the dates
for 1998-10 to 2008-07 came from a partial read of that page. Every CPI release
for 1998-10 to 2026-10 came out in the month after its reference month, so no
vintage was refused and no code was added. October 2025 CPI was never
published: the 2025-11 vintage holds CPI through 2025-09, and no vintage holds
2025-10.

## Not verified

- The `EMPLOY` and `IPT` workbook layouts: header label, observation label
  format and missing value encoding come from the documentation and the
  research note. The real `PCPI` workbook parsed under that layout on
  2026-12-06.
- How the Philadelphia Fed dated monthly vintages when a release slipped past
  its month.
- Whether the bank treats the compiled vintages as copyrighted; see the
  research note.
