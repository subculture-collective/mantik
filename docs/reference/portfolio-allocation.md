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

Each entry takes up to its request at the checked ask. The smallest remaining
limit controls sizing. These limits include the shared budget after reserve,
available venue cash, venue cap, remaining risk, strategy, instrument and
every applicable group. The planner charges the full possible loss of the
long entry including fees. No stop, intended sale or opposing outcome offsets
that charge. Entries on the same side also share displayed ask depth.

Subtract the fee bound before sizing. Round down to billionths of a share
for fractionable stocks or whole units otherwise. Check the existing $1
stock minimum on exact notional before rounding cost up to microdollars.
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
