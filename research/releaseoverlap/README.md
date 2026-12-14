# Release overlap protocol v1

Freeze the December 14, 2026 07:30 UTC receipt cutoff used in the edge
review. This is a retrospective check. The memo already reported no
executable pairs. Apply the same rules unchanged to any later sample.

Use official public availability, then first local receipt, then one
second of processing. A generation clock alone cannot establish public
availability. Use the documented release date in America/New_York,
including holiday shifts, never infer Thursday by adding seven days.
Require original advance claims for the contract week and terms supported
from December 3, 2026. Exclude revised data. Require a decision strictly
before close and within 15 minutes of release.

Inspect same-contract prints within 15 minutes either side of release.
Require the latest two-sided book in the preceding 15 minutes and an
unchanged or improved ask with at least one contract in the first
snapshot at or after decision, no later than five seconds afterward and
before close. Reject any observed withdrawal in between. Record visible
depth and one-contract entry fee using contemporaneous terms. Treat these
as displayed opportunities only. With no overlap, stop before estimating
returns or proposing a trial.

## December audit

Use `psql -X -v ON_ERROR_STOP=1 -f clocks.sql` against a read-only snapshot.
The query groups public observation times by station and generation time,
then counts distinct trades and contracts with earlier books. It keeps
advance release and receipt separate. Use `python3 -m unittest` for the
synthetic timing checks in this directory. The tests exercise exclusions
and a positive control separately from the observed counts.

At the cutoff there were 24 NOAA station generations covering 144
thresholds. None had a separate, verified public dissemination clock.
Even using generation as a proxy, zero contracts had a prior book in
the window. New York had 21 nearby prints and Chicago had 35. The
other 22 generations had none. New York's December 13 generation at
15:39:54 UTC reached Mantik at 16:00:07.738379 UTC, already outside
the window. Chicago's 16:00:02 UTC generation arrived at 16:00:02.941900
UTC. Neither timestamp pair proves an actionable price.

The two supported claims advances were released December 3 and 10 at
13:30 UTC. Mantik first observed both on December 14 at 03:50:11.306410
UTC. Neither window contained a claims print. The 11 pending December
17 thresholds close at 13:29 UTC, a minute before the scheduled release.
No trade based on that release can enter before close.

For each source there were zero qualifying events and zero contracts of
verified executable depth. Entry fees and net returns are unavailable.
Stop here. No release strategy or trial follows from this sample.
