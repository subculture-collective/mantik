# Compare paper entries before they expire

`portfolio.Allocate(at, policy, books, owners, candidates)` returns one offline
plan. It [reconciles both books](portfolio-capital.md) once and checks every
[trade proposal](trade-proposals.md) at that same instant. An expired entry
stays expired. No outcome, qualification result or later price enters the
comparison. The plan grants no admission, reservation or routing authority.
Existing research windows, trading gates and protective exits are unchanged.

## What the caller supplies

- Supply the policy ID, budget with reserve and venue limits, remaining risk
  after existing obligations, and gross limits by strategy ID, instrument and
  correlation group. All amounts use integer USD millionths. Zero permits no
  increase. There are no funded defaults.
- Identify each instrument by portfolio venue and symbol. Both Kalshi sides
  share one cap. Declare every overlapping group, or an explicit empty slice.
  Affirm entry eligibility and, for fractional stocks, broker support for
  fractions. The caller must check these facts independently.
- Map every statement commitment ID to its original opportunity, strategy and
  symbol in `owners`. Pending and deployed amounts count against every relevant
  limit. Released amounts do not, but the opportunity remains spent. Missing
  classifications, invalid limits, conflicting simultaneous quotes for the
  same side and duplicate candidate IDs fail the cycle without a partial plan.
- Supply a nonnegative fee bound tied to the quote ID, including any venue
  rounding charges. It must cover any funded size through the full request.
  A zero bound explicitly asserts no charge. The planner uses the whole bound
  even on a reduction.

## Ranking

Use one versioned `ComparisonBasis` that fixes the horizon, cost assumptions
and method for estimating net gain per dollar at risk. Each comparison must
come from the cited pretrade evidence and match the entire opportunity. Its
`NetEdgeBPS` is an integer estimate in basis points under that method, valid
throughout the permitted entry terms and sizes. Leave the comparison absent
when a strategy supplies only a raw score, probability or incompatible horizon.
The planner cannot authenticate evidence or validate a caller's normalization.
Retain the original policy, statements, attributions and candidates for replay.

Only actionable entries with matching evidence, a positive comparable estimate,
usable fees and eligible instruments compete. Higher estimates go first.
Equal estimates use ascending opportunity ID. The remaining entries follow in
ID order with the first blocking reason. A stale or incomparable proposal
cannot displace a fresh one.

## Sizing and reasons

Each entry takes up to its request at the checked ask. A
[post-only Kalshi entry](kalshi-portfolio-routing.md) uses its lower bid
for sizing and shares the same displayed depth cap. The smallest remaining
limit controls sizing. These limits include the shared budget after reserve,
available venue cash, venue cap, remaining risk, strategy, instrument and
every applicable group. Legacy policies charge the full possible loss of the
long entry including fees. Entries on the same side also share displayed ask
depth.

An approved managed policy can set `Entry.StockRisk`. In that mode a stock
candidate supplies `StockRiskMicros`, its conservative loss per share from
the executable entry to the retained invalidation price. It must be positive,
at least that entry-to-stop distance and no more than the executable ask.
Capital, cash, venue, strategy, instrument and group limits still charge the
complete fee-inclusive purchase cost. Only remaining risk and the per-trade
risk limit charge the rounded-up stock loss plus the full fee bound once.
Kalshi still charges its full possible purchase cost as risk. The allocation
retains both the stock loss per share and the funded total `RiskMicros` for
replay. A malformed or missing stock risk defers with `invalid_stock_risk`.

For retained stock commitments, the caller carries that original total risk
in `Attribution.RiskMicros`. A positive value is charged conservatively even
when it exceeds current deployed cost. A historical or unclassified stock
commitment without a risk amount charges its full pending and deployed cost.
This permits a rollout without inventing an exit or understating existing
exposure.

Subtract the fee bound before sizing. The offline `Allocate` planner
rounds down to billionths of a share for fractionable stocks or whole
units otherwise. It checks the $1 stock minimum on exact notional before
rounding cost up to microdollars.

Shadow reviews, retained reviews and both paper routes use `AllocatePaper`.
The supervisor still checks marked equity, sleeve exposure, settlement and
broker balances before submission. Those controls remain independent from
allocation sizing and from retained downside estimates.

