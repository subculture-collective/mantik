# Owned copy-source records and follow intent

Mantik retains copy-source recordings through the same account-watch owner as
social source material. This implements a bounded part of #14/#15: attributed
source records, independent follow-policy intent, and (below) provider-backed
SEC filing observations. Instrument/quantity verification beyond the filing's
own structured fields, evaluated admission and financial execution remain
unavailable. No source quantity or claimed fill can write an account, reserve
capital, create a position or release protection.

## API and policy

Authenticated `POST /v1/copy-watches` accepts the existing watch-policy command:
an immutable request ID, receiver, current policy predecessor hash and explicit
provider/account identity. The behavior is `research`, `decision_review` or
`bounded_paper_follow`. Configured-rule invocations are not accepted through this
endpoint. Research and review have no follow bounds; bounded follow requires a
`follow` object with all four independent operator limits:

- `max_order_notional_cents`: positive and no greater than exposure limit;
- `max_exposure_cents`: positive, at most 1,000,000,000,000 cents;
- `stop_distance_bps`: 1 through 5,000;
- `max_holding_seconds`: 1 through 86,400.

These limits declare intent. They are not an allocation policy, account binding,
sizing calculation or executable strategy. The owner does not copy source size
into Mantik orders. The same provider/account has one watch in this shared
journal, so alternate social/copy endpoints cannot create overlapping watches.
An authorized update must pin the current predecessor; historical retries keep
their original receipt and do not read a new clock.

