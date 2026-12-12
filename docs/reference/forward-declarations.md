# Forward strategy declarations

`forward-declaration` freezes a prospective evidence contract for a canonical
`strategy.Spec.ID()`. It uses the capped-book strategy runner introduced for
incubation, rather than extending the threshold runner's retained schemas.
A declaration and its eligibility response always have
`qualification_credit: false`. Minimums and the benchmark are requirements for
a later assessment; no results, assessment, promotion, or trading authority can
be supplied through this command. Automatic assessment and promotion are #92.

## Required pins

The JSON declaration contains:

- `id`, `family`, `strategy_id`, and the complete `spec` (name, code version,
  parameters, data kinds, warm-up and model-driven flag).
- `benchmark.strategy_id` and `benchmark.spec`, independently versioned from
  the candidate. A cash benchmark is a strategy whose targets are empty. The
  [collector](../runbooks/qual-collector.md#limits) needs the spec named `cash`,
  or `hold` with the stock as its `asset` parameter.
- `gate_id`, `book_id`, and `sleeve_id`. The existing gate must admit paper
  incubation, its canonical spec and family must match, and its account type
  must match the existing capped book. Registration retains a hash of the
  complete gate record and immutable book configuration.
- `window_start`, `window_end`, and `outcome_deadline` as RFC3339 timestamps.
  Registration must occur strictly before the start; an equal clock is refused.
- `min_sessions` and `min_independent_decisions` (each at least two),
  `minimum_net_excess` and `maximum_drawdown` as decimal return fractions, and
  `max_search_trials` as a prospective bound on the actual registry family.
- `max_holding_seconds` and `eligibility_ttl_seconds`, each from one second
  through 90 days; `max_holding_seconds` is zero for a declaration that
  [holds to its window's end](#holding-to-the-windows-end). Eligibility TTL starts at the window start. New target
  decisions stop at the earlier of TTL expiry and window end. With
  `min_sessions` of 126 or more, the TTL may be as long as the window.
- Optional `exit_lead_seconds`, from zero up to but not including
  `max_holding_seconds`. See [Exit lead](#exit-lead).
- Optional `hold_to_window_end`. See
  [Holding to the window's end](#holding-to-the-windows-end).

The window may last up to 90 days, or longer with `min_sessions` of 126 or more,
and start at most 365 days after registration.
The outcome deadline must allow the entire maximum holding duration after window
end; the tail can last up to 90 days. Entry, TTL, holding and outcome intervals
exclude their ending clock. Entry includes the exact window start. Exact write
retries return the original record and clock, including after expiry; a changed
benchmark, minimum, clock, strategy, or bound conflicts.

Registration captures **every strategy-trial start** in the family, with its
original spec, configuration, evidence class, parents and input hash. Failed,
crashed, abandoned and unfinished starts count equally. Outcomes cannot remove a
start from N. Memory registration uses the registry mutex; PostgreSQL uses the
same family advisory lock as trial starts. A new start beyond the predeclared
bound closes eligibility without rewriting the declaration. Existing gate
freshness rules remain independently enforced and can refuse new exposure even
while N remains below this declaration's maximum. A model's admitted
`forward_only` gate can have zero historical starts; this grants no historical
performance or qualification credit. Records are bounded to 2 MiB.

## Callable paths

The local command uses an explicit PostgreSQL environment variable, with no
implicit development or production database:

```text
mantik forward-declaration --database-env MANTIK_LOCAL_DATABASE_URL --id trend-forward-nov --action declare --input /tmp/trend-forward-nov.json
mantik forward-declaration --database-env MANTIK_LOCAL_DATABASE_URL --id trend-forward-nov --action show
mantik forward-declaration --database-env MANTIK_LOCAL_DATABASE_URL --id trend-forward-nov --action eligibility
```

The named JSON file must contain the complete reviewed declaration above. The
CLI obtains registration time from PostgreSQL after acquiring its locks;
`eligibility` uses the current clock. These commands never call a model or broker.

The authenticated loopback service provides the same boundary:

| Method | Path | Result |
| --- | --- | --- |
| POST | `/v1/forward-declarations` | Retain or exactly retry a declaration |
| GET | `/v1/forward-declarations/{id}` | Validated immutable record |
| GET | `/v1/forward-declarations/{id}/eligibility` | Current clocks, registry N and holding-expiry flag |

These routes accept no query parameters or client-supplied result fields.
Eligibility is a clock/search check, not evidence selection, a sample-sufficiency
verdict, a return calculation, or a claim that observations qualify.

## Runtime binding and multiweek positions

In an incubation input's strategy entry, set `ForwardDeclarationID` to the
retained declaration ID. The runner verifies its strategy/gate/book/sleeve pins
and retains the binding in the incubation plan. Later runs inherit that binding;
omitting it cannot detach the sleeve. Each new plan includes bindings only for
its requested roster. A flat inactive sleeve may be omitted; its binding remains
in history and is inherited if the same sleeve returns. Pending orders or filled
exposure still prevent omission. One declaration binds a sleeve for its
lifetime; use a new sleeve for a separately declared window. The exception is a
window that concluded `aborted_operational`, which releases its sleeve.

During the entry interval the strategy uses its ordinary target interface.
After entry closes, a position opened within the window can remain in a
no-resize `HoldExposure` state until its holding limit or outcome deadline.
This is distinct from the distributor's existing `KeepPositions`, which reuses
old target weights and can resize after a deposit. The explicit hold creates
no orders and keeps the old target weights for replay. The store refuses raw
nonzero target writes outside the entry interval, even if they omit the binding.

Owned fills replay by actual execution time when deriving the holding clock;
late discovery of an earlier execution cannot extend the deadline. Receipt
validation and the retained receipt journal remain unchanged. The clock starts
at the oldest continuously open exposure in the sleeve. Adding or partially reducing positions does not
reset it; fully flattening does. This is conservative across multiple assets.
Pre-window exposure must flatten before it can participate in this window.
Both the decision and execution clocks are checked. At holding expiry (or the
exit lead, when declared) or the
outcome deadline, the next run requests an explicit flat target without calling
`Decide` or loading strategy data. It still requires the existing paper gate,
current executable quote, order sizing, settlement and hard risk checks. It
cannot promise an actual fill or act while the runner is stopped. `sync` alone
reconciles fills; invoke `run` to request the clock-driven exit.

The book persists positions across sessions and weeks. Day-order fill clocks and
60-second quote freshness remain unchanged. Widening those would incorrectly
allow stale execution; they are separate from a filled position's holding time.
An eligibility check reads the retained book and actual registry; a historical
clock preceding retained book state is refused.

## Exit lead

Without an exit lead, the runner requests the code-driven flat only once the
holding limit has passed, so the exit fill always lands after the limit. The
[prospective assessor](forward-assessments.md) then reports
`maximum_holding_exceeded` and the window cannot be assessed.

A positive `exit_lead_seconds` makes eligibility report `exit_due` from
`opened + max_holding_seconds - exit_lead_seconds`. From then on, the runner
and the qualification collector request an explicit flat target without
calling the strategy, and no new entry or add is admitted. `hold_expired` still
marks the hard limit itself. The independent safety worker keeps flattening
only at that hard limit, as a backstop. A backstop exit of the window sleeve
is now classified by the assessor (#165): it closes the episode (at the benchmark
index of the latest qualification cycle) and counts as a day — usually a losing
one — instead of voiding the window, and it no longer blocks later
qualification collections for the plan. Safety triggers are per-sleeve: a
breaker, retirement, review exit, or expired clock flattens only its own
sleeve (unexposed sleeves are skipped, as in readiness); only book-wide
breakers (halt/kill/pause/reduce-only) flatten everything. The runner only
acts when it is invoked, so choose a lead longer than the interval between
runner cycles plus the expected time to fill. Declaring
`expected_max_cycle_gap_seconds` makes that enforceable: validation refuses
a lead that does not exceed the longest expected cycle gap.

A declaration with a positive lead is retained under schema
`mantik-forward-declaration-v2`; with a positive expected cycle gap, under
`mantik-forward-declaration-v3`. A declaration without either omits both
fields and keeps schema `mantik-forward-declaration-v1`, with its original
bytes and hashes.

## Holding to the window's end

A declaration with `hold_to_window_end: true` (schema
`mantik-forward-declaration-v5`) has no limit per position: a position is
held as long as the strategy says, until the window ends. [Forward
trials](forward-trials.md) use it. In place of the clocks measured from
`opened`:

- `exit_due` is true from `window_end - exit_lead_seconds` while the sleeve
  holds anything, and `hold_expired` from `window_end`. The runner flattens at
  `exit_due` and the safety worker at `hold_expired`, as above.
- Entry closes at `window_end - exit_lead_seconds` too, or at the TTL expiry
  if that is earlier, so the sleeve never buys after its exit falls due.
- The assessor reports `maximum_holding_exceeded` for a fill after
  `window_end`, unless it is a protective fill that reduces the position.

The declaration must set `max_holding_seconds` to zero and a positive
`exit_lead_seconds` shorter than the window, and cannot be a rehearsal. The
outcome deadline must still follow the window's end. Declarations without the
field keep their schema, bytes and hashes.

## Rehearsal declarations (#169)

A declaration with `rehearsal: true` (schema `mantik-forward-declaration-v4`)
is a labelled, non-qualifying window: it may bind and collect operational probe
strategies that are otherwise barred from forward declarations, it trades
in the shared book through the same collection path, and its assessments
report `rehearsal_complete` instead of `passed` — they never earn
qualification credit and can never promote. A probe has no gate alpha and no
search trials, so a probe rehearsal under the v2 policy stops before the
combined test and reports the reason `rehearsal_without_gate_alpha`. Use one to exercise the whole
forward path in natural time before a real qualification window.

## Compatibility and qualification boundary

Migration `0124_forward_declarations.sql` adds an append-only table and is
registered in normal storage bootstrap after schema 123. Update, delete and
truncate are refused. Reapplying the migration and reopening storage retain
both forward records and threshold records. Rollback of application code can
leave this additive table in place; do not delete its retained declarations.

Threshold declarations continue through the original v1–v13 dispatch with their
original hashes, validation and replay rules. Their one-day holding/admission
and 48-hour outcome-tail limits are unchanged. `strategy.Spec` aliases the shared,
dependency-free canonical identity type; its hashing algorithm is unchanged.
New optional book/distributor fields omit zero values from JSON so legacy
journal and sizing hashes keep their original representation.

Incubation plans, modeled fills, real quote assertions, synthetic fixtures and
forward eligibility remain distinct from qualification. No incubation return,
trial status, declaration or eligibility flag earns qualification credit. The
[prospective assessor](forward-assessments.md) uses a separate immutable
pre-window policy and distinct qualification execution events; v1 declarations
and incubation plans retain their original hashes and qualification boundary.
