# Mantik documentation

- [Roadmap](roadmap.md): milestones, issue links, dependencies, and exit gates.
- [Delivery model](delivery.md): board workflow and evidence requirements.
- [Architecture](architecture.md): product model, responsibilities, contracts,
  implemented boundaries, and next capabilities.
- [Development](runbooks/development.md): local service, CLI, API, and checks.
- [First running-app pilot](runbooks/first-pilot.md): the post-M2 checkpoint,
  24-hour observation window, recovery scenarios, and evidence requirements.
- [Model-outage observation](runbooks/model-outage-observation.md): a protected
  paper position closes through the ledger while every model route is down.
- [Paper recovery drill](runbooks/paper-recovery-drill.md): interruption,
  backup and restore of a funded paper book against Alpaca paper (#26).
- [Architecture decisions](adr/README.md): durable implementation choices.
- [Research references](research/README.md): outside projects and design ideas.
- [Augr corpus assessment](research/augr-corpus-assessment.md): recovered source
  locations, hashes, candidate mappings, and reproduction gaps.
- [Stack reference](reference/stack.md): toolchain and persistence.
- [Web app](reference/web-app.md): `mantik web`, its sign-in, the
  token-adding `/v1` forward, its pages and URLs, and the parity test with the
  terminal app.
- [Dataset contracts](reference/datasets.md): content pins, provenance, replay
  cutoffs, and quality admission.
- [Experiment contracts](reference/experiments.md): baseline methods, controls,
  declared recipes, metrics, and retained attempts.
- [Daily-bar collection](reference/daily-bars-worker.md): opt-in service worker,
  exchange-close embargo, gap recovery and scoped readiness.
- [Market scan](reference/market-scan.md): opt-in worker that ranks the listed
  market after each close and feeds the top picks to research.
- [Theories](reference/theories.md): typed trading rules that investigations
  propose, checked and stored by the service.
- [Theory history check](reference/theory-check.md): opt-in worker that runs
  each kept theory on five years of daily bars and keeps it as a lead or
  drops it; a filter, not evidence.
- [Forward trials](reference/forward-trials.md): code admits history-check
  leads to small forward paper trials on a second, balance-funded paper
  account.
- [Independent SPY comparison](reference/spy-comparison.md): reproducible
  calendar, adjusted-close and pay-date-return checks; current source-price blocker.
- [Daily strategy trials](reference/strategy-trials.md): append-only attempts,
  daily returns, interruption recovery and search totals for the new engine.
- [Trigger contracts](reference/triggers.md): persistent conditions, evidence
  windows, case routing, retries, and finalized protection.
- [Timer contracts](reference/timers.md): independent deadlines, missing events,
  fenced recovery, clock changes, and price-unavailable exceptions.
- [Action contracts](reference/actions.md): finalized intent, durable delivery,
  adapter effects, uncertain outcomes, and reconciliation.
- [Operational inspection](reference/operations.md): scoped readiness,
  persistent exceptions, worker evidence, and bounded recovery.
- [Feed collector contracts](reference/feed-collectors.md): immutable feed
  declarations, durable lease ownership, retry receipts, and readiness limits.
- [Collector submission](reference/collector-submission.md): atomic lease-fenced
  research admission, journal delivery, and historical replay.
- [Finite leased collector](reference/finite-collector.md): explicit ownership,
  bounded acquisition/delivery, cleanup, and retained outcomes.
- [Validated feed evidence](reference/feed-evidence.md): immutable raw capture
  publication, normalized-history checks, and server-side coverage inspection.
- [Feed readiness policy](reference/feed-readiness.md): opt-in receiver binding,
  required registrations, validated evidence, and scoped failure behavior.
- [Paper account configuration](reference/paper-accounts.md) and the
  [allocation implementation plan](plans/paper-accounts.md): immutable declared
  paper funding, with reservations and portfolio projections still planned.
- [Open Pilot](open-pilot.md) and [labels](labels.md): bounded task preparation.

Code and runnable evidence take precedence over documentation. Keep observed
provider results and deployment receipts outside source control. Documentation
of a planned capability is not implementation or qualification evidence.