For fractional stocks it rounds the quantity down to the largest size
whose limit cost is an exact number of microdollars. The reason
`stock_cost_precision` records this adjustment. The $1 minimum still applies
after sizing. Any remainder stays available to the next candidate.
For example, with $4.0279 left after fees at $99 per share, the paper
book can reserve 0.040685 shares for $4.027815, leaving $0.000085.

Kalshi always requires whole contracts. Every funded row consumes capacity
before the next one. The combined totals must pass `Snapshot.Fits`.

An `allocated` row met the request. A `reduced` row records the limiting
constraints. A `deferred` row spends nothing. The plan reports both venue
totals, unused budget and remaining risk. A new cycle needs fresh inputs.
Independent calls cannot prevent concurrent reservations.

In the synthetic replay, $4 of shared capital with a 50¢ reserve leaves
$3.50. With equal estimates, stock opportunity `a` gets one $3 share and
Kalshi opportunity `b` gets one 40¢ contract plus a 10¢ fee bound. Raising
only the second pretrade estimate puts it first. Four contracts plus fees
use $1.70 and the stock gets 0.6 shares. Reversing the inputs changes neither
decision. Run `mise exec -- go test ./internal/portfolio` to replay the
fixtures. They provide no performance evidence.

## Shadow reviews

`service.NewShadowCycle(binding)` opens one in-memory observation window.
Call `Review(ctx, reader, review)` serially with `ShadowEvent` for a delivery
or `ShadowTimer` for a scheduled review. Both paths use the same source IDs.
The zero value is disabled. No worker, schedule, account change, reservation
or order follows from a review.

1. Pass an owner-replayed finalized stock entry and its pinned definition to
   `ShadowStock`, or a recipe spec and one retained `kalshi.RunRecipe` decision
   to `ShadowKalshi`. Supply the original `ShadowTerms` on each delivery.
   The stock key uses receiver and decision ID. The Kalshi key uses canonical
   recipe identity and intent ID. Keep the original records for inspection.
   The adapters check their fields but cannot establish custody on their own.
2. Deliver the signal with its receipt time. Stock quantity, price ceiling,
   stop and quote age respect the definition. Kalshi quantity, side, limit,
   book age and expiry respect the recipe and intent. A single post-only buy
   is deferred with `post_only_requires_maker_model` because it cannot take
   the ask. The adapter refuses to split multi-leg decisions.
3. Supply normalized quotes and pretrade costs. Each cost names
   `signal.Opportunity().ID` and the quote ID and carries the comparison
   basis, net estimate and fee bound described above. Use immutable IDs.
   Send only evidence available at the review clock. Future rows are ignored
   and must be delivered again when available. A cost must be observed at or
   after the signal and quote availability. The latest observation wins,
   breaking ties by later availability then lexically greater ID. A price
   change needs a new quote ID and matching cost. Without that cost an
   otherwise eligible entry is deferred with `missing_quote_cost`.
4. Supply current limits and commitment owners. The policy ID and budget
   must match the binding. Each review reads both books again and allocates
   from scratch, including on an empty timer tick. The readback includes
   the snapshot hash, ranked plan and timing by opportunity ID. Subtract
   source time from earliest receipt to measure delivery delay and receipt
   from evaluation to measure waiting time. Expiry uses the original window.
   A delayed delivery at the deadline records `entry_expired`.

Clocks cannot go backward. A review and its window each allow up to 256
sources, 256 quotes and 256 cost records. Conflicting IDs, overflow or a
failed snapshot or allocation return no plan and leave the window unchanged.
Keep the readbacks outside the cycle. To start another window, replay any
still-open sources with their original receipts and current evidence.
Deduplication lasts only within the window.

Run `mise exec -- go test ./internal/service -run '^TestShadow'` to replay
synthetic deliveries, timer retries, repricing and a paused simulated book.
These observations give no qualification or performance credit.

## Retained reviews

`service.ReviewPortfolio` compares pending entries from both venues under
one explicit policy. It starts no worker and cannot grant trading authority.
The only writes are to the private review journal. The service lifecycle,
operator display and any approved dispatch belong to #577.

1. Record each delivery before the first review. `RetainStockSignal` reads a
   finalized decision and its pinned strategy by decision ID.
   `RetainKalshiSignal` saves one recipe decision and its version. Supply
   explicit entry and exit terms and the original receipt time. Redelivery
   returns the first receipt. A changed proposal under the same ID fails.
