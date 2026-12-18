# Paper portfolio service

Leave `MANTIK_PORTFOLIO_RUNTIME_FILE` unset to disable the new workers.
Installing the build leaves every existing entry, protection and research
setting alone. The portfolio service can route only to the Alpaca paper
adapter and the local Kalshi simulator. It never starts a research window
or uses later returns to authorize a trade.

See the [disposable rehearsal and rollback procedure](portfolio-rehearsal.md) before cutover.

## Choose the operating mode

Have the owner approve the paper books, policy, limits, schedule and stop
authority before enabling either venue. Keep trial and observation books
separate. Supply the service with an API token of at least 16 characters.
Use absolute paths in a directory controlled by the owner. The service reads
one strict JSON object from each file, owned by its user with mode 0600.
Replace files atomically. Keep credentials, journals and approvals private.

Set `MANTIK_PORTFOLIO_RUNTIME_FILE` to the startup document. The JSON
fields follow [portfolioConfig](../../internal/cli/portfolio_runtime.go) and
[PortfolioSchedule](../../internal/service/portfolio_runtime.go). Supply
timestamps in UTC RFC 3339, durations as integer nanoseconds, and dollar
amounts as integer millionths of a dollar.

| Field | Meaning |
| --- | --- |
| `Binding` | The explicit [budget, policy version and two account bindings](../reference/portfolio-capital.md). Supply the reserve and both venue limits even when zero. Use one promoted Kalshi sleeve without a recipe. Never run the ordinary Kalshi cycle on the same book. |
| `Policy` | The [allocation policy](../reference/portfolio-allocation.md) with the same budget and version, comparison basis, remaining risk and strategy, group and instrument limits. Instrument keys use venue/symbol. |
| `Interval` | Between 1 and 60 seconds in nanoseconds. Each loop waits this long after a pass. Choose an interval shorter than the expected entry and quote lifetimes. |
| `InboxFile` | Optional path to the current finalized signals, estimates and one requested dispatch. Without it the service reviews only previously retained inputs. |
| `Protect` | Enable maintenance, cancellation, fill reconciliation and protective delivery. Leave false for observation alone. |
| `CredentialsFile`, `Journal` | Dedicated paper credentials and original journal directory for stock protection. Required together when authorizing stock exposure. |
| `GrantFile`, `Start`, `End` | Opt into checking exact approvals with protection enabled. The entry window includes its start and excludes its end. Omit the grant path to prevent all new entries. |

With protection enabled the service can cancel open entries and sell covered
holdings even when the grant is absent or the window has ended. Use the
original journal and binding across restarts. A review failure, unavailable
model or unreadable inbox leaves protection running. The simulator's
maintenance cycle has an empty recipe registry. It can fill, expire and settle
existing orders but cannot originate a new trade.

## Review and release a decision

1. The trusted producer supplies a [PortfolioInbox](../../internal/service/portfolio_runtime.go).
   Stock rows name the finalized decision and its terms. Kalshi rows supply
   a registered recipe identity, decision and terms for replay. Each estimate
   names the source, evidence and exact quote, its observation and availability
   times, comparison basis, net edge and explicit fee bound. The worker
   records receipt time once. Changed inputs cause an event review on the
   next pass. Repeated inputs use a timer review. Missing estimates defer
   entries. No built-in model invents estimates.
2. To preview the first funded opportunity, supply its `OpportunityID`,
   `Sleeve`, effective proposal `Terms`, position `Plan` and, for a stock,
   the exchange `Session` in [Dispatch](../../internal/service/portfolio_dispatch.go).
   Omit `ReviewID` and `ApprovalSHA256` from the inbox. A changed quote,
   elapsed deadline or revised competition requires a new review.
3. Read authenticated `GET /v1/portfolio-runtime`. Inspect the review and
   protection timestamps, entry state and latest retained allocation. Check
   `GET /v1/portfolio-overview` for outstanding claims and venue limits, and
   `GET /v1/position-history` for fills and protective requests. The overview
   must use the same binding if an overview file is also configured.
4. Only an independently authorized operator or approval process may
   publish the exact `Preview` object with `ReviewID` and `SHA256` to
   `GrantFile`. The digest binds the startup schedule, original review,
   proposed plan and native approval. Keep the approval writer separate
   from the evidence producer. The HTTP interface has no write route.
   The worker checks the winner again against a fresh shared review and
   requires recent successful protection. A grant permits one opportunity.
   Each subsequent entry requires a fresh comparison and approval.

Remove the grant to pause new exposure. Continue to monitor both books.
An entry status of `reconcile` means the attempt needs investigation.
Compare native orders, fills, outstanding reservations and position history
using the retained IDs. Never clear a journal, free an ambiguous claim,
replace a submission ID or resubmit to repair a missing acknowledgement.
A stop may need later market depth before it can execute. Keep protection
running until every order and position is reconciled.
