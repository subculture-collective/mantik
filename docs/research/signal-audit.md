# Signal availability and closed paper trades

## What the evidence supports

The [14 December 2026 review](edge-review-2026-12.md) counted 27 posts,
two reposts and one deletion around 07:30 UTC. Both reposts repeated
research requests. All 30 captures had execution unavailable. The delay
profile excludes deletions, leaving 29 possible delay observations.

At 13:52 UTC on the same day, a read-only count of the working social
journal on the production server found 28 posts, three reposts and one deletion. Nine
captures named multiple symbols. Two repeated a research request. None
had execution available. There were no copy activities, follow admissions,
placements or exits. At 13:54 UTC, the 31 non-deletions had 44 symbol
mentions, 30 accepted sources and 28 distinct inline research requests.
All 31 linked to a policy revision. **20 occurred before that revision
was registered.** A policy change can also cause this ordering. It does
not prove that the watch existed when the post appeared.

The median occurrence-to-observation and occurrence-to-retention delays
were both 15,952.803 seconds. Those clocks cannot establish network receipt.
The aggregate queries did not inspect private posts, response markers,
filing journals or broker data. Zero archived SEC cases says nothing about
how many filings the worker saw. Form 4 coverage and receipt latency remain
unavailable for this snapshot.

[Issue #25](https://github.com/subculture-collective/mantik/issues/25)
reports four broker fills in the December 10 lifecycle probe and zero
owned-decision attribution rows. None supplies a signal link here. The
capture, delay, request, admission and closed-pair denominators answer
different questions. Social and copy have zero attributable closed pairs
in the review. Net returns, costs and matched SPY returns are unavailable.
The probe remains separate from the funded owned-decision evidence #25 needs.

## Run the offline audit

From the repository root, run this smoke test with empty input.

```sh
printf '%s\n' '{}' | mise exec -- go run ./scripts/signalaudit
```

For an authorized offline export, pipe one JSON object to the same command.
Keep exports private and outside Git. Supply records from one receiver and
one observation window. The command reads stdin only. It emits counts,
delays and economics without source text, symbols, order IDs or account IDs.
Omitted collections mean no evidence supplied. Counts cover the supplied
records only, including any retained entries carried across rotation.

| JSON field | Native records |
| --- | --- |
| Journal | One socialwatch.Journal, including entries and archive mark when present |
| Receipts | Array of bluesky.RetainedItem response markers |
| Filings | Array of secfilings.MarketFiling summaries |
| Cases | Array of domain.SECMarketResearchDispatch receipts |
| Books | Array of account.CappedState journals, one per book |
| SPY | Array of matching SPY marks with RFC3339 At and positive decimal string Price |

Use original records with their hashes. Replay checks the social and book
journals. The audit checks marker, filing and dispatch hashes. A conflicting
accession, duplicate book, duplicate SPY instant or failed replay rejects
the input. These checks cannot authenticate the export or its SPY prices.
Keep fixtures separate. Synthetic social captures count only in
`SyntheticExcluded`.

## Read the report

* Social and Copy count captures once each. Tickers count recorded symbols
  across captures. A repost can repeat a request without creating another
  case. Edits and deletions stay in the counts. Deletions have no delay
  sample. ResearchOnly counts canonical requests without a successful
  follow admission. It overlaps the source channel.
* Each delay array has its own sample size and uses milliseconds.
  RegistrationToOccurrenceMS is signed against the pinned policy.
  ObservationMS uses the recorded observation clock. AvailabilityMS ends
  at retention. ReceiptMS for Bluesky uses the matching response marker.
  The poll clock can precede response completion, so ReceiptAfterRetention
  flags this ordering. Missing markers never borrow the poll clock.
  TextCashtags counts recorded symbols confirmed by explicit text tags.
  Fixed watches also allow uppercase tokens. The recording omits facets,
  so an unconfirmed symbol may have come from a facet.
* Form4 counts summaries before accession deduplication. Only the first
  copy contributes delays. A 4/A with a new accession counts as an amendment.
  AvailabilityMS runs from SEC acceptance to processing. Accepted counts
  opened cases. ResearchOnly and ReceiptMS require a matching dispatch
  by case, accession, symbol, document hash and acceptance time. ReceiptMS
  ends at dispatch. MissingCase and Mismatches expose gaps. Neither Form 4
  nor a social research request establishes an executable order.
* Copy AdmissionMS and EntryMS start at occurrence and end at successful
  admission and first fill of a closed pair respectively. Replay binds the
  capture, admission, intent, placement and exit attempts. Only actual
  capped-book fill events matching book, client and venue order, side,
  time and symbol contribute. Sum partial fills once. A missing leg,
  unequal quantity, corrected symbol or overlapping entry and exit cannot
  enter returns. A repeated activity ID fails book replay. An unfilled
  retry adds no cash. Unrelated book trades have no signal attribution.
* Economics is null without closed pairs. NetUSD sums sale proceeds less
  purchases and both legs' recorded fees. NetReturn divides that total by
  purchases including entry fees. It is a decimal fraction. MatchedPairs
  requires exact SPY marks at first buy and last sale. MatchedNetReturn
  and MatchedSPYReturn use the same subset and entry-cost weights. SPY
  is a price comparison without dividends or simulated costs. Missing
  marks leave the matched comparison null. This report does not allocate
  book-level financing or establish qualification.
