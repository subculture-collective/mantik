# Checking a paper trial session

Use this procedure for new observations. Keep earlier protocols, reports and
samples unchanged. This checks continuity of supervision and reconciliation.
It gives no qualification credit and grants no trading authority.

## Collect four private samples

Use the New York exchange calendar. Start within five minutes of each slot.
For a full day the slots are 09:20, 09:55, 13:00 and 16:10 New York time.
On a half day take the third sample halfway through the session and the last
one ten minutes after the close. Skip full holidays.

Keep a private JSON document per book and date, outside Git. Use mode 0600.
Set `Date` to the New York date in YYYY-MM-DD form, `Book` to the trial book
and `Samples` to an object keyed by `before`, `early`, `middle` and `after`.
Leave a missed sample absent. Each sample has the following fields.

| Field | Evidence |
| --- | --- |
| `Operations` | The authenticated `GET /v1/operations` response as read at that slot. Keep its timestamps. |
| `TimersOK` | True only after checking the expected timer, latest scheduled collection result, supervisor, safety quote process and any failed units. Distinguish an upcoming run from a missed one. |
| `Reconciled` | True only after comparing the trial book with its own paper account and journal as described below. |
| `Exposed` | Stock symbols with nonzero holdings or pending orders. Supply an empty list for a confirmed flat book. |
| `Fresh` | Independently checked symbols with a correctly bound quote, positive two-sided prices and sizes, valid spread and receipt clock, and an observation within the safety minute. |

Match targets to orders by sleeve and client order identity. Match each
partial fill once by activity identity, time, quantity, price and fees.
Check pending exits, unexplained submissions, positions and cash against the
broker. Record refusals, skips and a decision to hold separately from a fill.
Check the collector's `unavailable` entries even when it staged other sleeves.
Keep private identities and source pages in the audit directory. Never
substitute the main account's SPY holding for a trial or benchmark fill.

## Evaluate the day

Run from the repository with the pinned Go toolchain. The command reads only
standard input. The result omits account identifiers and symbols.

```sh
mise exec -- go run ./scripts/trialcheck < "$HOME/.local/state/mantik/trial/day.json"
```

Inspect `Gaps` and the latest monitoring counts. A missing, late or ambiguous
sample, unconfirmed timers or reconciliation, a stale worker, an uncovered
position, failed or missed reviews, or a stalled session counter prevents a
clean report. The command checks both worker records and counts the shared
cycle once. It relies on the operator's broker and quote checks. It cannot
authenticate an edited sample or prove fills from a heartbeat.

If a gap remains, identify the affected symbol, last good review, elapsed
failure time and pending obligations in **System → Health**. Keep protection
and reconciliation running. Do not retry an ambiguous order, restamp old
quotes or rerun a missed opportunity. Check the next ordinary cycle and
retain its separate result. Off-hours heartbeats do not prove regular-session
quote availability.
