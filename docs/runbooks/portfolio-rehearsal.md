# Rehearse and recover the main paper portfolio

This drill uses disposable PostgreSQL, generated market evidence, an Alpaca
loopback fake and a local Kalshi simulator. It gives no trading permission,
qualification or evidence of returns. Keep the service's actual database,
broker credentials, observation records and approval files out of the drill.

## Reproduce

Run these commands from a clean checkout with the pinned toolchain and Docker.
The integration target creates and removes its own database and runs the
PostgreSQL contracts. Run it twice for independent replays. Do not point a test
at an installed database.

```sh
mise exec -- make verify
mise exec -- make test-race
mise exec -- make test-integration
mise exec -- make test-integration
```

The [stock and competition contract](../../internal/service/portfolio_rehearsal_test.go)
and [simulator and expiry contracts](../../internal/service/portfolio_runtime_test.go)
also support a focused run with `-race -count=2` inside the disposable harness.
A skipped PostgreSQL test in an ordinary unit run supplies no rehearsal evidence.

| Check | Expected evidence in each fresh run |
| --- | --- |
| Shared allocation | Two $100 paper ledgers share a single $100 authorization with $95 reserved. The stock wins $3.96, the Kalshi request receives $0.9721 including its fee bound, and $0.0679 remains idle. |
| Entry controls | No grant means no reservation. Substituting the Kalshi instruction for the stock winner fails. A separate exact grant at the entry deadline is refused. |
| Uncertain order | The fake accepts one buy of 0.04 SPY at $99 and returns HTTP 504. The reservation and dispatch consume $3.96 once. The unfunded venue has no order. |
| Recovery | Reopen the PostgreSQL pool and stock journal. Replaying the original client ID moves $3.96 from pending to deployed. Available shared capital stays $1.04 throughout. |
| Independent protection | Remove the grant and interrupt the evidence inbox. A $94 bid crosses the $95 stop. The service submits one covered sale and reconciles the fill. Further passes leave zero open units, two reservation records and no outstanding commitments. |
| Simulator | A separate run holds one contract, observes the stop, then sells against later retained depth while the review source is down. Repeated startup leaves one dispatch. |
| Return to disabled | Detach the runtime after reconciliation. Read back the original allocation and verify the trial catalogues stayed empty. |

All prices, limits and the clock in the table are synthetic. Never copy the
test budget or approval into an installed service.

The [December 18 observation record](portfolio-observation-2026-12-18.md)
separates the disposable recovery results from the first shared-account review.

## Cut over with entries disabled

1. Record the merged revision, running image, CLI revision, Compose inputs,
   active services and [verified encrypted backup](backup.md). Retain the
   old build, configuration and database together. Schedule the restart
   outside the stock session.
2. Keep `MANTIK_PORTFOLIO_RUNTIME_FILE` unset for the first deployment.
   Verify the new binary, startup migrations, health, authenticated dashboard
   and `GET /v1/portfolio-runtime`. All three workers or controls should
   report `disabled`. Existing supervisors have their own controls.
3. Compare the existing rehearsal book and declaration, collector schedule,
   and the [stock](../research/natural-stock-coverage.md) and
   [Kalshi](../research/natural-kalshi-coverage.md) observation windows to
   the pre-upgrade record. Leave #169, #28 and #514 isolated. Do not open a
   qualification window, change a cutoff, replay a source or score early.
4. For #560 the owner must identify the paper account, any [shared parent](portfolio-service.md#share-an-alpaca-paper-account),
   stock book, sleeves, simulation book, broker journal, permitted strategies and
   policy version. Record available capital, both venue ceilings, protected
   reserve, drawdown and loss limits, per-instrument, group and strategy limits,
   evidence source, clock, session bounds, cadence and who can abort. Keep
   margin and external Kalshi orders disabled.
5. Follow the [service procedure](portfolio-service.md) in observation mode.
   Check identity, marks, expiry, outstanding orders, settlement and total
   commitments before enabling protection or authorizing one opportunity.
   Require a successful protective pass. End a quiet session without creating
   a test trade. Record the natural decision or refusal and reconcile the
   outcome before deciding whether to continue.

## Pause, reconcile and roll back

Withdraw the grant immediately on stale data, identity mismatch, failed
protection or an unexplained balance. Continue the independent protection
loop. With the same paper journal, compare each reservation, dispatch and
position binding against its native order, partial fills, fees, cancellations
and remaining quantity. Treat unknown submissions as charged. Resolve
missing acknowledgements by original client ID. A disabled process cannot
protect holdings. Remove the runtime only when every obligation is closed
or a verified independent supervisor has assumed it.

Prefer a forward fix if migrations have run. The previous binary may reject
the newer schema. For database recovery, fence writers, retain the current
journals and database, and restore the matching pre-upgrade backup into an
empty isolated target using the [restore procedure](backup.md#restore).
Reconcile intervening observations and venue activity before any switch.
Never delete migration receipts or roll back a paper journal independently
of its database. Verify the build, service health, bindings and disabled
entry state again before considering a new session.