`GET /v1/copy-watches/{id}` reads the current watch and its scoped connector
status: `connector_not_configured` by default, or the SEC connector's latest
checked status for an `sec-edgar` watch when intake is configured. The social
endpoints remain compatible; both sets of routes operate on the same owner and
immutable history. The working history is read through
`GET /v1/social-history`, including policy revisions, social records and copy
records; older entries move to the archive
([rotation and archive](owned-social-watches.md#rotation-and-archive)). These
reads contact no connector.

[Typed supervision](supervision-tools.md) exposes the same owner through
`change_copy_watch_policy` and `inspect_record` kinds `copy_watch` and
`copy_applicability`, including the stdio MCP bridge. It retains the same request
IDs, predecessor checks, bound validation and inactive authority. The social
watch tool remains restricted to research and review.

## Attributed activity

`POST /v1/copy-recordings` accepts the retained-source capture command. The
original bytes must be a `mantik-copy-recording-v1` manifest with the same source
provider/account as the selected current watch. `source.post_id` retains its
existing wire name and identifies this source activity record. The manifest
uses `post`, `edit` or `delete` for its lifecycle and an `activity` object for
non-deletion records. The evidence class is `recorded_copy_unqualified` or an
explicit `synthetic_unqualified` fixture class. A social recording cannot use
the copy class, and a copy recording cannot use the social class.

The activity kind preserves what the source purports to describe:

| Kind | Retained states | Quantity/direction |
|---|---|---|
| `claimed_trade` | declared, retracted | positive buy/sell quantity |
| `observed_order` | open, cancelled, filled, rejected | positive buy/sell quantity |
| `observed_fill` | reported, reversed | positive buy/sell quantity |
| `observed_holding` | snapshot | positive long/short, or zero flat |

These are operator recording manifests, not authenticated platform responses.
An `observed_fill` label is not proof that a provider fill occurred. Readback
marks `provider_observation_verified:false`, distinguishes a claimed trade from
an unverified observed-record assertion, and keeps financial effects unavailable.
Changing an existing claimed-trade revision to observed-fill kind is rejected as
an invalid source transition. A distinct observed record must retain its own
source identity rather than promoting the earlier claim.

Each activity retains source symbol, requested canonical symbol, asserted
mapping version, side, quantity units and unit claim (`shares`, `contracts` or
`provider_native`). Source quantity is at most 100,000,000,000 units
(Schedule 13D/13G aggregate holdings routinely exceed the former
1,000,000 bound; mega-cap passive holdings exceed 1,000,000,000).
Trade/order/fill
price claims may be absent as zero, or range up to 100,000,000 cents; holdings
snapshots have no trade price. The manifest's symbol must match its activity
symbol, but neither that equality nor a mapping label verifies instrument or
unit semantics. Readbacks explicitly report `source_mapping_unverified` and
`source_quantity_units_unverified`. No conversion or fill calculation occurs.

## Revisions, duplicates and announcements

The existing source owner retains occurrence, asserted observation, server
retention time and original digest. Its delay bound uses server availability,
so a prompt asserted observation time cannot repair a late import. Edits must
follow the current revision and preserve the activity kind and evidence class. Cancellation,
rejection, reversal, retraction and a flat holdings report remain visible as
terminal source states; they do not cancel Mantik orders or reconcile positions.
An earlier activity's applicability becomes `source_superseded` after an accepted
revision. Deletion and invalid revision behavior follow the same retained owner
rules as social records.

Exact source revisions share their original group and do not become new
accepted source versions under another capture ID. Structured copy grouping
also ignores prose, capture/source IDs, mapping labels, observation time and
announcement references for otherwise equal activity dimensions. It is a
conservative research grouping key, not verified economic identity or statistical
independence. Ambiguous mappings and overlapping sources need their actual
owners before any future exposure can be admitted. Independent-evidence credit
and all dispatch/admission/execution/qualification flags remain false.

An optional `announcement` source reference resolves only to an already retained,
accepted, non-deleted social source version available by the asserted observation
time. The receipt pins that exact capture hash, original digest, source version,
retention time and evidence class. Later edits do not rewrite the historical
link. Missing or ineligible references remain `source_reference_unavailable`.
A resolved reference is `retained_reference_not_verified_correlation`, with
`announcement_correlation_verified:false`; matching a caller-declared reference
does not prove that a post and trade describe the same economic event.

## Persistence and verification

The shared owner validates its entire journal before reads, writes and retries.
Memory uses the aggregate mutex. PostgreSQL serializes journal writes with the
receiver row lock and stores the bounded aggregate atomically. Copy commands and history
reads share the social owner's COMMIT acknowledgement boundary: failed COMMIT
returns a zero result and an error, with no successful receipt or catalogue. This change adds
no table or schema migration. Existing journal bytes and hashes remain unchanged
when the optional copy/follow fields are absent, verified against a fixture hash
captured from the pre-change source. Older readers cannot interpret new typed
records; rollback must retain the complete source journal and a compatible
reader or restore its approved backup. No running instance is upgraded here.

Tests cover bounded follow intent, source-kind separation, revisions and
reversals, duplicate/overlapping recordings, retained announcement versions,
unknown authority assertions, complete-history revalidation, detached reads,
concurrent clock-free retries, authenticated HTTP, PostgreSQL reconnect retention
and unchanged operations/capital. These are local/disposable fixture contracts.
They do not complete #13, #14 or #19, supply provider access, perform model work,
create financial effects or qualify #27's natural soak.

`GET /v1/copy-recordings/{capture-id}` reads the exact historical copy
`CaptureRecord` through complete social-owner replay. Later cancellation,
reversal or policy changes preserve this original. It is authenticated,
clock-free and read-only; it rejects query/body assertions and does not return
social manifests. See [retained recording readback](owned-social-watches.md#retained-recording-readback)
for status codes and source-custody limits. Reading an unqualified copy claim
provides no provider verification, mapping, admission, fill or economic effect.

## SEC filings connector (#15)

Decision 31's filing plan starts from free EDGAR data: Form 144, Form 4 and
Schedule 13D arrive within days; Form 13F, Schedule 13G and congressional
reports arrive weeks or months late and stay research-only. This connector
implements the structured Form 4 and Form 144 part plus Schedule 13D cover
pages and structured Schedule 13G cover pages for issuer watches, and
manager 13F information tables mapped by issuer name (below);
congressional-report linking remains future #15 work
(see [social and copy sources](../research/social-and-copy-sources.md)).

Enable intake on `mantik serve` with a dedicated private journal and EDGAR's
required declared identity:

```
mantik serve --sec-copy-journal /absolute/private/sec-journal \
  --sec-edgar-user-agent "Mantik Research mantik@example.com" \
  [--sec-edgar-origin https://data.sec.gov]
```

There is no default User-Agent: EDGAR requires a declared
`"Name contact@example.com"` form, and fair access is at most 10 requests per
second (the client spaces requests at least 120 ms apart). The origin override
must be HTTPS, or loopback HTTP for a local test double, and sets both
`data.sec.gov` and `www.sec.gov`; it requires the journal flag.

Resolve a ticker to the CIK a watch must pin:

```
mantik sec-cik-resolve --ticker AAPL --user-agent "Mantik Research mantik@example.com"
```

An `sec-edgar` watch requires `account_id` to be a zero-padded ten-digit CIK.
The worker polls that CIK's EDGAR submissions feed every five minutes,
retains raw submissions and document responses in the SEC journal, and
processes at most 16 new filings per watch per cycle, newest first. A raw
record is named by its body's SHA-256 and the request that returned it, so an
unchanged answer is retained once, with the times it was first received;
earlier `raw-<time>-<random>.json` records are kept. Filing and
retained-observation markers in the journal make restarts idempotent.

A filing that cannot be read gets a filing marker with a `failure` reason, a
warning in the service log, and no further fetches. That covers a document that
does not parse, one over the 4 MiB limit, and an HTTP 4xx other than 403 and
429. Network failures, 5xx, 429 and 403 (EDGAR's rate-limit answer) fail the
watch and are retried; no marker is written while any document of the filing,
including a 13F information table, is unfetched. A filing with an activity
dated after the current time is also left unmarked and read again later.

What becomes a copy observation:

| Filing | Condition | Retained activity |
| --- | --- | --- |
| Form 4 / 4-A, code P | reporting-owner or issuer CIK is the watched CIK | `observed_fill` `reported` buy, plus `observed_holding` `snapshot` long/flat from post-transaction shares |
| Form 4 / 4-A, code S | same | `observed_fill` `reported` sell, plus holdings snapshot as above |
| Form 144 | issuer CIK is the watched CIK and its entity has exactly one ticker | `claimed_trade` `declared` sell — a proposed sale, not a fill |
| Schedule 13D / 13D-A (`SC 13D`, before December 2024) | watched entity has exactly one ticker (issuer watch) and the HTML cover page carries issuer, event date and aggregate shares | `observed_holding` `snapshot` long — first reporting person's aggregate beneficial ownership as of the event date |
| Schedule 13D / 13D-A (`SCHEDULE 13D`, since December 2024) | structured XML filing whose issuer CIK is the watched CIK and its entity has exactly one ticker | the same snapshot, with mapping version `sec-edgar-schedule13d-xml-v1` |

In a joint or group filing only the first reporting person is recorded, by name.
Others often report the same amount, but a parent or the group can report more.
"Beneficially owned" is the filer's cover-page figure: it can include shares
from warrants not yet exercised, or shares the filer may only vote under an
agreement. A zero or fractional amount is skipped. An XML filing without an
issuer CIK, event date or first person's amount is marked as unreadable and not
fetched again.

Older Schedule 13D filings are HTML, so the parser works on extracted cover text
and fails closed: a filing whose cover markers are absent (or a filer watch
whose entity has no single ticker to map the CUSIP-only cover) is retained
raw in the SEC journal and skipped without failing the watch, rather than
guessed at. Amendments are retained as distinct sources, as with Form 4.

| Schedule 13G / 13G-A | structured XML filing whose issuer CIK is the watched CIK and its entity has exactly one ticker | `observed_holding` `snapshot` long — first reporting person's aggregate beneficial ownership as of the event date |

Recent 13G filings are structured XML (the parser reads the cover header
directly and verifies the issuer CIK); older HTML/text 13G filings are
retained raw and skipped. Fractional aggregate share counts (some filers
report them) are likewise skipped rather than rounded. 13G holdings arrive
weeks after quarter-end and are research material: holdings snapshots never
derive follow proposals.

| Form 13F-HR / 13F-HR/A | manager (filer) CIK is watched; information-table issuer name maps uniquely to a watched ticker in EDGAR's tickers directory | `observed_holding` `snapshot` long — shares aggregated by CUSIP across managers at the reporting period end |

Form 13F information tables are sibling XML files of the primary document,
located through the filing index and retained raw alongside it. 13F rows
carry CUSIPs but no tickers, and EDGAR publishes no CUSIP→ticker map, so the
mapping is by issuer name: both the 13F name and directory titles are
normalized (case, punctuation, corporate-form words) and only an exact
unique match counts — multi-class issuers sharing a name (Alphabet
GOOG/GOOGL) and abbreviation variants (ALLY FINL) are skipped, with the raw
table retained. Only share rows (`sshPrnamtType` `SH`) are read: principal
amounts (`PRN`), option rows and fractional share rows are skipped. 13F
holdings are reported up to 45 days after quarter-end and are research
material only.

Other Form 4 transaction codes (grants, gifts, conversions), derivative
transactions, and fractional share counts are skipped rather than rounded;
their raw documents remain in the SEC journal. A price that is not exact in
whole cents is retained as an absent price claim (0), never rounded. The 144
symbol comes from the submissions entity tickers, so a multi-ticker issuer is
skipped as an ambiguous instrument mapping instead of guessed. Amendments
carry distinct accession numbers and are retained as distinct sources in this
version, not linked as revisions of the original filing.

Occurrence time is the economic event time (Form 4 transaction date; Form
144 notice/approximate sale date), and observation delay is computed from it
as usual — so a filing made two business days after a trade normally exceeds
a watch's at-most-one-day delay bound and is retained as
`observation_delay_exceeded` for research-selection purposes until a later
policy change addresses filing latency. Records are never silently dropped
for delay.

Announcement linking is candidate-only: when a retained, accepted,
non-deleted social announcement for the same symbol occurred between
`occurred_at - 24h` and ingestion, the latest such announcement is pinned as
the filing's `announcement` reference. Readback keeps the existing
`retained_reference_not_verified_correlation` status with
`announcement_correlation_verified: false`; symbol-and-time candidates do not
prove a post and a filing describe the same event.

The connector never sets capture-time `request_research` (copy research
selection remains the separate retained-record operation), never sizes a
follow order, and grants no admission, execution or qualification. Scoped
failures — submissions CIK mismatch (`account_identity_mismatch`), missing
account/filing (`account_unavailable`) and EDGAR outages
(`connector_unavailable`) — mark only the affected watch and fail the
`sec_copy_intake` readiness scope without stopping the process. Inspect it
with `mantik readiness --scope sec_copy_intake` and the `operations` view;
an `sec-edgar` watch view carries the same latest status and name, with
dispatch always false for this connector.

### Insider buying across all stocks (#15)

The watches above follow named filers. Market-wide intake reads every Form 4
filed with EDGAR and turns large open-market purchases by insiders into
research cases. It is research input only: it creates no copy watch, capture,
follow proposal, follow intent, order or decision.

It is off by default. Turn it on with the SEC journal and User-Agent flags:

```
mantik serve --sec-copy-journal /absolute/private/sec-journal \
  --sec-edgar-user-agent "Mantik Research mantik@example.com" \
  --sec-market-filings
```

**Source.** Every 10 minutes the worker reads EDGAR's current-filings feed,
`/cgi-bin/browse-edgar?action=getcurrent&type=4&owner=only&count=100&output=atom`,
on `www.sec.gov`. `owner=only` is needed because EDGAR matches the form type
as a prefix: `type=4` with other owner settings also returns 424B
prospectuses. It reads up to 5 pages of 100 and stops after the page that
reaches a filing it has already processed. The daily index was not used because EDGAR publishes it
overnight, up to a day after the filing; the feed shows a filing within
minutes. EDGAR does not document the feed's entry format, so the parser
rejects a whole page if any entry lacks an accession number, form, filer CIK
or acceptance time, and readiness reports the failure. Forms 144, 13D and 13G
are not read market-wide.

For each new Form 4 or 4/A the worker reads the filing index and then the
filing's XML document, oldest filing first, at most 120 filings a cycle. It
spaces its own EDGAR requests at least 500 ms apart (two a second, a fifth of
EDGAR's fair-access limit), and the shared client keeps every SEC request at
least 120 ms apart. A 403 or 429 (EDGAR's rate-limit answers), a 5xx or a
network error stops the cycle and is retried at the next one. EDGAR's
`company_tickers.json` is read once a day to map issuer CIKs to tickers.

**Retention.** Every raw response goes into the SEC journal, named by its
SHA-256. Each processed filing gets a filing marker under the scope `@market`
and a `market-*.json` summary of the decision. A filing with a marker is never
fetched again, including after a restart. A filing that cannot be read is
marked `unreadable` and not fetched again.

**What opens a case.** All of these must hold:

- the form is an original Form 4 (an amendment, 4/A, is recorded only);
- the filing's trading symbol is one of its issuer's tickers in EDGAR's
  tickers file;
- at least one reporting owner is an officer or director. A purchase by 10%
  owners alone opens no case: activist funds that hold 10% of closed-end
  funds buy them most days, which says little about the issuer;
- the non-derivative open-market purchases (code `P`, acquired) total
  **$100,000 or more** in the filing, counting only exact share counts and
  exact prices;
- EDGAR accepted the filing less than 23 hours ago.

At most **3 cases** open per New York calendar day. A qualifying purchase
after the third is recorded as `daily_limit` and never opens a case later.
Each filing is judged on its own: two insiders who file separately for the
same stock are not added together, but a joint filing reports them together
("Two directors bought …").

The case question names the buyers, the amount and the stock, for example
"Two directors bought $1.2M of XYZ on the open market. What in the other
evidence explains the purchase?". `mantik research` takes open research cases
first and asks this question.

Every processed filing is recorded with one outcome:

| Outcome | Meaning |
| --- | --- |
| `case_opened` | a research case was opened |
| `daily_limit` | qualified, but 3 cases already opened today |
| `case_capacity` | qualified, but the 256 cases this intake may hold are used |
| `below_threshold` | insider purchase under $100,000 |
| `not_insider` | purchase by an owner who is not an officer, director or 10% owner |
| `ten_percent_owner_only` | purchase by 10% owners, with no officer or director among the filers |
| `sale_recorded` | sales and no purchase; sales never open a case |
| `no_open_market_purchase` | grants, gifts, option exercises and other codes only |
| `amendment_recorded` | a 4/A; amendments open no case |
| `unmapped_issuer` | the issuer CIK has no ticker |
| `multi_ticker_issuer` | the issuer CIK has more than one ticker and the filing's symbol is none of them |
| `symbol_mismatch` | the filing's symbol differs from EDGAR's ticker |
| `stale_disclosure` | accepted 23 hours or more ago |
| `unreadable` | no Form 4 XML could be read; not fetched again |

**Limits on cases.** The intake may keep 256 cases working at once, in
Mantik's routing state. They do not count against the operator's 32 routing
definitions or 128 cases. When all 256 are used, qualifying filings are
recorded as `case_capacity` and readiness reports `sec_market_case_capacity`;
the terminal app warns at 80%. Only cases still working count: a finished case
moves to the archive (next section) and frees its place. Only the service can
open these cases: operator definitions cannot use the
`owned-sec-market-research` owner or source.

**Archive.** A case is finished when its research is written and the case is
closed (`mantik research` closes it). With `mantik serve
--automatic-paper-retention`, the retention worker checks every 10 minutes and
moves each finished case to the archive once it is more than 26 hours old. The
wait keeps the daily limit exact: it counts the cases a New York day opened,
and no day is longer than 25 hours. Nothing is deleted. The case's receipt
(question, accession number, issuer, purchase, document SHA-256), routing
input, trigger, runtime and closed case move to `mantik_social_archive` under
the kind `sec_case`, in one transaction with the routing state. The rows form
a hash chain numbered from 1: each names the one before it, and the routing
state's `sec_market_archive` mark (`count`, `head_sha256`) pins the head. Rows
cannot be updated or deleted, every row is checked against its own hash when it
is read, and a page is checked against the chain. A case whose routing input
the newest feed retention still names stays until a later retention leaves it
out; retentions since `mantik-feed-retention-v3` name no SEC inputs
([feed archives](feed-archives.md)). Without the flag nothing rotates and the
room fills as before.

A retry of an archived signal returns its archived receipt with
`duplicate: true`, even when the room is full; the same signal with changed
content is a conflict. The filing is not read again either, because its filing
marker stays in the SEC journal.

**Rollback.** PostgreSQL schema 138 widens the `kind` check of
`mantik_social_archive`. Older binaries refuse schema 138 when they start, so
they cannot read the new state. To go back, stop the service, restore the
database backup made before the upgrade and start the older binary. Cases
archived after the upgrade are not in that backup; their rows stay in the
archive table of the newer database, which the older binary does not read, so
keep that database until the cases are no longer needed.

**Readiness.** The `sec_market_intake` scope is `not_configured` without the
flag, `pending` (`sec_market_not_polled`) until the first cycle ends, and
`ready` (`sec_market_current`) after a clean cycle in the last 25 minutes.
It is `degraded` with `sec_market_stale` when no cycle has finished for 25
minutes, with the failure code (for example `connector_unavailable`) when the
last cycle failed, and with `sec_market_case_capacity` when the case room is
used up. It is separate from `sec_copy_intake`.

**Where to see it.** `GET /v1/sec-market-filings` lists the latest 100
processed filings with their outcomes, the threshold and the daily bound.
`GET /v1/sec-market-research` lists the cases still working, with the capacity,
the number of archived cases (`archived`) and the archive head
(`archive_head_sha256`). `GET /v1/sec-market-research/archive?before=N&limit=N`
reads one page of finished cases, newest first, at most 100; `next_before`
reads the page below. In the terminal app, the Social tab's "Insider filings"
section shows the filings, the working count of cases and the newest page of
archived cases.

Known limits:

- If more than 500 Form 4 filings arrive between two polls, the oldest fall
  out of the feed window and are missed. There is no daily-index catch-up yet.
- Purchases by different insiders in separate filings are not combined.
- Rotation needs `--automatic-paper-retention`; a case that is never closed stays working and counts against the 256.
- The feed, filing and tickers responses are kept in the journal for good;
  content addressing keeps one copy of each distinct response.

## Bounded follow proposals

A retained copy capture under a `bounded_paper_follow` watch can be selected
for a follow proposal with `POST /v1/copy-follow-proposals`, accepting only
`id`, `receiver_id`, `capture_id` and `capture_sha256` (the hash pins the
complete retained capture receipt). `GET /v1/copy-follow-proposals/{id}`
reads one canonical proposal back, from the archive if it moved there, and
`GET /v1/social-history` includes the working ones under `follow_proposals`.

Eligibility is checked by the owner at issuance and replayed: the capture
must be accepted under the current policy pin, within its observation-delay
bound, and be a `claimed_trade` in `declared` state or an `observed_fill` in
`reported` state with side `buy` or `sell`. Holdings snapshots, open orders,
retracted/reversed/cancelled activity, stale or disabled watches, and
research/decision-review behaviors are rejected. An exact retry of a
committed selection returns its original receipt without reading a clock,
even after the source is later retracted.

Sizing is independent of the source: `proposed_notional_cents` is the watch's
`max_order_notional_cents` bound, and `max_exposure_cents`,
`stop_distance_bps` and `max_holding_seconds` are copied from the same
bounds. The source quantity is retained on the proposal for audit with
`source_quantity_used_for_sizing: false` — a source assertion never sizes a
Mantik order. Proposals deduplicate canonically by evidence class and claim
group (plus the proposal method), so overlapping watches — for example the
same Form 4 seen through both a person watch and an issuer watch — produce
one proposal, referenced by later selections with
`follow_proposal_duplicate: true`.

A proposal's status is `pending_owner_admission` and every authority flag is
false.

The owner can then accept one canonical proposal with
`POST /v1/copy-follow-acceptances` (`id`, `receiver_id`, `proposal_id`,
`proposal_sha256`), read back with `GET /v1/copy-follow-acceptances/{id}`.
Acceptance rechecks at acceptance time that the proposal's capture is still
the current accepted source head under the same watch pin (superseded,
retracted, stale or policy-changed proposals are rejected), deduplicates
canonically per proposal, and validates the acceptance method pin
(`owned-current-copy-follow-acceptance-v1`) on replay. An acceptance's
status is `owner_accepted_pending_paper_admission` with the proposal's
bounds copied onto it; it is not paper admission.

This owner has no account, allocator or execution issuer: turning an
accepted proposal into an admitted, sized and executed paper position is
future work that must recheck current applicability, account exposure and
sizing at execution time.

The next step is read-only:
`POST /v1/copy-follow-acceptances/{id}/admission-preview` with
`{book_id, marks}` evaluates one acceptance against a capped book at the
supplied marks. It returns current symbol exposure, pending-buy exposure,
the proposed notional, projected exposure and whether that stays within the
acceptance's exposure bound, with explicit reasons (missing/invalid mark,
unavailable snapshot, book not admitting, insufficient long position for a
sell, projected exposure over the bound, book not dedicated to follow). Only
shares bought by copy follow count toward a copied sale. It grants nothing — every
authority flag is false — and a later execution step must recheck exposure
against the then-current book rather than trusting a preview.

Recording an admission outcome is the next retained step:
`POST /v1/copy-follow-acceptances/{id}/admit` with `{id, book_id, marks}`
recomputes the preview fresh from the current book (a caller-supplied
preview is never trusted), then appends a follow admission that pins the
recomputed preview's SHA-256 and carries its facts (book version, exposures,
reasons, evaluation time). Replay reconstructs the preview from the recorded
facts and verifies the pin, the acceptance/proposal bounds, the
within-bounds arithmetic, and fresh source applicability at the recorded
time; tampered facts fail replay. The record's status is
`admitted_pending_execution` only when the preview was within bounds,
otherwise `not_admitted` with the preview's reasons retained as audit
evidence. Admissions deduplicate per (acceptance, preview pin), so re-evaluation
after book state changes records a new evaluation. Every authority flag
remains false: execution must still recheck applicability and exposure at
order time.

Placing an intent is the final step:
`POST /v1/copy-follow-execution-intents/{id}/place` with `{id, fee, marks}`
(requires `--follow-paper-journal` +
`--follow-paper-credentials-file` + `--follow-paper-account-id` on serve;
without them it reports unavailable and posts nothing). Placement first
looks up the deterministic client order ID at the venue. An order already
there is retained as a placement and never reposted. Otherwise these checks
run before the POST, and each refusal returns 409:

- The acceptance has no other order, unless the venue or the book rejected
  it (`acceptance_already_placed`). One acceptance authorizes one order.
- The intent is at most one minute old (`intent_expired`), the same bound the
  exit worker puts on a quote. Its mark must equal the supplied one, so the
  mark is no older than that. Marks come from the caller and are not checked
  against a market feed.
- The source is still the current accepted head under the same watch pin.
- The preview and terms, recomputed from the current book, match the intent.
- The book is dedicated to copy follow (`book_not_dedicated_to_follow`): it
  has no distributor rebalance, incubation record or order from another
  sleeve. The follow broker keeps its own paper journal, and two journals
  trading one book make both fail with `ErrJournalBehindVenue`, which stops
  protective exits. Incubation likewise refuses a book with copy-follow
  orders.
- The portfolio risk check passes: the loss brakes, the halt, and the
  position, sleeve and cash limits. Copy follow is not a declared sleeve, so
  it shares the 5% incubation pool, about $100 on a $2,000 book. A copied
  sale is reduce-only and can sell only shares copy follow holds.

The order is reserved in the book before the POST. The outcome is retained
as a follow placement (`placed_pending_fill`, one per intent,
replay-validated against the intent chain) and read back at
`GET /v1/copy-follow-placements/{id}`. An order that reached the venue is
always retained, even if its source changed in the meantime, because its
stop and deadline are enforced from the placement. If the response is lost
and nobody retries, the follow-exit worker retains it, dated at its
reservation. Fills reconcile through the capped book's normal sync.

Fill status is derived read-time from the capped book:
`GET /v1/copy-follow-placements/{id}` returns the stored placement plus
`filled_quantity` (summed retained fills for its client order) and
`derived_status` (`placed_pending_fill`, `partially_filled`, `filled`,
`rejected`, `released`, or `unknown` when the book has no such order).
`POST /v1/copy-follow-placements/{id}/sync` with `{marks}` first runs the
capped book's broker sync (binds, fills, releases and terminal-order
handling exactly as incubation sync does), then returns the same derived
view. Sync grants nothing and retains no placement change — fills live in
the book, placements stay historical venue-outcome records.

Exits close the loop: `POST /v1/copy-follow-placements/{id}/exit` with
`{id, fee, marks}` syncs the book, then exits the remaining filled quantity
as a reduce-only sell only when a trigger holds — the intent's holding
deadline (`placed_at + max_holding_seconds`) has passed, or the mark is at
or below the intent's stop price. A not-yet-due exit returns 409 with the
deadline/stop facts and posts nothing. An exit sells at most the shares
copy follow still holds, and a halted book still accepts it.

Each exit order is a numbered attempt with its own client order ID, reserved
in the book before the POST, so a restart finds it instead of posting again.
While an attempt may still be working, the route returns that attempt. When
it has ended (rejected, expired or cancelled) and shares remain, the next
call starts the next attempt. Two attempts are never live at once. A working
exit is not cancelled or repriced; a sell the market has moved past waits
until its day order ends.

Each attempt is retained as a follow exit (`attempt` is omitted for the
first). Replay re-derives the sell limit from the recorded mark and rechecks
the trigger arithmetic; the source need not still be current. Read back with
`GET /v1/copy-follow-exits/{id}`; its fills reconcile through the same book
sync as the entry.

Exits can also be enforced automatically: `serve
--automatic-follow-exits --follow-exit-quotes-file <absolute independent
quotes JSON> --follow-exit-fee <fee>` (together with the `--follow-paper-*`
flags) starts the follow-exit worker, which polls every 30 seconds. Each
cycle it takes the retained buy placements that still hold shares, can still
fill, or have a working exit. It asks the independent quotes file (the same
format as the incubation safety quotes file) for one symbol at a time, so a
missing or stale quote stops only the follows in that symbol. Other symbols
the book has traded are valued at the book's last retained price. Due
placements then go through the same exit core as the manual route, with
deterministic selection IDs (`follow-exit-auto-…`). The wait before a new
attempt starts at 30 seconds and doubles to at most an hour.

Not-due and still-unfilled placements are skipped silently, and an entry
that ended with no fills is dropped. Any other failure, including a position
waiting for its next attempt, fails the cycle and surfaces under the
`copy_follow_exit` readiness capability (`/v1/readiness/copy_follow_exit`,
codes `follow_exit_current`, `follow_exit_stale`, `follow_exit_retry_wait`,
`follow_exit_cycle_failed`, …). With the flag off, exits remain manual and
nothing is posted on a timer.

Recording an execution intent is the next retained step:
`POST /v1/copy-follow-admissions/{id}/execute` with `{id, marks}` recomputes
the preview and derivation fresh from the current book and, only when ready,
appends an intent pinning the execution preview SHA-256 and its derived
quantity, limit and stop (recomputed from the mark by the shared terms
function; tampered terms fail replay). Intents deduplicate per
(admission, preview pin) and read back at
`GET /v1/copy-follow-execution-intents/{id}`. An intent is not a placed
order: placement behind the paper execution path, with its own reservation
and safety checks, remains the final step.

From an `admitted_pending_execution` record,
`POST /v1/copy-follow-admissions/{id}/execution-preview` with `{marks}`
recomputes the exposure preview and derives order terms read-time:
quantity sized from the limit price (5 bps through the mark, rounded never
less conservatively than the mark) so limit cost stays within the proposed
notional, a protective stop `stop_distance_bps` below the mark for buys,
and `max_holding_seconds` carried for the exit deadline. Any stale book
version, not-admitted status, or failed fresh preview blocks derivation
with named reasons and no terms. It grants nothing; placing the order
remains a later step behind the paper execution path. The journal changes add optional entry/command fields only;
historical entries and hashes are unchanged, and replay validates the
proposal method pin (`owned-current-copy-follow-proposal-v1`) for both the
selected and canonical captures at issuance, exactly as copy research
selection does.
