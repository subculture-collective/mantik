# Forward sensitivity report

Run `mise exec -- go run ./cmd/forward-sensitivity < snapshot.json` offline.
Supply one JSON object with four arrays of retained records. Include every
book in both registration arrays, even trials without outcomes.

| Key | Record | Fields used |
| --- | --- | --- |
| Stocks | forwardtrial.Trial | id, admitted_at |
| Kalshi | forwardtrial.KalshiTrial | id, declared_at |
| Assessments | forward.Assessment (forward-only) | TrialID, At, Status, Reason, Programme, ProgrammeTotal, Level, AlphaT, Daily |
| Outcomes | forwardtrial.KalshiOutcome | trial_id, at, status, reason, assessment (programme, programme_total, level, t, returns) |

The JSON output has one row per assessment or retry, then one per outcome.
OriginalK always comes from ProgrammeTotal. UniqueK counts distinct recorded
IDs. RegisteredK counts distinct stock and Kalshi IDs admitted or declared
through that row's timestamp. Retries add no registrations. Outages do not
remove trials. DuplicateIDs identifies repeated programme entries.
MissingFromRecord lists registered IDs absent from the assessment.
MissingFromRegistry lists the reverse. Check snapshot completeness and
timestamp ties before interpreting differences. No count repairs a verdict.

## Fixed diagnostic protocol

Use daily excess in date order for stocks and event returns in retained
order for Kalshi. Compare the full series with consecutive nonoverlapping
blocks of five observations from the start (one trading week for stocks).
Average within each complete block. Tail counts observations omitted from
the block calculation only. For each series divide its mean by its sample
standard error. Fewer than two observations or two complete blocks, zero
variance and missing assessment evidence yield unavailable comparisons.
RecordedT retains the original statistic separately because saved stock
returns have only twelve decimal places.

Recover the family level from Level times OriginalK. Use the programme's
one-sided normal cutoff at that level divided by OriginalK and again at a
fixed budget of 100 trials. This round stress scenario is independent of the
observed series. Counts above 100 exhaust it. DependenceEffect changes only
the statistic at OriginalK. BudgetEffect changes only the cutoff for Plain.
Block.AtFixedBudget combines both changes.

In the synthetic test, five zeros followed by five twos give plain t = 3
and block t = 1. At 5% and K = 1 the plain statistic clears 1.645.
Blocking reverses that result, as does the fixed cutoff of about 3.291.
The seeded independent example clears both cutoffs with both statistics.
Neither example establishes performance. Blocks can still be correlated,
and two blocks give a noisy estimate. These comparisons describe threshold
crossings only. Status and Reason remain authoritative, including outages.

The owner must decide whether to cap future experiments in advance and
how to allocate error across repeated looks and future families. An
adaptive K alone gives no unlimited testing guarantee. This offline command
has no qualification, storage or trading authority.
