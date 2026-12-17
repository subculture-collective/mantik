# Natural stock signal and execution observation plan

Issue [#522](https://github.com/subculture-collective/mantik/issues/522)
measures whether the existing stock-research path receives sufficiently timely,
attributable evidence for a later research decision. It does not admit a
strategy, start a forward trial, change an account, or establish profitability.

## Declaration

This declaration was written before the observation interval and before
examining returns from it.

| Field | Value |
| --- | --- |
| Observation window | 2026-12-18T00:00:00Z inclusive through 2027-01-16T00:00:00Z exclusive |
| Evidence mode | Authorized, read-only exports from the existing receivers and paper-book journals |
| Social source | The configured Bluesky watches and their retained response markers |
| Filing source | SEC EDGAR Form 4 market-filing records and retained dispatch receipts |
| Copy evidence | Retained capped-book journals only |
| Benchmark | SPY marks retained at each attributable pair's first buy and final sale |
| Report tool | `mise exec -- go run ./scripts/signalaudit -natural` |
| Reconciliation | Replay the same retained export twice and require identical report counts and source hashes |

X, private posts, broker-account content, new feeds, and retrospective source
substitution are outside this observation. A source outage or a missing export
is evidence of unavailable coverage for that source. It is not evidence of no
signals or no return.

## Evidence to retain outside Git

The operator supplies one authorized export after the window ends. It covers
only records whose recorded observation or receipt time falls in the declared
interval, while retaining the original journal context needed for replay. Keep
the unredacted export, hashes, raw provider material, and command output in
the protected evidence store. Do not add them to this repository.

The export must include the data accepted by `scripts/signalaudit`:

- social journals and their retained Bluesky response markers;
- SEC market-filing summaries and matching research-dispatch receipts;
- every relevant capped-book journal, including retries, partial fills and
  exits; and
- exact-time SPY marks for the endpoint of any attributable, closed pair.

For each included source, record the configured watch or policy revision,
source policy link, export creation time, source-hash manifest, and any known
rotation or outage interval. The report may publish counts and hashes. It must
not publish source text, account identifiers, order identifiers, credentials,
or private material.

## Measurements

Report the following separately by source and as a total only where their
denominators are compatible.

| Measure | Rule |
| --- | --- |
| Captures and deduplicated symbols | Count retained social, copy, and Form 4 records under the audit's native deduplication rules. A multi-symbol capture retains each recorded symbol. |
| Timely-policy evidence | State the policy revision and occurrence, observation, retention, and receipt ordering. A policy registered after occurrence is an ordering gap, not proof the watch existed beforehand. |
| Form 4 latency | Report acceptance-to-processing and acceptance-to-dispatch samples. Missing or mismatched dispatches remain missing rather than borrowing another clock. |
| Admissions | Count successful, rejected, skipped, and unavailable follow admissions with their retained reasons. A research request is not an admission. |
| Execution path | Report placements, fills, partial fills, retries, exits, and no-fill or unmatched-order outcomes from actual book events. Keep unrelated book trades out of the attribution denominator. |
| Missing evidence | Report absent markers, failed journal replay, source outages, duplicate/conflicting records, unavailable SPY marks, open pairs, and unfinished observations by source. |
| Closed-pair economics | Only for fully attributable, closed pairs, report recorded purchases, proceeds, fees, net USD, and net return. Do not impute financing, fees, fills, or exits. |
| SPY comparison | For the closed-pair subset with exact endpoint SPY marks, report exposure-weighted net return and matched SPY return. Treat a missing mark as unavailable. |
| K and deadlines | Reconcile only trials that have a retained admission. A capture, rejected request, rehearsal record, or incomplete pair contributes no trial outcome or K. |

The final report will label each measure as observed, unavailable, or
incomplete. It will not convert an empty sample into zero return, convert an
outage into zero signals, or use a completed pair outside the interval to fill
a missing interval result.

## Procedure after the window

1. Freeze the authorized export and produce a source-hash manifest.
2. Run the offline audit twice from that same export with the pinned Go
   toolchain. Reconcile every reported count, delay sample and hash.
3. Investigate any replay rejection, inconsistent duplicate, or changed count
   without editing the original export. Record the discrepancy as unavailable
   if it cannot be resolved from retained evidence.
4. Produce a redacted report that separates social, Form 4, copy, admissions,
   execution and economics denominators.
5. Run `mise exec -- go test ./scripts/signalaudit` and `mise exec -- make
   verify` against the implementation used for the report.

This observation can inform the later decision in #524. It does not replace
the independent forward qualification required by #108 or the labelled
rehearsal in #169.

## Assemble the private export

Wait until 2027-01-16T00:00:00Z. Use an authorized snapshot of one natural
receiver. Check its provenance and freeze time before running the query.
The query reads **all** capped books and programme records. If the snapshot
mixes rehearsal and natural records, stop and obtain an isolated extract.
The transaction timestamp records extraction time. It cannot prove that the
snapshot spans the window.

Set PG service connection parameters for the snapshot outside the command
line. Set STOCK_DIR to a new private directory outside Git. Place working
copies of the Bluesky and SEC journal directories there as bluesky and sec.
Use absolute paths, owner-only directories (0700) and files (0600). Keep
journal.json and the original leaf names. The readers can create and lock
a lock file, so never point them at live journals or immutable originals.
Keep original hashes and reconcile the separate filesystem and database
freeze times before declaring coverage.

```sh
set -eu
umask 077
: "${STOCK_DIR:?private snapshot directory required}"
psql -XqAt -v ON_ERROR_STOP=1 -f scripts/signalaudit/natural.sql > "$STOCK_DIR/database.json"
STOCK_EXPORT="$STOCK_DIR/stock.json"
for run in 1 2; do
  mise exec -- go run ./scripts/signalaudit -export \
    -bluesky "$STOCK_DIR/bluesky" -sec "$STOCK_DIR/sec" \
    < "$STOCK_DIR/database.json" > "$STOCK_DIR/export-$run.json"
done
cmp "$STOCK_DIR/export-1.json" "$STOCK_DIR/export-2.json"
cp "$STOCK_DIR/export-1.json" "$STOCK_EXPORT"
```

Reuse the frozen database.json for both runs. A new query changes ExportedAt.
The read-only query uses current capped-book heads, reconstructs legacy books by command sequence, joins archived SEC
dispatches with active routing receipts and includes programme history.
The assembler reads all retained- markers, including later deletions, and
all market- summaries in filename order. It emits private input without
calculating returns. Run the audit below to validate hashes and replay.

The default Complete list is empty. Omit a journal flag for a missing
source. Add the same `-complete Social,Form4` to both runs only if those
sources have independently reconciled coverage. Adjust the list to match
the evidence. The query carries the working social journal and archive mark.
It does not reconstruct rotated social entries or verify archive chains.
Leave Social or Copy unavailable when relevant history is missing. No SPY
series is inferred. If authorized exact marks exist, add the native SPY
array to a separate frozen copy of database.json and use that copy twice.
Retain both hashes. Missing marks leave matched results unavailable.

## Run the report

Use the [offline audit input](signal-audit.md#run-the-offline-audit) with
one additional top-level object named `Window`. Only include natural
admissions from the authorized programme. Keep rehearsals and fixtures in
separate exports. The tool cannot authenticate the origin of an export.

| Window field | Meaning |
| --- | --- |
| ExportedAt | RFC3339 freeze time at or after the exclusive end and no later than the current time |
| Complete | Array of source names with uninterrupted, reconciled coverage. Allowed names are Social, Copy, Form4, Books, SPY and Programme |
| Trials | All retained stock forwardtrial.Trial admissions, including earlier admissions needed for K |
| Kalshi | All retained forwardtrial.KalshiTrial declarations sharing the programme |
| Outcomes | Stock forwardtrial.Outcome records corresponding to the supplied admissions |

Omit a source from Complete for any outage, missing export or uncertain
coverage. Record the outage intervals and raw file hashes in the private
export manifest. Supply an empty array for a collection with no records.
After the cutoff run the following inside a private working environment,
with STOCK_EXPORT pointing to the frozen JSON file outside the repository.

```sh
umask 077
report_dir=$(mktemp -d)
sha256sum "$STOCK_EXPORT" > "$report_dir/input.sha256"
for run in 1 2; do
  mise exec -- go run ./scripts/signalaudit -natural < "$STOCK_EXPORT" > "$report_dir/$run.json" || exit 1
done
sha256sum -c "$report_dir/input.sha256" && cmp "$report_dir/1.json" "$report_dir/2.json"
```

Window.Hashes binds each decoded collection using the native JSON hash.
The separate file digest covers original bytes. A failed command invalidates
the report. Preserve those inputs privately for investigation.

The report selects social and copy captures by retention and filings by
processing time. It replays earlier context but counts only in-window
requests, receipts, admissions, placements and exits linked to that cohort.
Both the book application time and the economic fill time must be in range.
OrderStates separates venue status at placement from book transitions.
Skipped counts proposals without acceptance. MissingAdmission counts
acceptances without a decision. RejectionReasons counts recorded reasons.
EntriesFilled and ExitFills count fill events. PartialEntries and PartialExits
count placements filled in pieces or still short of the required quantity.

Status applies to each source. An unavailable source can retain diagnostic
counts from its fragment. Never interpret them as whole-window counts.
A null economics object or matched result means unavailable. Purchases and
proceeds are gross. Net return uses purchase cost including entry fees.
MatchedExcess subtracts the SPY return on the same matched basis.

Window.Trials reports admission hashes and deadlines for relevant stock
trials, including earlier admissions still in scope. A missing outcome is
distinct from a pending deadline. K is null without a concluded assessment
and complete programme evidence. With complete coverage the sorted stock
and Kalshi IDs admitted by the assessment clock must match the recorded
programme and its size exactly. No trial is inferred from a follow order.

## Test the extractor with synthetic records

Use a fresh disposable PostgreSQL instance. The fixture shadows each source
with a temporary table. Its abbreviated records test extraction only. The
Go test separately writes native journals and replays the assembled input.

```sh
set -o pipefail
psql -XqAt -v ON_ERROR_STOP=1 -f scripts/signalaudit/natural_test.sql |
  jq -e '.Cases[0].id=="archived" and .Cases[1].id=="active" and
    .Books[0].Events[0].ID=="a" and .Books[0].Version==2 and
    .Books[1].Version==42 and .Window.Trials[0].id=="a" and
    .Journal.schema=="synthetic"'
mise exec -- go test ./scripts/signalaudit
```
