# Reference

- [Terminal app](terminal-app.md) — its tabs and what it can start, stock
  investigations, following Bluesky accounts, and the market routes.

- [Feed archive custody](feed-archives.md) — atomic source snapshots with chained
  identities and paged headers; active pruning remains separate work.

- [Isolated runtime rehearsal](runtime-rehearsal.md) — SPY/IEX setup, real local
  model forwarding, rehearsal-only outage injection, private evidence and cleanup.

- [Isolated paper release preflight](paper-release.md) — exact source/image build
  receipts, deployment gates and rollback prerequisites; no service changes.

- [Dataset and replay contracts](datasets.md)
- [Synthetic baseline experiments](experiments.md)
- [Persistent triggers and routing cases](triggers.md)
- [Attributed market research inputs](market-inputs.md)
- [Alpaca quote and calendar adapter](alpaca.md)
- [Durable Alpaca capture journal](alpaca-journal.md)
- [Alpaca paper adapters](alpaca-paper.md)
- [Multi-leg paper lifecycle](alpaca-mleg-paper.md) — dedicated OptionBook admission,
  immutable intents and shorts-first fallback; real paper acceptance remains open.
- [Independent deadlines and missing events](timers.md)
- [Durable fixture actions](actions.md)
- [Operational inspection and recovery](operations.md)
- [Recorded news claims](news.md)
- [Recorded article extraction](news-extraction.md)
- [Local model extraction](local-extraction.md)
- [OpenAI extraction through Switchyard](switchyard-extraction.md)
- [Retained local captures](local-captures.md)
- [Local extraction evaluation](local-extraction-evaluation.md)
- [Reviewed local-capture admission](reviewed-local-admission.md)
- [Recorded extraction evaluation](extraction-evaluation.md)
- [Retained recorded extraction attempts](retained-extractions.md)
- [Reviewed extraction admission](reviewed-extraction-admission.md)
- [Private news journal](news-journal.md)
- [Receipt-cutoff event groups](news-events.md)
- [Receiver-bound news research cases](news-cases.md)
- [Bounded recorded-model review](research-review.md)

Use this section for durable technical references:

- API contracts
- Environment variables
- Data models
- CLI commands
- Integration notes

Keep exploratory notes in `docs/research/` until they become stable references.

- [Retained service-case reviews](retained-reviews.md)

- [Pre-test hypothesis declarations](hypothesis-declarations.md)

- [Retained hypothesis publications](retained-hypotheses.md)

- [Hypothesis-linked trial registration](hypothesis-trials.md)

- [Retained trial attempt intents](trial-attempts.md)

- [Bounded native trial execution](native-trial-runs.md)
- [Native trial condition assessments](trial-assessments.md)
- [Research worker protocol and native adapter](research-workers.md)

- [Retained Switchyard captures](switchyard-captures.md)

- [Reviewed Switchyard capture admission](reviewed-switchyard-admission.md)

- [Switchyard extraction evaluation](switchyard-extraction-evaluation.md)

- [Reported-revenue diagnostic profile](revenue-diagnostic-profile.md) — optional
  fixed-code extraction task, versioned evidence and source-support review rules.

- [Paper account configuration](paper-accounts.md) — finite declared capital and
  immutable opening funding; allocation remains unavailable.

- [Synthetic paper ledger replay](paper-ledger.md) — bounded offline reservation,
  partial debit, release and unresolved-hold accounting; no service mutations.

- [Durable synthetic ledger rehearsals](paper-ledger-rehearsals.md) — account-bound
  assertions, guarded appends and replay-validated readbacks; no spending authority.

- [Fixture capital contract](fixture-capital.md) — finalized-action and effect-bound
  accounting, durable replay, explicit account binding and validated readback.

- [Interactive fixture portfolio supervision](portfolio.md) — cash, reservations,
  position cost and bounded commitment navigation, with unbound/stale handling.

- [Terminal supervision acceptance](../research/terminal-supervision-acceptance.md)
  — requirement audit, recorded journeys and the read-only fixture scope.

- [Candidate source declarations](candidate-source.md) — immutable offline source,
  hypothesis/dataset/toolchain pins; no compilation or execution.

- [Candidate compile checks](candidate-build.md) — a fixed interface, isolated
  compiler, bounded failure results and owned local attempt reconciliation.

- [Candidate fixture plans and recorded comparisons](candidate-fixture-tests.md)
  — explicit expectations for every pinned input and complete failure-aware
  comparison; no source execution or execution attestation.

- [Synthetic candidate behavioral workers](candidate-behavior.md): pinned fixture
  execution, bounded failures and owned host receipts.

- [Local candidate attempt journal](candidate-attempt-journal.md): durable intent,
  request-ID recovery and complete bounded local attempt history.

- [Candidate properties over retained samples](candidate-properties.md): sealed
  relation requirements and every eligible pair, with explicit missing coverage.

