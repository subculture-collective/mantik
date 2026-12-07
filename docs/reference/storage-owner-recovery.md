# Restored storage-owner replay

`mise exec -- make test-integration` creates its own PostgreSQL server and
uniquely named test containers. It never accepts a development or production
database. The recovery seed retains a synthetic storage fixture's source,
strategy, policy, finalized decision and deferred allocation comparison.

The allocation fixture also seals one original comparison and appends a second,
populating the original archive, checkpoint, segment-membership and
decision-reference tables. All four schema-109 index tables must contain rows
in the exported snapshot and match after restore. Seed and restored replay load
the same original segment, re-execute it with the compiled storage-fixture
owner inputs, and require the rebuilt checkpoint to equal the retained original.
These checks exercise populated custody rather than only restored table shapes.

The dump uses the same exported PostgreSQL snapshot as its public-table data
identity. A write committed after that snapshot remains in the source database
and is absent from the restored copy. The restore must match the snapshot's
schema and table identity before owner replay starts.

A separate test container then opens the exact runner-owned restored database
through `Postgres`. It replays the allocation owner, including decision, policy,
strategy, capital, ledger and execution-requirement bindings, and the social
owner. An exact comparison retry must return the original record without reading
a new clock or changing restored data. The test uses the same explicit compiled
storage-fixture evaluator as seeding. It does not start an application worker or
qualify a strategy.

The runner copies source from the stopped original test container rather than
from the current host checkout. The receipt retains that archive's SHA-256,
container identity, exact test events and cleanup result. A package exit without
one run and one pass of `TestPostgresContractsRecoveryReplay` is insufficient;
skips and failures are rejected.

The contract also corrupts the restored comparison's safety payload, requires
the actual owner to return its invalid-history error, and restores the original
payload in a `finally` block. Snapshot identity must match again after that
repair. A separate byte-corruption check still verifies the generic identity
validator. Both replay containers and the disposable server are removed.

Set `MANTIK_RECOVERY_RECEIPT_DIR` to a directory outside the repository to retain
the dump and detailed recovery receipts. Failed replay attempts retain their
container/source metadata there as well. Without that setting, temporary test
evidence is removed at the end of the contract.

This proves fixture storage-owner replay after isolated restore. It does not
prove financial execution, protective recovery against a venue, unknown-effect
reconciliation, production restart, release rollback or natural-soak
qualification. Those remain separate gates for issues #19, #20, #25, #26 and
#27.

## Capped paper book restore coverage

The seed also funds a capped paper book and appends a filled entry, a bound
protective exit with no fill and an entry whose submission outcome is unknown.
The snapshot must contain rows in `mantik_capped_books`,
`mantik_capped_book_history` and `mantik_capped_book_heads`. Seed and restored
replay both require version 7, a full history replay that reproduces the stored
head, $1,800 cash, the SPY position, both pending orders and no halt. An exact
retry under the old version returns the original; a changed retry conflicts and
appends nothing. These are storage fixtures, not venue orders. The
[paper recovery drill](../runbooks/paper-recovery-drill.md) covers the same
states against Alpaca paper, with the adapter journal restored alongside.

## Evaluation owner restore coverage

The disposable recovery seed also retains an actual predeclared evaluation plan
and a v4 assessment issued after its outcome deadline. The assessment is blocked
for insufficient evidence and grants no admission, execution or qualification.
These are storage fixtures using compiled fixture evaluators, not observations
from providers or an application worker run.

The exported snapshot and restored table identities must contain both evaluation
owner tables. Restored replay checks the declaration/assessment source pins and
non-grant status, then retries each exact command without sampling a clock.
The restored database also rejects an assessment whose admission flag was changed
and whose hash was recomputed. Its original payload bytes are restored before
the outer snapshot identity comparison. No source database is corrupted, and no
assessment or economic effect is created during restored replay. This extends
storage recovery coverage; financial/protective recovery and deployment readiness
remain separate acceptance gates.
