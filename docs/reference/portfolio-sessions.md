# Recurring paper portfolio sessions

A standing paper policy may select recurring daily entry windows while keeping
an explicit half-open `Start` and `End` owner range. A recurrence never extends
that outer range, and revoking the standing policy still blocks new entries.

```json
"recurrence": {"stock": true, "kalshi": true}
```

`stock` uses the full NYSE regular session in New York time. It excludes
exchange holidays and uses the 13:00 New York early close when applicable.
`kalshi` is optional and uses a New York civil day. A schedule without a
recurrence preserves its exact legacy `Start` and `End` window.

The standing cap is shared by both venues and resets at New York midnight.
It is calculated from the retained reservation journal: reservations made
before the 09:30 stock open still consume that day's shared cap, while a
restart or replay cannot reset it. The same venue window is checked for the
proposal, the reservation guard and immediately before submission.

Entry expiry is clipped to the active window. A Kalshi proposal that arrives
immediately before New York midnight is refreshed in the next day's review
rather than silently reusing yesterday's decision. This does not clip an open
position's `ExitBy`; protection and its original plan remain active across
sessions.

Recurring sessions do not qualify a strategy or bypass fresh evidence,
portfolio limits, account reconciliation, current market checks or the
independent protective controls.

## Daily paper-budget review

The market screen keeps a redacted advisory report for each declared feedback
policy. It replays immutable position histories and the original allocation
from the decision's retained review, rather than deriving performance from a
current quote or a mutable in-memory counter. The report refreshes at startup,
then after each New York regular-session close, including early closes, and
remains visible through the following day.

Feedback applies only to positions decided after its declaration. Its possible
recommendations are hold, reduce, suspend, retire and insufficient evidence.
It can only maintain or reduce a future-entry cap; it cannot increase a
budget, qualify a strategy, submit an order, change a policy, or interfere
with protective exits.