- [Cutoff-visible candidate replay inputs](candidate-replay.md): complete parent
  exposures, availability ordering and verified derived artifacts.

- [Finalized decision claim reviews and cases](decision-review-cases.md)

- [Typed supervision calls and stdio MCP](supervision-tools.md) — fixed authenticated tools that
  retain owner validation and retry semantics without model or financial authority.

- [Service-owned paper attribution](paper-attribution.md) — per-fill financial detail and consistent phase
  readbacks with traceable decisions, observations and allocation identities.

- [Owned paper evaluation declarations](paper-evaluation-declarations.md) — immutable future windows, strategy/model pins and intended checks; no evaluation or admission result.

- [Daily bar store](daily-bars.md) — raw daily bars per asset and date with published, observed and available times; idempotent writes, corrections as revisions and reads as of a clock.
- [Alpaca paper orders](alpaca-paper.md) — durable one-submit intents, client-ID recovery, raw fills and position reconciliation against the fixed paper endpoint.
- [Kalshi public data](kalshi-data.md) — weather markets, resolution rules and point-in-time order books without credentials.
- [Kalshi paper book](kalshi-book.md) — paper balance split into rehearsal, trial and promoted sleeves, kept as an append-only command log and replayed through the notional book; `mantik kalshi-book`.
- [Kalshi paper settlement check](kalshi-paper-check.md) — original forecast, separate notional fill, official outcome and canonical calibration.
- [Kalshi history check](kalshi-history-check.md) — replays the longshot recipe over settled markets from candlesticks, with taker fees; a filter that earns no credit.
- [Frozen-snapshot minimum capital](strategy-minimum-capital.md) — full fractional recipe baskets, original failed gates and account/risk cent boundaries.
- [Subscription model calls](subscription-models.md) — bounded host-login research calls, daily budget, backoff and hash-only call records.
- [Adjusted daily bars](adjusted-bars.md) — split and dividend adjustment applied on read with only the actions known at the clock, and a total-return series paid on dividend pay dates.
- [Strategy interface](strategy-interface.md) — one interface for every strategy: a point-in-time view in, sleeve weights out, a content-hash identity, and an import audit that keeps the network and clock out.
- [Daily engine](engine.md) — steps sessions, fills each decision at the next open with a versioned cost model, applies splits, dividends and scheduled deposits, and reports time-weighted returns with byte-identical results.

- [Resumable daily stock backfills](daily-backfill.md)
- [Tiingo end-of-day history](tiingo-daily.md) — the gate's bar and action source, retained from 1993, its publication rule, single-source labels and the `bars-coverage` cross-check against DoltHub and Alpaca.
- [Dated cash rates](cash-rates.md) — the Board's H.15 3-month T-bill rate (`RIFSGFSM03_N.B`; FRED's `DTB3` before #198), retained with its raw response and hash, read under a reviewed availability rule; the gate's cash reference and the engine's idle-cash interest.
- [RTDSM monthly vintages](rtdsm.md) — Philadelphia Fed payroll, industrial production and CPI vintages, retained with the raw workbook and hash and read under `philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`.
- [Research programme registry](research-programme.md) — the K = 8 hypothesis budget, frozen entries, and `programme --action run`, which runs each registered hypothesis once.
- [Point-in-time stock universe](stock-universe.md)
- [Indicative option data](option-data.md)
- [Reviewed option recipes](option-library.md) — cash income and margin-only
  spread recipes, callable OptionBook backtests and explicit retained-data limits.

- [Automatic daily bars](daily-bars-worker.md): reviewed universe collection,
  session catch-up, correction refresh and readiness.
- [Market scan](market-scan.md): the whole listed market's daily bars after
  each close, ranked movers for research, the split and distribution rules,
  routes and readiness.
- [Theories](theories.md): the rules investigations propose, why the service
  drops one, what a theory set stores, routes and the terminal view.
- [Theory history check](theory-check.md): the engine runs of each kept
  theory, the data and cutoff rules, the drop rules, the deflated score,
  retries, routes and readiness.
- [Forward trials](forward-trials.md): admission of history-check leads to
  forward paper trials on a balance-funded trial book, the generated gate,
  window and plan, the 8-trial and 64-symbol limits, the forward-only
  assessment, promotion to a qualified sleeve, daily reviews, commands and
  route; Kalshi recipe trials (`--venue kalshi`) and the programme `K` they
  share with stock trials.
- [Independent SPY comparison](spy-comparison.md): retained-input reproduction,
  declared tolerances, source discrepancies and qualification limits.
- [Portfolio gates and risk](portfolio-gates-and-risk.md): immutable gate
  decisions, one sleeve-sizing authority and persistent capped-book risk checks.

- [Owner daily brief](daily-brief.md) — finalized paper-book equity, evidence-bounded TWR, strategy actions, cash reasons, health and an explicit notification outbox.
