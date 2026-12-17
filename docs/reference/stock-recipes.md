# Two stock recipes for a frozen basket

Freeze a paper-research basket from a completed market scan before looking
at either rule's returns. Keep the input export, source records, receipt and
submission in a private directory outside Git.

```sh
mise exec -- go run ./research/stockrecipes --freeze "$BASKET_DIR/input.json" "$BASKET_DIR/receipt.json"
mise exec -- go run ./research/stockrecipes --submission "$BASKET_DIR/receipt.json" > "$BASKET_DIR/submission.json"
```

Set `BASKET_DIR` to that directory before running the commands.
The command reads local files. It does not fetch data or submit theories.
Freeze creates a new receipt and refuses to overwrite an existing one.
Use the saved submission for every retry. If you need to recover the file,
`--submission` checks the receipt digest and emits the original bytes without
reading the inputs again. The alphabetically first selected symbol keys the
note, and both proposals contain all 20 symbols.

### Prepare the offline input

| JSON field | Required evidence |
| --- | --- |
| `scan_id`, `scan` | Original stored scan identity and complete `market-scan-v2` record. The scan's session and observation time fix the selection date and cutoff. |
| `reference` | Source `id` and RFC 3339 `observed_at` matching the scan's original reference clock. Use that archived roster and eligibility metadata as of the scan. A later roster is a different experiment. |
| `bars`, `actions` | Source `id`, RFC 3339 `observed_at`, and inclusive `from` and `through` session dates covering the 253 exchange sessions ending on the scan session. Use immutable source identities and retain the underlying captures. Each source clock must be at or before the scan clock. |
| `candidates` | Every listed asset counted in the original scan, plus any archived delistings you want recorded. Supply the fields below. The count and all ranked scan identities must reconcile with the roster. |

### Original listing-date protocol

With no protocol field, use the original selection contract. For each candidate, provide `asset_id`, `symbol` and `kind` (`common_stock`,
`fund` or `other`). For common stocks, explicitly set `eligible` from the
dated metadata. Use `delisted_on` for delistings known by the scan session.
For each eligible listed common stock, supply `listed_from` (the first
listing date), `bars` in Mantik's raw daily-bar format and `actions` in
Mantik's corporate-action format. Raw bars include asset ID, ticker, date,
OHLC and VWAP decimal strings, share volume, trade count, revision and
publication, observation and availability timestamps. Actions carry
`source_id`, `kind` (`split` or `cash_dividend`), `ex_date` and `known_at`.
Supply split ratios as `from` and `to`, and dividends as `amount` and
`pay_date`. Use an empty action array only when the source confirms full
coverage with no actions. A missing array or a missing session bar within
the covered listing period fails the freeze. The command checks the
export's declared coverage and consistency. The operator must verify
source completeness before archiving it.

### Liquid common stock protocol

Set `protocol` to `liquid-common-stock-v2` for the December 14 pair.
Keep the same scan and source fields. Archive the raw active Alpaca
response, its hash and the full journals. Reconcile the listed count,
identities and every page token from the first request to its terminal
response before exporting. Reject a partial download, an incomplete
date range or a failed provider request. The offline command reads the
export and cannot certify the completeness of external journals.

