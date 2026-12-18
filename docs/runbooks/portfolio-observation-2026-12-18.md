# Shared paper portfolio observation, December 18, 2026

**At 15:37 UTC the recommendation was to pause new exposure.** The first natural proposal
failed verification. Keep protection running and the original evidence
intact. The observation window ended on schedule. No grant was issued and
there is no fill, return or qualification credit.

## Scope and controls

The owner approved the existing Alpaca paper account for a shared, cash-only
review and the isolated main Kalshi simulator for simulated proposals. The
scheduled parent retained exclusive ownership of SPY. The portfolio had a
separate logical child book on the same account. No transfers, margin use,
live venue orders or overrides were authorized.

| Control | Recorded setting |
| --- | --- |
| Build | Main revision `3a0a204a`, schema 154. Running image pin matched, seven host processes matched the installed CLI and 23 of 23 capabilities were ready at reconciliation. |
| Window | December 18, 15:00:00 inclusive to 15:30:00 exclusive UTC, with a 15-second review interval and independent protection. |
| Policy | Version 1, redacted policy fingerprint `89efa5425cb5` (first 12 hex digits of SHA-256 over the compact, sorted JSON policy). |
| Available capital | $1,000 shared authorization, $900 protected reserve, $75 stock ceiling and $25 simulator ceiling. $100 uncommitted and spendable under the book limits. |
| Risk and concentration | $10 remaining risk, $10 strategy ceiling and $10 for each of three groups. No instrument-specific override. No separate session drawdown or consecutive-loss trigger in this configuration. Zero authorized entry spend. |
| Stop authority | The owner or operator may halt intake and withhold or withdraw entry authority. Preserve independent exits. Stop on uncertain ownership, unexplained cash, stale or missing evidence or failed protection. |

The paper broker reported approximately $100,000 in cash at reconciliation.
The parent quantity exactly matched the broker's sole fractional SPY position.
Its scheduled buy filled at 14:46:04 UTC, before this window. The account
balance and margin buying power did not enlarge the portfolio limits.

## What ran

The single-use sampler started at 15:00:00 UTC and exited successfully at
15:00:03 after its first nonempty read. The one receipt matched the retained
inbox digest. This source sampled the bound simulator only. It supplied one
post-only longshot fade for ten contracts with a $0.94 limit, zero stock
signals, no comparative estimates and no dispatch. It did not continuously
poll both venues for half an hour.

The append-only journal recorded that signal at 15:00:08 UTC. Its decision
matched the inbox. The review records bound the same policy and books.
There were 119 reviews from 15:00:08 through 15:29:52, one event and 118
timer reviews. Repeated checks of this same opportunity count once.

| Result | Reviews | Evidence |
| --- | ---: | --- |
| Deferred | 59 | `unverified_kalshi_decision`. The underlying proposal checks recorded `missing_quote` eight times and `stale_evidence` 51 times. Both freshness limits were two minutes. |
| Expired | 1 | Entry expired at 15:15:03 UTC. The 15:15:04 review recorded `entry_expired`. |
| No input | 59 | No further candidate remained eligible for review in the window. |

The original request independently exceeded a native limit. The
[simulator exposure check](../../internal/kalshi/cycle.go) charges the
larger of the buy intent's $9.44 reserve estimate and $1 per contract.
That is $10 of exposure against a 5% book cap of $1.25 on the $25
simulator. The [entry check](../../internal/kalshi/portfolio_entry.go)
checks the original intent before portfolio sizing. It also enforces a
daily realized loss brake of $0.625 (2.5% of the initial book, below
the recipe's $25 brake). The [recipe](../../internal/kalshi/longshot.go)
limits each market and event to $10 and the sleeve to $50. The reserve
estimate never became a capital reservation.

The verification code covers multiple replay failures. The records do
not distinguish which upstream check failed first. Do not treat a missing
verified quote as proof that the exchange had no quote. No stock opportunity
was tested by this sampler.

Every allocation left $100 idle with zero assigned to either venue. The
reservation and position-review journals were empty. Neither book carried
a commitment. No new Alpaca paper order, simulated order, portfolio fill,
fee or exit required reconciliation. The simulator record matched its
pre-session fingerprint. The broker had no open order. Review and protection
were healthy, entries were disabled and no preview was pending.

The timer elapsed and its service stopped. The expired inbox remained intact.
Subsequent runtime reviews had zero inputs at reconciliation. The review
clock continues independently of the sampler. Do not restart the sampler,
replace the receipt or clear the inbox to satisfy a later preflight.

## Isolation and return to service

The earlier four rehearsal records remained intact. A separate scheduled
qualification plan arrived at 14:46:01 UTC before this window. The seven
forward trial records, simulator, monitored research timers and natural
coverage protocol fingerprints matched the pre-deployment comparison.
This observation grants no #169 rehearsal or #28 qualification credit and
does not score or alter the #514 observation windows.

Before resuming, reconcile the original decision with the bound recipe,
sleeve, book and point-in-time quote evidence. Check that the original
proposal fits the native book cap before relying on allocator sizing. Verify fresh evidence and
a compatible intake path under a separately authorized schedule. A later
session requiring an empty inbox must pause if this receipt is still bound.
Supply explicit loss and concentration limits before funding. Never extend
this session or turn a historical decision into a new order.

## Recovery record and rollback

The earlier disposable PostgreSQL 17 drill used candidate `d9a28d6b` and
previous build `310f9d6b`. It advanced a synthetic schema 153 parent to
154 with a shared child and simulator sleeve, then restored the backup into
a clean schema 153 target. The before, after and restored parent readback
hashes matched. The previous binary read the restored state. Separate
PostgreSQL contracts passed for competition, last-dollar contention and
reopen, review replay, simulator protection and expiry. These results cover
synthetic recovery. The deployed database was never restored during this
observation.

1. Keep entries disabled. Confirm the sampler is stopped, the original
   evidence is retained and protection is healthy. Check the broker, both
   books, journal, reservations, pending orders and position history together.
2. Hold uncertain submissions against capacity. Recover by original client
   ID and keep protective delivery available until each obligation is closed
   or a verified supervisor takes ownership.
3. If a service rollback is needed, retain the current evidence and database.
   Once flat and outside the stock session, restore the compatible schema 154
   release `1ef4a745` with its matching runtime, image pin, collector, CLI,
   utilities and preflight. Verify version, migration receipts, bindings,
   disabled entries, clocks, readiness and timers. Never apply the synthetic
   schema downgrade to the installed database.
4. For a database incident, fence writers and follow the
   [isolated restore procedure](backup.md#restore). Reconcile intervening
   activity before cutover. Repeat the [disposable recovery drill](portfolio-rehearsal.md)
   separately from the [service procedure](portfolio-service.md).