2. Use `RetainPortfolioEstimate` for a pretrade estimate from the owner.
   Cite the opportunity, evidence and quote IDs. Use the stock execution
   quote's source SHA-256 or the Kalshi book SHA-256. The owner supplies
   the common comparison method and net estimate. A fee bound of zero must
   be explicit. The service derives no edge from prices or outcomes.
3. Supply a unique review ID, `ShadowEvent` or `ShadowTimer`, the review
   clock, current policy and recipe implementations keyed by recipe identity.
   Keep the clock monotonic. The review reads the reserved snapshot under
   the portfolio and book locks. It attributes orders, holdings and claims
   from native entries and position bindings. If a commitment cannot be
   classified, every entry waits. An opportunity with a reservation history
   cannot compete again, even after release.
4. A stock quote must match current regular-session coverage and have
   documented share sizes. A Kalshi decision must replay against the bound
   sleeve, including fee evidence, depth and market close. Changed Kalshi
   terms require a new decision. A changed stock quote requires a matching
   estimate. Missing or incompatible evidence leaves the entry unfunded.

After interruption, run another review against the same journal. It reads
receipts still pending at the last completed review and any new deliveries.
An entry that expired in the meantime appears once with `entry_expired`.
A concurrent append invalidates a stale writer. Retry with fresh inputs.
If only the acknowledgement was lost, repeat the same ID, clock, trigger
and policy to retrieve the committed comparison.

`ReadPortfolioReview` checks the retained digest and reruns sizing from the
saved inputs without querying later evidence. An empty review ID returns
the latest completed comparison. Inspect `Inputs` for receipt
times, source references and estimates. Each row in `Plan.Decisions` keeps
the request in `Check.Proposal.Quantity`, the funded amount in `Quantity`,
the deadline in `Check.Proposal.ExpiresAt` and the reasons in `Reasons`.
Keep this account evidence private. A saved plan never refreshes a quote,
reserves cash or submits an order.

Run `mise exec -- go test ./internal/service -run '^TestPortfolioReview'`
for the synthetic comparisons and `mise exec -- make test-integration`
for the disposable PostgreSQL contract.

## Continuous discovery

`service.PortfolioDiscovery` is an opt-in, read-only source producer for the
portfolio runtime. It never creates an approval, reservation, order or
position. The runtime still retains each returned signal and estimate before
it allocates any capital.

Stock rules name one immutable strategy version and a prospective payoff
assumption. They set the entry lifetime and maximum holding interval relative
to the finalized decision. At each review discovery reads the native decision
catalogue, keeps only the newest decision for each strategy version and source
registration, and replays it through the pinned strategy. A newer abstention
therefore removes an older candidate. Discovery accepts only the current
regular-session execution quote selected from retained coverage. It calculates
the net edge from the configured success rate, target, failure price, spread
allowance and conservative fee bound. The resulting estimate cites the final
decision and exact quote. A missing quote, stale decision, invalid payoff or
nonpositive net edge produces no entry.

The Kalshi producer reproduces current longshot decisions from the bound
promoted sleeve. Its explicit rule names one retained weather-forecast model,
a maximum forecast age, an uncertainty deduction and a conservative extra fee
per contract. It accepts only a prediction recorded before the review and the
market close, tied to the decision's ticker and close time. It uses the current
replayed bid limit for a post-only order or the ask for an immediate purchase.
The recipe fee bound stays on the order. The extra allowance reduces estimated
edge only. A missing, stale or wrong-version forecast, an unavailable quote or
a nonpositive fee-adjusted edge produces no entry. The producer retains one
opportunity per recipe, market, side and unchanged book, so a timer tick cannot
create a second candidate from the same retained book. A changed book is a new
quote and must pass the complete forecast and fee check again. Discovery never
uses a later outcome or treats a market price as a probability estimate.

The forecast estimates the settlement payout. A protective sale can happen
earlier, so this estimate cannot predict the price of that sale. The plan
exits by the earlier of market close and five minutes after entry expiry.
Allow for early exit costs in `ExtraFeeMicros` and assess actual fills
separately.

Run `mise exec -- go test ./internal/service -run 'Test(DiscoverPortfolio|NativeAutomaticMaker|PortfolioRuntimeStock)'`
to verify the synthetic retained-decision and quote path.
