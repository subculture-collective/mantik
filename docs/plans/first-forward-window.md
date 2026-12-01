# First forward window (#108): blockers and options

**Status: the owner approved option A1 and the B fix on 2026-12-01, including
the proposed 20:15 America/New_York publication rule (to be checked against
archived receipts first).** Nothing here has been implemented or declared yet.

## Why this note

Issue #108 asks for one declared forward window for an incubating base
strategy: run it to its end, assess it with `prospective-purged-day-sign-v1`,
and record the promotion or rejection. #92, which supplies the assessor, closed
on 2026-11-16. On 2026-11-30 I traced the full setup against `main` (`7993942`)
to start a window on 2026-12-02. With current code that window can't produce
an assessable result. The causes are below, with the code that shows each one.

## Blocker A: no strategy can enter a window

- A non-model strategy needs a gate decision with status `passed`
  (`internal/service/qualification_collection.go:121`). The `forward_only` route
  is refused for non-model specs (`internal/storage/strategy_gates.go:41`).
- The four base-library gates from the retained real-price check failed
  (`docs/reference/incubation.md:11`).
- The only caller of `backtest.WalkForward` is the private check script
  `scripts/gatecheck`. It hard-codes `Coverage: false, Availability: false`
  (`scripts/gatecheck/main.go:148`), so it cannot produce a passing gate even
  for a good strategy. There is no CLI that runs walk-forward trials.
- `Availability: true` needs a reviewed assumption about when Alpaca daily bars
  became available. The backfill records only its receipt time
  (`docs/reference/daily-backfill.md:41-46`).
- Qualification collection refuses model-driven strategies
  (`qualification_collection.go:117`). So the Opus analyst that #107 runs every
  session cannot be the #108 strategy either. Its `forward_only` family also has
  N = 0, which the assessor reports as `unavailable`
  (`internal/storage/forward_assessment_eval.go:29`).

## Blocker B: forced exits make the assessment unavailable

- The runner requests a code-driven flat target only once `HoldExpired` is true,
  meaning at or after `opened + max_holding` (`internal/forward/declaration.go:105`,
  `internal/service/incubation.go:326-330`). The exit fill therefore lands after
  the declared limit, and the assessor stops with `maximum_holding_exceeded`
  (`forward_assessment_eval.go:147`).
- Safety-worker exits run as protective incubation plans without a
  `Qualification` (`internal/service/incubation_workers.go:371-373`). Their fills
  stop the assessment with `incubation_or_unclassified_fill_in_window_owner`
  (`forward_assessment_eval.go:61`).
- So an episode counts only if the strategy itself goes completely flat
  within the holding limit. The shipped library defaults stay invested at gross
  0.7 and almost never do.

## Constraint C: the significance bar

The sign test is Bonferroni-corrected by the family's actual starts. A
walk-forward gate registers at least 2 folds × 3 candidates × 3 roles = 18
starts. At the maximum alpha of 10% (1000 basis points), a pass then needs about
8 of 8 positive holdout days, or about 17 of 20. That is intended. It means a
`failed` result is the likely honest outcome, and #108 accepts a rejection as a
valid result.

## Options

**A1: base strategy (recommended).** This keeps #108's scope.
1. The owner reviews a publication rule for Alpaca SIP daily bars. Proposal:
   session D's bar counts as available at 20:15 America/New_York on D. I would
   check that against archived receipts before relying on it.
2. A focused PR adds a `strategy-gate --action walk-forward` path built from
   `scripts/gatecheck`. It applies that rule and the coverage check, and uses
   the existing registry and gate declaration.
3. Declare one long/flat SPY candidate with two neighbours before any trial
   runs, then evaluate the gate. If the gate fails, that is a recorded result.
   #108 stays blocked, and the gate failure is reported rather than retried
   with new candidates, since each retry raises N.

**A2: model analyst.** Extend qualification collection to model-driven
strategies by replaying the retained analyst receipts, and count the
`forward_only` declaration as one start. This is a larger change (size L) in
the evidence path, and it changes what #108 qualifies.

**For B, needed under either option:**
- The forward declaration gains `exit_lead_seconds` (declaration v2, so v1
  hashes stay unchanged). The runner requests a code-driven flat once
  `at >= opened + max_holding - exit_lead`.
- A protective exit for a sleeve bound to a qualification plan is retained as a
  `qualification_plan` exit with the plan's benchmark, so its fill is classified.
- The holding check in the assessor stays strict.

## Proposed window, once A and B are resolved

| Field | Value |
|---|---|
| Book and sleeve | Existing `paper2000-analyst36` book, new sleeve; the analyst sleeves must be flat during collection |
| Benchmark | Existing cash strategy, index `1` retained each cycle |
| Window | 60 sessions from the first free session after the gate passes |
| Holding | `max_holding` 7 days, `exit_lead` 1 day |
| Assessment plan | `TrainEnd` = start, purge = embargo = 7 days, `HoldoutStart` = start + 14 days, alpha 1000 basis points |
| Minimums | 2 sessions and 2 independent decisions, net excess > 0, drawdown ≤ 5% |
| Cadence | One collection cycle per session at 14:45Z, using the prior completed daily bar; the supervisor runs while anything is exposed |

The shared paper account means the window runs sequentially with #107 and
#85. They share one broker account and must never run adapters concurrently.

## What this note does not claim

These are planning findings from code reading. They are not a run, an
assessment, or evidence about any strategy's performance.