In `directories`, include the unmodified text of
[Nasdaq listed](https://www.nasdaqtrader.com/dynamic/SymDir/nasdaqlisted.txt)
as `nasdaqlisted` and
[other listed](https://www.nasdaqtrader.com/dynamic/SymDir/otherlisted.txt)
as `otherlisted`. Set `observed_at` to the later download time. Both
New York creation dates must match the scan session and both files must
be available by the scan cutoff. The receipt binds the directory contents
and observation time by SHA-256.

For every listed instrument include `asset_id`, `symbol` and the original
Alpaca `fractionable` boolean. Omit the original protocol's classification,
eligibility and listing dates. Match by exact Symbol or ACT Symbol.
Require one non-test, non-ETF entry with an explicit common stock or
common share label. Exclude preferred shares, units, warrants, rights,
funds, notes, depositary instruments, ETFs and ETNs. Other labels, ticker
variants and duplicate symbols remain outside the universe. This can
exclude genuine common shares. Record every exclusion.

For each fractionable common stock, supply the same raw bar and action
arrays as above. Use `unsupported` only for a documented unsupported
action in this window and give its specific reason. A missing source
array for a supported stock aborts the run. A confirmed incomplete
253-session series excludes that instrument. Never infer a listing date
or fill a missing bar. Investigate gaps that could affect the top 20
against retained source responses before freezing.

Require at least 10,000 listed instruments, a directory match for at least
90% of them and complete supported histories for at least 75% of the
fractionable common stocks, counting unsupported actions against that
minimum. These thresholds were fixed before collecting the scan. They
detect broad gaps but cannot establish that missing data are random.
Both protocols use the same ranking, two recipes and history gates.

### Selection and receipt

The 253-session history requirement covers the longer rule's 231-session
return ending 21 sessions ago. A newer listing with complete coverage
since listing is excluded for insufficient history. Funds, other
securities, ineligible assets and known delistings are also excluded.
Rank the remaining stocks by exact average raw closing price times raw
share volume over the 20 exchange sessions ending on the scan date.
Break ties by ticker and require all 20 stocks. Raw dollar turnover uses
the price and share count on each day's basis. For history coverage,
Mantik adjusts earlier prices for splits and cash dividends, and share
volume for splits only.

The receipt records source identities and clocks, per-asset bar digests,
applied corporate actions, exclusions and the ordered basket. Its
SHA-256 covers the compact JSON encoding of the receipt, including the
submission string. Later bar and action revisions are ignored at the
frozen source clocks. The original roster can omit earlier delistings
and other historical constituents. The receipt flags this survivorship
limitation and cannot establish a representative historical universe.

Positional symbols still support a synthetic smoke test.
`mise exec -- go run ./research/stockrecipes AAA BBB CCC DDD EEE FFF GGG HHH`
prints the example submission. Keep the example out of the research loop.

The two proposals came from the December 2026 Codex review. The question
is the excerpt of the brief hashed in the proposer record. The two sources
are published research, recorded as news, with no claim about today's basket.
To enter the ordinary research loop, an authorized operator submits the
reviewed JSON once to [POST /v1/theories](theories.md). Do not submit a
different basket after seeing a result without declaring a new experiment.

| Identity | Score | Rebalance |
| --- | --- | --- |
| `skip_month_v1` | Return over 231 sessions ending 21 sessions ago | First decision each New York month |
| `weekly_reversal_v1` | Negative five-session return | First decision each New York ISO week |

Both rank adjusted closes. Keep a previous pick through rank five, then fill
up to four slots in score order. Ranks are relative even if every return is
negative. Each slot targets 22.5% of the sleeve, so absent scores leave cash.
The rules are long only with at most 90% target gross and no borrowing.
No runtime model, ticker override, external data or separate order path is involved.

The [history check](theory-check.md) must keep a lead at the normal and
stress costs. Keep its neighbour checks and deflated score. Only ordinary
[forward admission](forward-trials.md) can allocate capital. All existing
quote, exposure, protective exit, drawdown and window controls apply.
Budget two tests in the research decision, one per recipe. The service
increments shared K only for each admitted trial. Require positive matched
SPY excess, the forward-only test at 5% divided by K and all existing
evidence checks. Keep a failed rule failed. A change of window, selection,
or sizing needs another version and a new test.

## Isolated history run

For #486, keep the selection archive, original submission, snapshot,
declaration and results together outside Git. Use a private directory
and `umask 077`. Freeze the selection under #482 first. The runner checks
the submission against the two literal recipes and the supplied assets.
Keep the original selection input as `$RUN/input.json`. The runner repeats
selection and compares the receipt digest, submission, session and every
selected asset ID before opening PostgreSQL. It also requires the original
declaration for scoring and retries. It makes no provider requests.
See the [December preflight](../research/stock-pair-2026-12.md) for coverage gaps.

Build one UTF-8 JSON object in `snapshot.json` with these fields.

| Field | Frozen value |
| --- | --- |
| `basket_sha256` | The receipt’s `sha256` field, computed over the canonical receipt |
| `submission` | Entire JSON object emitted by stockrecipes for those symbols |
| `assets` | Array of objects with `Symbol` and `AssetID`, one per selected stock |
| `bars` | Object keyed by asset ID, each value an array of [DailyBar](../../internal/storage/daily_bars.go) records, raw SIP daily prices as decimal strings, latest available revision per date |
| `pages` | Array of retained Alpaca CorporateActionSnapshot records covering the window, if authorized and available |
| `last` | Frozen scan session as YYYY-MM-DD |
| `read_at` | RFC 3339 snapshot time after the submission and data reads |

Use raw bars because the history gate applies splits and dividends itself.
Asset and bar access alone does not authorize fetching action pages.
Use an empty array for unavailable pages. Never fabricate an empty terminal
page. Missing coverage leaves the checks unresolved.

From the repository root, with the private directory in `RUN`, predeclare
the exact file digest, two strategy IDs and two-test budget before scoring.
The command without a port only validates and prints the declaration.
Both rules use $1,000 of simulated starting cash each.

```bash
cd "$RUN" && sha256sum snapshot.json > snapshot.sha256 && cd -
digest=$(cut -d' ' -f1 "$RUN/snapshot.sha256")
mise exec -- go run ./research/stockrecipes --history "$RUN/snapshot.json" "$digest" "$RUN/input.json" > "$RUN/declaration.json"
printf 'mantik_test_486_%.40s\n' "$digest"
```

Provision a **new isolated PostgreSQL** database with the printed name on
127.0.0.1. Set `PORT` to its published port. Use the isolated postgres role
and local authentication. Never point it at an installed service. The
runner takes a session lock and applies Mantik's existing migrations.
Keep this database for inspection. Run once and compare a replay.

```bash
for file in results retry; do
  mise exec -- go run ./research/stockrecipes --history "$RUN/snapshot.json" "$digest" "$RUN/input.json" "$RUN/declaration.json" "$PORT" > "$RUN/$file.json" || break
done
cmp "$RUN/results.json" "$RUN/retry.json"
```

Reuse the saved digest and database on retry. A changed snapshot is a new
experiment. The runner reuses even failed attempts and stops on unmatched
trial records. Inspect an interrupted run before taking any further action.
The export includes the set and strategy IDs, missing exchange dates over
five years, and both stored checks with their original statuses, reasons,
data hashes, trial IDs, costs, turnover, cutoff and deflated scores.
Read absent or skipped results as unavailable. A data drop or failed check
says nothing about the rule's edge. Review reasons for private information
before publishing. Only ordinary lead admission can start a forward trial.
This command never admits a trial or awards qualification.

### Correction preflight (#520)

Use only a disposable synthetic copy of the isolated history database.
Keep the original report's independently recorded SHA-256 outside the
working directory. Do not recompute the expected hash from an untrusted copy.

```sh
mise exec -- go run ./research/stockrecipes --correction-preflight \
  "$RUN/snapshot.json" "$digest" "$RUN/input.json" "$RUN/declaration.json" \
  "$PORT" "$RUN/original.json" "$ORIGINAL_REPORT_SHA256"
```

The command checks the frozen selection, snapshot and declaration before
reading the single set and both attempt-one data drops under a read-only
repeatable-read transaction. The versioned receipt binds the original report,
both checks and strategy definitions. The test budget stays at two. A refusal
stops the preflight. A successful receipt grants no admission or permission
to score. Save this receipt as binding.json in the private run directory.

### Offline correction v1 (#520)

Use a fresh disposable copy of the isolated original database. The runner
holds the same advisory lock as history. Do not point it at a service
database. This procedure is for synthetic verification. Running the frozen
experiment requires the separate owner decision in #521.

Create a JSON request with Version set to `stock-correction-v1`, Binding
equal to the complete preflight object and Proofs keyed by provider source
ID. Each value follows [DistributionProof](../../internal/backtest/distribution.go).
RowSHA256 is the 32-byte JSON array for the exact retained provider row.
Include the reviewed notice reference, its RFC3339 availability, kind, date,
source, new and alternate symbols and the existing-holder finding. Archive
the notices independently. The tool checks the mapping and timing but cannot
authenticate a reviewer. Use an empty object when no proof exists.
Review the request before pinning its exact SHA-256 as REQUEST_SHA256.
The first invocation permanently binds this pair to those bytes.

```sh
mise exec -- go run ./research/stockrecipes --correct \
  "$RUN/snapshot.json" "$digest" "$RUN/input.json" "$RUN/declaration.json" \
  "$PORT" "$RUN/original.json" "$ORIGINAL_REPORT_SHA256" \
  "$RUN/request.json" "$REQUEST_SHA256"
```

A refusal in either dry run stops both scores. Inspect CoverageStop and
each Refusal before interpreting any result. A correction keeps the two
planned tests and reports attempt two separately, linked to the attempt-one
hashes. It never writes to the theory, admission or trial registries.
The isolated stock_correction_v1 table stores the request in slot zero
and each result with its trial records in one atomic insert. After an
interruption rerun the identical command. A committed slot is reused,
including failures. Uncommitted computation may repeat with the same IDs.
Stop on any mismatch and preserve the database for investigation. Never
clear a refusal or change the frozen basket to obtain a score.
