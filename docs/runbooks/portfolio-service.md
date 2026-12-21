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
| `Recurrence` | Optional New York [daily sessions](../reference/portfolio-sessions.md) within the approved outer dates. Requires automatic dispatch. |
| `Screen` | Optional [market screen](#run-a-recurring-market-screen) with account sizing, automatic dispatch and independent protection every 5–15 seconds. |
| `InboxFile` | Optional path to the current finalized signals, estimates and one requested dispatch. Omit when using native discovery. |
| `Discovery` | Optional native source rules for [finalized decisions and forecasts](../reference/portfolio-allocation.md#continuous-discovery). |
| `Sizing` | Optional [stock limits](../reference/portfolio-capital.md#account-relative-stock-limits) tied to fresh broker equity and available cash. Requires the bound Alpaca paper trader. |
| `AutoDispatch` | Derive the highest-ranked funded order from its original evidence. Requires a standing policy and protection. |
| `Reevaluate` | Reassess open positions during protective reviews. Requires protection. |
| `Protect` | Enable maintenance, cancellation, fill reconciliation and protective delivery. Leave false for observation alone. |
| `CredentialsFile`, `Journal` | Paper credentials for the bound account and the main book’s own journal directory for stock protection. Required together when authorizing stock exposure. |
| `GrantFile`, `Start`, `End` | Opt into checking exact approvals with protection enabled. The entry window includes its start and excludes its end. Omit both authorization paths to prevent all new entries. |
| `StandingFile`, `Start`, `End` | Allow eligible winners under one private [session policy](#approve-a-paper-session). Mutually exclusive with `GrantFile`. |

With protection enabled the service can cancel open entries and sell covered
holdings even when the grant is absent or the window has ended. Use the
original journal and binding across restarts. A review failure, unavailable
model or unreadable inbox leaves protection running. The simulator's
maintenance cycle has an empty recipe registry. It can fill, expire and settle
existing orders but cannot originate a new trade.

## Share an Alpaca paper account

To keep an existing scheduled cash book on the same paper account, create
one main stock book with `incubation --action init`. Use funding mode
`account_balance`, type `cash`, the same verified `BrokerAccountID`, and
`SharedParent` equal to the scheduled book ID. Set `OpeningCash` to the
approved slice, `DepositAmount` to `"0"` and `EveryWeeks` to zero.
Specify that same `SharedParent` in the portfolio binding. Keep a separate
order journal. Leave the original book, journal and supervisor in place.
Existing books retain their original funding terms.

Only a scheduled cash book outside forward trials can serve as parent.
One account can have at most one parent and one child. The child can
reserve portfolio entries and covered exits. It cannot take scheduled deposits
or run a second rebalance. A symbol previously reserved by one of the books
is unavailable for new purchases by the other.

To enlarge an unused slice, pause entry, reconcile the books and verify
the broker can cover both ledgers at the proposed balance. Check for
outstanding claims and orders. Deploy readers that support the allocation
event first. With an empty child at version zero, construct
`account.SharedAllocation` from the original config, approved total in USD
millionths and current UTC time. Apply that exact command at version zero
through `ApplyCappedBook`. Read back the event and settled balance before
arming a new policy. If the write is ambiguous, inspect the ledger first.
Never issue a second increase or downgrade to a reader that predates this
event. To pause, withdraw entry permission and leave protection running.

Before staging and again just before a purchase, the supervisor compares
the combined long positions with the paper broker. It requires no other
pending orders, an active USD account and enough broker cash for the two
ledgers, including unsettled proceeds and scheduled deposits due within
24 hours. Position marks used to replay cash confer no purchasing power.
The fee-inclusive order must fit the broker’s cash, buying power,
non-marginable buying power and effective buying power when reported.
Require a valid reported multiplier. Never multiply cash by a configured
maximum. The shared book remains cash-only even when Alpaca offers margin.
A mismatch stops new purchases. Keep protective exits running. Broker
reads are separate requests, so avoid manual trades on the account during
a session. The allocation view reports ledger capacity. Broker permission
is checked separately at submission.

## Supply retained Kalshi proposals

With the private database URL in the environment, run
`mise exec -- go run ./scripts/portfolio-inbox --book main-sim --sleeve main`
for a book and sleeve named `main-sim` and `main`. The command opens a
read-only database connection and evaluates the registered longshot recipe
at the current UTC clock. Capture successful output in a private file and
rename it atomically to the inbox path. Never publish partial output.
A controller combining stock and simulated contract inputs must assemble
one inbox before replacing it.

This producer supplies no return estimate, dispatch instruction or grant.
A maker bid does not establish an executable ask. A possible payout does
not establish an expected gain. Keep deferrals and quiet periods in the
session record. A funded entry requires independently verified, current
price and cost evidence and the exact authorization below.

## Approve a paper session

Keep the approval file under independent owner control. The evidence
producer must have no write access to it. Set `StandingFile` instead of
`GrantFile`, enable protection and set an explicit start and end. The
[standing policy](../../internal/service/portfolio_standing.go) has three fields.

- `Schedule` exactly matches all fields of the startup `PortfolioSchedule`,
  including any discovery, sizing and automation settings. Keep paths and
  credentials out of it.
- `Strategies` maps each allowed strategy ID to its exact `StrategyVersion`,
  `Sleeve`, `PlanVersion`, positive `MinNetEdgeBPS`, fee-inclusive
  `MaxEntryMicros` and `MaxHolding` in nanoseconds. The plan exit deadline
  must fit within this duration from the review.
- `MaxSessionMicros` caps gross new commitments across both venues and
  cannot exceed the policy’s remaining risk. Every reservation since the
  start counts, including manual, canceled, released and uncertain orders.
  For example, a $7 reservation leaves $3 of a $10 window even after a sale.
  Restarting does not reset the allowance. This bounds new commitments.
  Monitor losses and pre-existing positions separately.

By default a producer supplies the evidence, estimate and requested dispatch
in steps 1 and 2 below. Only the first funded winner can proceed. The
service generates its exact grant for that review, rechecks the policy and
inbox before submission and checks cumulative spend under the reservation
lock. A missing policy pauses entries. An unlisted strategy, a signal from
before the window or changed limits cannot use the old approval. Remove
the file to revoke authority. Protection and reconciliation continue.
Retain the approved file privately with the session record.

## Run an automatic paper session

1. Start with entries disabled. Set `Protect` and `Reevaluate` to true. Check
   recent successful review and protection times and reconcile both paper books.
   Keep the original broker journal available through restarts and after expiry.
2. Choose exactly one source. Supply an `InboxFile` with signals and estimates
   but no `Dispatch`, or configure `Discovery` and omit the file. With neither
   source the worker can only review earlier receipts. Use the same
   `ComparisonBasis` for all competing estimates.
   - For stocks, use `Discovery.Stocks` with one
     [rule per configured strategy version](../../internal/service/portfolio_discovery.go).
     Use the saved strategy hash and a documented prospective success assumption
     in basis points. Keep `Terms.ExpiresAt` and `Terms.Plan.ExitBy` unset.
     `Lifetime` and `MaxHolding` start at finalization. Set a target no higher
     than the registered target and a failure price at or below the stop.
     The [automatic decision worker](../reference/owned-paper-decisions.md#automatic-decisions)
     needs a matching registered feed, strategy and evaluation declaration.
   - For the promoted Kalshi simulator sleeve, set `Discovery.Kalshi` with
     `ModelVersion`, `Basis`, `MaxForecastAge`, `UncertaintyBPS` and
     `ExtraFeeMicros`. Only registered longshot decisions with a current
     matching weather forecast can receive an estimate. A resting order
     still requires separate fill evidence.
     For a small simulated book, set `Discovery.Kalshi.SingleContract` to
     `true` and pin the identity of `kalshi.PortfolioLongshotRecipe(true)`
     in the standing rule and any feedback policy. Record a new plan version
     and confirm the schedule matches before granting entry. The default
     recipe keeps its ten-contract maximum. Changing the option cannot
     resize an old intent or authorize it under a different identity.

     For an intermediate ceiling, leave `SingleContract` false, set
     `Discovery.Kalshi.MaxContracts` from 1 to 10 and pin the corresponding
     `kalshi.SizedPortfolioLongshot` identity. Zero keeps the existing
     recipe selection. For example, a fresh $100 simulator has $5 of
     aggregate exposure capacity. Five contracts fit before fees if the
     full reserve also fits. Holdings and resting orders consume capacity.
     Protection replays each position with its original recipe.

     The simulator checks the original request before portfolio allocation.
     On a $25 book its 5% limit is $1.25. Each buy consumes at least $1 per
     contract against this limit. Two contracts exceed it even with $2 of
     portfolio capacity. A single contract still needs sufficient remaining
     book capacity, source evidence, forecast edge and independent approval.
     Retained reviews distinguish `kalshi_book_cap` from unverified decisions.
3. To use account sizing, give `Sizing.StockGroup` a new name and list
   stock-only strategy IDs in sorted order in `StockStrategies`. Set
   `EquityBPS` and `CashBPS` against the paper account. `StrategyBPS` and
   `InstrumentBPS` apply to the resulting stock ceiling. Every percentage
   is between 1 and 10,000 basis points. Existing book, instrument, risk
   and session limits still apply.
   For [main cash stock sizing](../reference/managed-capital.md#sizing-the-main-stock-screen),
   set `Managed.StockRisk` in both copies of the schedule. Check the
   strategy caps separately from each rule's single-entry limit. With
   entries paused, verify settled funds, open risk, ownership, protection
   and the matching schedule before restoring the standing policy. To roll
   back, pause new entries and reconcile all reservations and fills. Keep
   protection running. A binary that predates managed orders cannot replay
   a book that has recorded them.
4. Set `AutoDispatch` to true only with an explicit session window and
   `StandingFile`. Keep `GrantFile` unset. The service takes the approved
   sleeve, plan version and holding limit from the standing rule. It copies
   the stop, thesis and exit deadline from the proposal. Stocks use the
   strategy target and the retained exchange calendar. A weakened thesis
   may trim up to half the funded quantity, rounded down to whole contracts
   or billionths of a share. A single contract cannot be halved.
5. Verify `GET /v1/portfolio-runtime`. An automatic session with no funded
   winner reports `idle`. A missing policy or a closed window pauses
   entry. A refused first choice never promotes a runner-up on that pass.
   Removing the standing file revokes new entries. Monitor position history
   and keep protection running until all obligations are reconciled.

The exact-grant procedure below remains available with an inbox and both
`Discovery` and `AutoDispatch` omitted. Native discovery can also run for
observation alone with both approval paths and `AutoDispatch` omitted.

## Hand off a completed observation

Stop the sampler and check its end time, exit status and last receipt.
Keep the original inbox and receipt unchanged. For a nonempty observation,
match the receipt digest to the bytes, the signal to the bound journal and
the final deferral to its expired entry deadline. Reject any dispatch,
unexpected signal, unaccounted allocation or mismatched book. Reconcile
broker activity, both books, holds, order journal and protective exits.
An expired timestamp alone cannot clear an obligation.

When flat, stage the new discovery configuration without `InboxFile` or
`GrantFile`. Keep its standing file absent. Confirm the previous source is
detached, the current decision set excludes expired inputs and independent
protection is healthy. Require a fresh complete sweep and current account
checks before enabling the new policy. Preserve the previous configuration
for rollback and never replay the expired input as a new opportunity.

## Run a recurring market screen

Use the existing main paper binding. Confirm the stock book, its parent,
the simulated sleeve, pending orders and cash agree before switching.
Keep the standing file absent during setup. Removing that file pauses
new commitments while protection continues.

1. Set the outer `Start` and `End` and enable `Recurrence.stock`.
   Add `Recurrence.kalshi` and `Discovery.Kalshi` for continuous simulated
   review of eligible contracts. Use the same comparison basis on both
   venues. Leave `Discovery.Stocks`, `InboxFile` and `GrantFile` unset.
2. Set `Protect`, `Reevaluate` and `AutoDispatch` to true. Set `Interval`
   to 10000000000 for ten seconds between protection passes. Supply
   `CredentialsFile`, `Journal`, `StandingFile` and the cash-only `Sizing`
   limits described above. Existing balances and budget fences still apply.
3. In `Screen.Models`, specify one to four distinct
   [daily templates](../reference/portfolio-models.md). Declare each
   strategy ID in both `Policy.Strategies` and the sorted
   `Sizing.StockStrategies`. The standing rule version is
   `stock-daily-model-v1`. The owner pins the entire model configuration
   through the schedule. Use a distinct plan version when changing it.
4. Supply `Screen.StockLimitMicros` per stock and, when enabled,
   `Screen.ContractLimitMicros` per contract market. The screen applies
   stricter instrument restrictions first, then the account-relative
   ceilings. It screens SPY but leaves its orders to the scheduled book.
   The request is at most one share. The allocator can reduce it to a
   fraction on eligible listings. Existing limits and the stock minimum
   can leave cash idle.
5. For daily performance reporting, supply one
   [feedback policy](../../internal/service/portfolio_feedback.go) per
   strategy in `Screen.Feedback`. Match the books, sleeves and versions,
   set `DeclaredAt` to the schedule start and keep each feedback cap within
   its allocation limit. The report is advisory.
6. Check authenticated `GET /v1/portfolio-runtime` before installing the
   matching standing policy. Confirm healthy protection and current clocks.
   `Screening` reports the universe, evaluated and qualified asset counts,
   last sweep, usable quote count, failed batches and candidates. A closed
   stock market, missing history, no eligible models and a failed read
   have distinct statuses. An absent or stale quote cannot authorize entry.
   `Screening.Daily` reports reviewed results and suggested future caps.

The service refreshes models hourly and again at 09:00 New York time.
It [reads IEX quotes](../reference/portfolio-market-feed.md) in rotating
batches during regular hours. Each review compares up to 64 fresh stock
candidates by net edge with eligible simulated contracts. A new candidate
wakes the reviewer, with a five-second minimum wait between passes and
a 30-second timer when quiet. One winner can proceed per review. The
service rechecks account capacity and the winning stock quote before
submission. The order always keeps the reviewed limit and size. The fresh
ask must be at or below that limit, the bid above the stop, the displayed
size sufficient and the net edge at or above the standing rule's minimum.
IEX moves its best quote many times a second, so a refused quote is read
up to four times over about a second. Other candidates arriving during the
check do not affect the winner.

`Refusal` in `GET /v1/portfolio-runtime` names the check that stopped the
last funded winner, such as `ask_above_limit`, `edge_below_minimum`,
`limits_changed` or `protection_unavailable`. The service log records it too.

Every completed comparison appends the finalized stock evidence, estimate
and allocation together. The active candidate set expires in memory.
Archived comparisons remain addressable by review ID. A restart rebuilds
the screen from source data and keeps prior claims charged. Each strategy
can reserve a given asset once per session. Position protection reads
held bids separately, even when the research worker is unavailable.
A bid halfway from the entry ask to the stop weakens the thesis and can
request one cumulative half trim. Stops, targets, deadlines and any
pending reductions still take priority.

While the screen holds stock, protection also records current bids in the
stock book when the last recorded price is older than a third of
`Budget.MaxAge`. Reviews need prices within `MaxAge`, so without this a
holding would stop every new entry. It skips a doubtful bid and never writes
during a review or entry.

IEX is one venue, and its bid can sit far below the market while its ask
stays put. A bid that would trim or stop a screened holding counts only when
the spread is at most 1% of the ask, or when the ask has also reached the
stop. Until a usable quote arrives, protection reports `unavailable` and new
entries pause. Deadlines and exits already triggered use any fresh bid. The
service log names each new protection failure and its recovery.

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
4. For manual grants, only an independently authorized operator or approval process may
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
