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
| Report tool | `mise exec -- go run ./scripts/signalaudit` |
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
