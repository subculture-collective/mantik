# Mantik

Mantik is a terminal-first system for paper-trading research. It keeps
research, decisions and operations separate, retains the evidence behind each
step, and lets a person supervise everything from a command-line interface.

See the [offline forward sensitivity report](docs/research/forward-sensitivity.md) for dependence and trial-count checks.

Mantik is in early development and trades on paper only. There is no live
trading, and no strategy in this repository is qualified as profitable. The
built-in demo runs entirely on a synthetic instrument (`DEMO`) with fixture
quotes and zero fees or slippage.

See the [offline signal audit](docs/research/signal-audit.md) for social, Form 4 and copy evidence.
The [prospective stock report](docs/research/natural-stock-coverage.md) covers the private `signalaudit -export` workflow, the fixed observation window and forward-trial reconciliation.

## Features

- **Synthetic paper lifecycle**: accept fixture quotes, evaluate an entry,
  finalize a decision with safety conditions, and simulate the entry and a stop,
  target or deadline exit.
- **Persistent service** (`mantik serve`): an HTTP service backed by
  PostgreSQL, with bearer-token authentication, a timer for holding deadlines,
  and retained audit events, exceptions and recovery attempts.
- **Supervision from the terminal**: `status`, `activity`, `cases`,
  `exceptions`, `library` and `operations` read the service state, and
  `supervise` gives interactive read-only views of activity, cases, news,
  portfolio, decisions, exceptions and the method library.
- **Terminal app**: `mantik` (or `mantik tui`) shows the paper account, stock
  prices and news, followed Bluesky accounts, trading windows and tests,
  research, background services and every retained record. It also starts
  things: investigate a stock, follow an account, run the collector, control a
  paper book, or run any `mantik` command
  ([reference](docs/reference/terminal-app.md)). `mantik research`
  [investigates on a schedule](docs/reference/terminal-app.md#on-a-schedule),
  and each investigation reads the
  [theories already tried](docs/reference/theories.md#in-the-next-investigation)
  on its stock. `mantik theory-outcomes` prints how kept theories fared by
  kind, for a research desk declaration.
  [Two fixed stock recipes](docs/reference/stock-recipes.md) share a reproducible basket frozen offline from a dated market scan. The [liquid common stock protocol](docs/reference/stock-recipes.md#liquid-common-stock-protocol) matches exchange directories and requires 253 observed sessions per selected stock.
  [Offline stock history](docs/reference/stock-recipes.md#isolated-history-run) checks both recipes in a dedicated local database.
  The [correction preflight](docs/reference/stock-recipes.md#correction-preflight-520) checks both original data drops before a separate [offline correction](docs/reference/stock-recipes.md#offline-correction-v1-520).
  Weekly and monthly [theories](docs/reference/theories.md#calendar-boundaries-for-expressions) can pin their rebalance clock to New York.
- **Conversational supervision**: `converse` routes operator messages through
  model-selected supervision tools, and `supervision-mcp` serves the same typed
  tools over MCP stdio.
- **Replay and experiments**: `replay` runs a sealed synthetic dataset at
  explicit information cutoffs, and `experiment` compares a threshold baseline
  against passive and no-action controls while retaining the recipe and results.
- **Market and reference data**: bounded, explicit reads from Alpaca (latest US
  equity quotes, regular-session calendar, corporate actions) and Polygon
  (dividends and splits) into private append-only journals, with archive,
  restore and coverage commands.
- **News research**: retain articles and claims, extract claims with a recorded
  or local model, check them against source excerpts, and open news research
  cases with reviews.
- **Hypotheses and trials**: declare a hypothesis, register trial plans, record
  attempts and compare their metrics with the declared conditions.
- **Candidate strategies**: seal candidate source with pinned datasets, compile
  and run it in credential-free containers, and compare its outputs with
  declared expectations.
- **Daily strategy engine**: next-session fills with costs, corporate actions,
  deposits and time-weighted returns. The [account rules](docs/reference/account-rules.md)
  enforce settled-cash spending, margin limits and coded refusals on this
  simulated book.
- **Recorded strategy trials**: the [trial registry](docs/reference/strategy-trials.md)
  saves attempts before execution, retains daily returns and outcomes, and
  counts failed and unfinished attempts in each strategy family's search total.
  [Walk-forward research](docs/reference/backtest-research.md) adds purged folds,
  cost stress, declared neighbours, DSR/CSCV and per-strategy minimum capital.
  [Recorded gates and portfolio risk](docs/reference/portfolio-gates-and-risk.md)
  preserve pass/fail reasons, forward-only model admission, sleeve sizing and
  persistent order brakes. Policy `backtest-gate-v3` scores one pooled record
  with a Newey-West alpha test against a declared, possibly composite,
  benchmark over the dated T-bill rate.
- [Paper position reviews](docs/reference/position-review.md#durable-paper-reviews)
  retain each prospective plan, actual fills, next deadline and pending
  reductions across restarts. This internal API runs independently of models
  and outcome evaluation. It starts no supervisor and submits no orders.
- **Multi-leg paper orders**: the [durable options lifecycle](docs/reference/alpaca-mleg-paper.md)
  requires an explicit versioned paper atomic-net-premium contract, admits up to
  four protected option legs against dedicated local funding, and reconciles
  whole closes before a shorts-first fallback. Package limits and fixed modeled
  fees bound the paper budget; separate orders cannot spend package credits.
  Legacy policy inputs remain inspection-only and contradictory fill evidence
  stays quarantined across restart. Interrupted reply classification also blocks
  mutations until inspected; a later GET cannot clear that fence.
  New opening IDs reserve the internal `mleg-` prefix to avoid custody collisions.
  Synthetic tests cover recovery and protection; real-paper acceptance evidence
  remains a separate regular-session check.
- **Shared paper capital**. The [portfolio snapshot](docs/reference/portfolio-capital.md#reading-retained-paper-books)
  checks one declared budget against two explicitly selected paper books.
  It reports reserved funds and settlement restrictions without placing orders.
  Fractional stock fills retain their exact ledger values. The supervisor
  rounds required broker cash up and spendable cash down to microdollars.
  [Portfolio reservations](docs/reference/portfolio-capital.md#reserving-paper-capital)
  hold each approved amount until the venue book takes over or the unused
  claim is cancelled or expires before dispatch.
- **Managed paper accounts**. A screened schedule can [size entries](docs/reference/managed-capital.md)
  from broker equity, capped broker equity or a simulated starting balance.
  The approved main cash screen can [size stocks by stressed loss](docs/reference/managed-capital.md#sizing-the-main-stock-screen)
  while reserving the full purchase price and fees.
  [Proportional risk limits](docs/reference/managed-risk.md),
  [stock account rules](docs/reference/account-compliance.md) and
  [settlement checks](docs/reference/settlement-reconciliation.md) restrict
  new entries. The dashboard separates broker balances from managed funds.
  A [shared cash book](docs/runbooks/portfolio-service.md#share-an-alpaca-paper-account)
  can record one allocation increase before trading. The simulator can pin
  a contract ceiling to fit the approved book.
- **Paper stock orders**: the separate [Alpaca paper adapter](docs/reference/alpaca-paper.md)
  submits once per durable client ID, recovers ambiguous submissions, retains
  raw fills and reports account-position differences. The
  [capped equity book](docs/reference/capped-equity-book.md) reserves local
  capital before submission and reconciles its own fills and scheduled funding.
  Distributor orders must match their retained plan and pass the fixed
  exposure, cash, loss and emergency-control checks before submission.
  The disabled [main paper stock supervisor](docs/reference/stock-supervisor.md)
  binds one independently approved entry to shared capital and its position
  plan. Its separate protection call cancels expired or invalidated buys
  and delivers covered sell requests through the capped book and paper
  adapter, even with new entries paused. No worker calls it by default.
  The opt-in [incubation runner](docs/reference/incubation.md), including a
  supervised terminal mode with a separate owner-configured safety source, runs eligible
  strategies on retained prospective quotes and reports the worse venue/model
  fill result, with no qualification credit. It preserves explicit flat exits
  for retained owners with stale research and rechecks quote expiry immediately
  before the paper adapter's order POST. Cycle health blocks new risk on stale
  daily data or unknown reconciliation, worker liveness or risk evidence, while
  protective flattening, fill reconciliation and settlement remain independent.
  New risk also requires an active service safety worker bound to that book,
  paper account and protection policy; generic demo worker success and a
  standalone cycle invocation cannot supply this authority. Reconciliation
  retains its exact journal version and refuses concurrent economic changes.
  Continuous risk observations retain immutable originals behind a bounded
  replay checkpoint, preserving observed peaks and brakes across restarts.
  SQL reads verify replay transitions before trusting a head; a private cache
  bounds later verification to the unseen command suffix.
  Authenticated per-book readiness reports admission for each work class.
  [Trial safety checks](docs/runbooks/trial-operations.md) track held and
  pending symbols, missed reviews and broker reconciliation. A bad quote for
  an unused symbol no longer blocks protection for an unrelated position.
- **Kalshi data**: [public collection](docs/reference/kalshi-data.md) retains
  weather-market rules and order-book observations for point-in-time reads.
  Weather and claims forecasts retain a [market benchmark](docs/reference/kalshi-data.md#forecast-benchmarks) alongside each new prediction.
  The [offline observation report](docs/research/natural-kalshi-coverage.md#run-the-offline-report) compares settled forecasts and simulated execution separately.
  [Weather probabilities](docs/reference/kalshi-weather.md) retain pre-close
  next-day forecasts and report Brier scores and buckets after final settlement;
  `serve --kalshi-weather` forecasts and settles them on a schedule,
  [jobless-claims forecasts](docs/reference/kalshi-claims.md)
  (`serve --kalshi-claims`) do the same for the weekly `KXJOBLESSCLAIMS`
  markets, and
  `serve --kalshi-collect` stores markets, events, books and trade prints
  every 15 minutes, and the official result of every market Mantik holds,
  quotes or forecast.
  [Calibrated maker decisions](docs/reference/kalshi-maker.md) place fee-aware,
  quarter-Kelly post-only intents within the separate notional book.
  Maker fills use the fee terms known at the last matching trade print.
  The [paper book](docs/reference/kalshi-book.md) keeps those books in
  PostgreSQL as labelled sleeves of one paper balance, replayed from an
  append-only command log; `mantik kalshi-book` creates, shows, pauses and
  resumes one, and adds a rehearsal sleeve that runs a recipe.
  `serve --kalshi-cycle` runs each sleeve's recipe every 15 minutes under its
  safety checks, with taker fills, expiry and settlement, and no model.
  The opt-in [portfolio simulation](docs/reference/kalshi-portfolio-routing.md)
  can fund a single maker or taker entry on a recipe-free sleeve.
  A separate [protective sale](docs/reference/kalshi-portfolio-routing.md#deliver-a-protective-sale)
  can reduce held contracts even while entries are paused.
  Both routes require explicit configuration in the
  [paper portfolio service](docs/runbooks/portfolio-service.md).
  The terminal app's Kalshi tab and the `/v1/kalshi/` routes show the markets,
  forecasts, calibration, book by sleeve and arbitrage log, apart from the stock
  portfolio and the SPY comparison.
  `mantik kalshi-history-check` replays the longshot recipe over settled
  markets as a [filter that earns no credit](docs/reference/kalshi-history-check.md).
- `mantik research --funnel FILE` [traces a saved run](docs/reference/theories.md#inspect-a-research-run) from scan availability through the latest history checks.
- **Advisory research desk**: [bounded model tools](docs/reference/research-desk.md)
  compose inactive typed ideas, evolve and select variants using retained
  complexity/library-similarity penalties and count every proposal. Durable
  family fences block statistical and admission readers during interrupted
  batches. Post-cutoff simulations confer no gate or trading authority.
- **Callable model analyst**: the [four-stage analyst](docs/reference/model-analyst.md)
  uses subscription analysts, debate and trader views to select a constrained
  target that code sizes. Failed calls produce exposure holds; explicit flat
  remains a separate exit. Current budget previews include complete book marks,
  filled/pending commitments and review caps while model inputs stay frozen.
  Incubation resolves retained cycles by `AnalystCycleID`, retains provenance,
  and requires the existing supervised safety and final submission fences.
- **Subscription research calls**: the [model adapter](docs/reference/subscription-models.md)
  runs bounded Claude and Codex prompts using host logins, with a durable daily
  call budget and hash records, independently of trading.
- **Paper accounts and allocation**: operator-declared paper capital, immutable
  strategy definitions and allocation policies, a synthetic reservation ledger,
  and paged decision, outcome and allocation history. The offline
  [portfolio planner](docs/reference/portfolio-allocation.md) compares fresh
  stock and Kalshi proposals under one paper budget without reserving cash.
  An opt-in [shadow review](docs/reference/portfolio-allocation.md#shadow-reviews)
  rechecks those proposals on events and timers and records missed entries.
  The [retained review](docs/reference/portfolio-allocation.md#retained-reviews)
  checks both venues against outstanding claims and saves the original
  requests, funded sizes and reasons for replay after restart.
  The [paper portfolio service](docs/runbooks/portfolio-service.md) runs
  reviews and protection independently. An owner can approve each winning
  allocation or [authorize a bounded session](docs/runbooks/portfolio-service.md#approve-a-paper-session)
  for specific strategy versions. [Automatic paper operation](docs/runbooks/portfolio-service.md#run-an-automatic-paper-session)
  can discover finalized signals, size stocks against reported paper capacity,
  generate single-contract Kalshi proposals for small simulated books,
  prepare the winning order and reassess held positions. Each feature requires
  explicit configuration. Both workers default to off.
  [Recurring sessions](docs/runbooks/portfolio-service.md#run-a-recurring-market-screen)
  can screen US equities throughout the regular session and compare fresh
  candidates with simulated Kalshi proposals. The market screen uses one
  rule across many symbols and records its inputs in each retained review.
  A [shared paper account](docs/runbooks/portfolio-service.md#share-an-alpaca-paper-account)
  can host a separately capped main book alongside a scheduled cash book.
  The two books keep distinct order journals and symbols.
  [Budget feedback](docs/reference/position-review.md#reviewing-future-entry-budgets)
  uses closed positions to suggest limits for future entries. It cannot
  raise a limit, change a book or block a protective exit.

Run `mantik help` for the full command list and `mantik COMMAND --help` for
flags.

## Quick start

Requirements: Go 1.26.9, Node 26.15.0 and pnpm 12.29.0 (all pinned in
`mise.toml`; Node and pnpm build the web app that `make build` embeds), Python 3
for some checks, and Docker with Compose for the service and integration tests.
Work that touches only Go can skip Node: `go build`, `go vet` and `go test` work
on a checkout that never built the web app, and `mantik web` then shows a
placeholder page.

```bash
git clone https://github.com/subculture-collective/mantik.git
cd mantik
make build
make demo
```

`make demo` needs no database or credentials. It prints JSON with the fixture
observations, finalized decisions and execution outcomes.

Replay the fixture at explicit cutoffs, or run the baseline experiment:

```bash
./bin/mantik replay --cutoffs 2026-01-05T15:01:00Z,2026-01-05T15:03:00Z
./bin/mantik experiment --attempt demo-1 --out-dir data/experiments
```

### Run the service

One command installs and starts the long-running service (PostgreSQL +
`mantik serve`, `restart: unless-stopped`), generates secrets once into a
mode-0600 `.env` under `~/.local/state/mantik-deploy/`, installs the `mantik`
CLI on your PATH, and waits for health. Re-running it upgrades in place:

```bash
./scripts/install.sh        # or: make install-service
export MANTIK_API_TOKEN="$(sed -n 's/^MANTIK_API_TOKEN=//p' ~/.local/state/mantik-deploy/.env)"
mantik                      # supervision TUI against the running service
```

To update a host that also runs the units in `scripts/systemd/`, run
`make update` in the checkout. It pulls the branch, runs
`mantik-backup.service` if it is installed (a failed backup stops the update),
runs `scripts/install.sh`, then restarts whichever of `mantik-web`, the
supervisors, their quote watchers and the feed collector are running, so they
use the new CLI. Because it restarts the supervisor, run it outside market
hours. It does not install changed unit files: copy those from
`scripts/systemd/` and run `systemctl --user daemon-reload`.

To install from a published release image instead of building from a
checkout, set `MANTIK_IMAGE=<image-ref>` (for example a digest-pinned
`ghcr.io/...` reference); no source checkout or Go toolchain is then needed.

The installer rewrites `docker-compose.yml` on every run. Keep your own
settings, such as [worker flags](#configuration) and the folders they need, in
`docker-compose.override.yml` beside it; Compose merges that file and the
installer leaves it alone. Credentials must belong to the user the container
runs as:

```yaml
services:
  mantik:
    user: "1000:1000" # your own uid:gid
    command:
      - serve
      - --listen=0.0.0.0:40880
      - --paper-account-credentials-file=/live/paper-credentials.json
      - --paper-account-id=YOUR-PAPER-ACCOUNT-ID
    volumes:
      - ./live:/live
```

Manual equivalent:

```bash
cp .env.example .env
make compose-build
docker compose up -d
export MANTIK_API_TOKEN=mantik-local-development
./bin/mantik status
./bin/mantik supervise --limit 10
```

Compose starts PostgreSQL on `127.0.0.1:45432` and the service on
`127.0.0.1:40880`. Change the ports in `.env` if they are taken. Both
containers use `restart: unless-stopped`, so the stack is long-running: it
survives crashes and host reboots (with Docker enabled at boot) until you run
`docker compose down`. Use a strong `MANTIK_API_TOKEN` and a strong
`POSTGRES_PASSWORD` in `.env` for anything beyond a disposable local checkout;
the `.env.example` defaults are local-development only.

To use a running service, install the CLI on your PATH and run `mantik` (or
`mantik tui`). Both open the [terminal app](docs/reference/terminal-app.md)
against the default service URL (`http://127.0.0.1:40880`). `mantik supervise`
is the separate line-based, read-only interface:

```bash
make install          # builds bin/mantik and installs it to ~/.local/bin/mantik
export MANTIK_API_TOKEN=...   # must match the service token
mantik                # == mantik tui
mantik version        # build version and source revision
mantik tui --view portfolio
mantik help           # full command list with flags
```

`mantik web` serves the [browser app](docs/reference/web-app.md) on
`http://127.0.0.1:40881` behind a sign-in; `mantik web link` prints a one-time
sign-in link. It has the terminal app's tabs, sections and keys, and starts
the same runs. `make build` builds the React app in `web/` into the binary; it
is only a placeholder page in a binary built without it.

In Portfolio, Holdings and Orders show the configured Alpaca paper account.
They flag a selected paper book that uses a different account. Choosing a
book changes the book, fills and deposits views.
The [main portfolio overview](docs/reference/web-app.md#main-portfolio-overview)
shows commitments, deficits and allocation reasons for a separately configured
pair of paper books. It grants no spending authority.
In both the terminal and web apps, [Portfolio › Position history](docs/reference/position-review.md#operator-history)
opens the plan, allocation, fills, reviews and protective requests for that
pair. It separates expired entries from realized results.

### Checks

| Command | What it runs |
| --- | --- |
| `make verify` | gofmt check, `go vet`, Go tests, the web app's install, type-check, lint, tests and build, the Go build, Compose validation and the Python script checks |
| `make web` | Install the web app's packages from the lockfile, type-check, lint, test and build it into `internal/web/dist` |
| `make test-race` | Go tests with the race detector |
| `make test-integration` | Persistence tests against a new disposable PostgreSQL container |

## Configuration

`.env.example` lists the local settings:

| Variable | Purpose |
| --- | --- |
| `POSTGRES_PASSWORD`, `POSTGRES_PORT` | Local PostgreSQL password and host port |
| `MANTIK_PORT` | Host port for the service |
| `MANTIK_API_TOKEN` | Bearer token for the service API and CLI |
| `MANTIK_TIMER_INTERVAL` | Deadline timer polling, from 100ms to 1m |
| `DATABASE_URL` | Database for running `mantik serve` outside Compose |

The service refuses to bind to a non-loopback address unless
`MANTIK_API_TOKEN` is at least 16 characters. Provider commands read
credentials from a file passed with `--credentials-file`, and model-backed
commands read `MANTIK_MODEL_TOKEN` or `MANTIK_LOCAL_MODEL_TOKEN`. The defaults
in `.env.example` are for local development only.

The background workers are off by default. Each is a `mantik serve` flag:

| Flag | Worker |
| --- | --- |
| `--automatic-paper-decisions` | Finalizes decisions on new quotes for declared strategies ([reference](docs/reference/owned-paper-decisions.md)) |
| `--automatic-paper-outcomes` | Retains sealed forward quote outcomes ([reference](docs/reference/owned-paper-outcomes.md)) |
| `--automatic-paper-evaluations` | Retains post-deadline assessments ([reference](docs/reference/paper-evaluation-assessments.md)) |
| `--automatic-social-research` | Dispatches retained social and copy requests into research cases ([reference](docs/reference/owned-social-watches.md)) |
| `--social-bluesky-journal` | Enables live Bluesky intake (decision 31, #14) into a dedicated private journal; no account or key needed, except that any-stock watches check symbols through the market view of `--paper-account-credentials-file` ([reference](docs/reference/owned-social-watches.md#bluesky-intake-14)) |
| `--sec-copy-journal` + `--sec-edgar-user-agent` | Enables live SEC EDGAR copy intake (#15, Form 4/Form 144) into a dedicated private journal; EDGAR's declared User-Agent is required ([reference](docs/reference/owned-copy-sources.md#sec-filings-connector-15)) |
| `--sec-market-filings` | With the SEC journal and User-Agent flags, reads every Form 4 from EDGAR's current-filings feed and opens a research case for an insider's open-market purchase of $100K or more, at most 3 a day; research input only ([reference](docs/reference/owned-copy-sources.md#insider-buying-across-all-stocks-15)) |
| `--follow-paper-journal` + `--follow-paper-credentials-file` + `--follow-paper-account-id` | Enables placement of retained follow execution intents against the paper broker (#15); off unless all three are given ([reference](docs/reference/owned-copy-sources.md#bounded-follow-proposals)) |
| `--market-scan` + `--market-scan-credentials-file` + `--market-scan-journal` | Scans the listed US market after each session's close, stores a year of daily bars for every listed stock and ranks the liquid ones for research; no trading authority ([reference](docs/reference/market-scan.md)) |
| `--theory-check` + `--market-scan-credentials-file` + `--theory-check-journal` | Runs each kept theory through the engine on about five years of daily bars and records it as a lead or dropped; a filter for research, not evidence, with no trading authority. The history reader can exclude a proven unaffected merger buyer. It never applies merger proceeds. Shares the market scan's credentials file, which it may use without `--market-scan`; `--theory-check-cash` sets each run's opening cash (default 1000) ([reference](docs/reference/theory-check.md)) |
| `--kalshi-weather` + `--kalshi-weather-journal` | Forecasts each supported next-day Kalshi weather market once, from 10:00 New York time, and records Kalshi's result after the market settles, so the weather model's calibration grows by itself; reads public data without credentials and has no trading authority ([reference](docs/reference/kalshi-weather.md#the-weather-worker)) |
| `--kalshi-claims` + `--kalshi-claims-journal` | Forecasts each open weekly jobless-claims market (`KXJOBLESSCLAIMS`) once the prior week's advance figure is out, reads DOL's weekly claims report daily, and records Kalshi's official result; reads public data without credentials and has no trading authority ([reference](docs/reference/kalshi-claims.md#the-claims-worker)) |
| `--kalshi-collect` + `--kalshi-journal` | Collects every page of open Kalshi markets, each market's event (fee terms, mutual exclusivity) and its current book for each series in `--kalshi-series` (default `KXHIGHCHI,KXHIGHNY`) every `--kalshi-collect-interval` (default 15m); reads public data without credentials and has no trading authority ([reference](docs/reference/kalshi-data.md#the-collection-worker)) |
| `--kalshi-cycle` + `--kalshi-cycle-book` | Runs every sleeve of the named Kalshi paper book every `--kalshi-cycle-interval` (default 15m): taker fills against the next recorded book, expiry, settlement from official results, then each sleeve's recipe under its caps, stale-data limits, daily loss brakes and the owner's pause; reads stored records only, calls no model and places no real order ([reference](docs/reference/kalshi-book.md#the-cycle)) |
| `--paper-account-credentials-file` + `--paper-account-id` | Shows the Alpaca paper account and stock prices in the terminal app, read-only ([reference](docs/reference/alpaca-paper.md#account-view)) |
| `--automatic-paper-retention` | Archives and retires sealed decisions and outcomes, rotates feed sources and moves old social posts, finished social research and finished insider-filing cases to an archive, at half of each working limit ([reference](docs/reference/paper-record-archives.md#automatic-retention)) |

Retention does not cover assessments or decision reviews; they keep their
working limits. The retention worker grants no admission, execution or
qualification authority.

History checks refuse in-window spin-offs and unit splits by default. The
[distribution review](docs/reference/theory-check.md) describes the evidence
needed to exclude an unaffected holder.

## Deploy

The Dockerfile builds a static `mantik` binary on Alpine and runs `serve` as a
non-root user. To run it elsewhere, provide PostgreSQL 17, set `DATABASE_URL`
and a strong `MANTIK_API_TOKEN`, and keep the service on a private network: TLS
and remote operator access are not built in.

Releases are tag-triggered: push a `vMAJOR.MINOR.PATCH` tag (optional
prerelease suffix) and `.github/workflows/release.yml` runs `make verify`,
builds the image through `scripts/release_preflight.py`, pushes it to GHCR
by version tag (plus `latest` for stable releases), and publishes a GitHub
release with the CLI binary tarball, image tarball, source tarball, preflight
receipt, a digest-pinned compose file and `SHA256SUMS`. Install any release
with `MANTIK_IMAGE=<digest-pinned-ref> ./scripts/install.sh`.

## Project layout

| Path | Contents |
| --- | --- |
| `cmd/mantik/` | CLI and service entry point |
| `internal/` | Service, storage, CLI and one package per research area |
| `migrations/` | PostgreSQL schema migrations |
| `research/` | Backtesting fixture adapter |
| `scripts/` | Integration, rehearsal and release check scripts |
| `docs/` | Architecture and reference notes |

Useful reading: [architecture](docs/architecture.md),
[dataset and replay contracts](docs/reference/datasets.md),
[experiments](docs/reference/experiments.md) and the
[Alpaca adapter](docs/reference/alpaca.md). The
[documentation index](docs/README.md) lists the rest.

## Contributing

- Bugs and feature requests: [GitHub issues](https://github.com/subculture-collective/mantik/issues).
- Code: open a pull request on GitHub against `main`. See
  [CONTRIBUTING.md](CONTRIBUTING.md) and [SECURITY.md](SECURITY.md).

CI runs `make verify`, the image build, the race-detector tests and the
PostgreSQL integration tests on every pull request.

## License

GNU General Public License, version 3 only (`GPL-3.0-only`). See
[LICENSE](LICENSE).

Historical stock bars can be collected with [`bars-backfill`](docs/reference/daily-backfill.md), using a private resumable journal and an explicitly selected database.
`bars-backfill --source tiingo` retains [Tiingo end-of-day rows](docs/reference/tiingo-daily.md) from 1993, and `bars-coverage` reports their coverage and cross-checks them against DoltHub and Alpaca.
[`rates-backfill`](docs/reference/cash-rates.md) retains the Federal Reserve Board's H.15 3-month T-bill rate (`RIFSGFSM03_N.B`) with the raw release file, its hash and a reviewed availability rule. It no longer fetches FRED's `DTB3` (#198); retained `DTB3` rows stay readable.
[`rtdsm-fetch`](docs/reference/rtdsm.md) retains one Philadelphia Fed RTDSM monthly-vintage workbook (`EMPLOY`, `IPT` or `PCPI`) with its raw body and hash; reads apply `philly-rtdsm-monthly-vintage-next-month-0930-ny-v1`. No real workbook is retained until hypotheses 7 and 8 are registered.
[`strategy-gate --action walk-forward`](docs/reference/portfolio-gates-and-risk.md#walk-forward-from-retained-backfill-bars) runs a declared gate's trials on those bars after computing bar and corporate-action coverage from retained provider pages, applying a reviewed publication rule and checking that a buy-and-hold of the benchmark tracks its reference.
[`programme`](docs/reference/research-programme.md) shows the K = 8 research programme registry and runs one registered hypothesis once under `backtest-gate-v3`, recording the result; a second run is refused.

The [`stock-assets` and `stock-universe` commands](docs/reference/stock-universe.md) retain active/inactive references and screen stored bars by asset identity with explicit survivorship limits.

[`options-backfill`](docs/reference/option-data.md) retains resumable contract listings and explicitly indicative daily option bars and trades in an isolated, append-only store.

Strategies can read [point-in-time indicative option chains](docs/reference/option-chains.md)
with explicit same-session spot inputs and reference-tested European-model IV and Greeks.
The [indicative option order simulator](docs/reference/option-structures.md) admits
up-to-four-leg structures, holds the worst reachable-fill loss as reserve, enforces
cash-book permissions and fixed Greek caps, and records conservative bar fills.
It grants no qualified or broker submission authority.
The [reviewed option recipes](docs/reference/option-library.md) select and size
covered calls, cash-secured puts and margin-only spreads, then run through that
simulator's admission, protected fills and closing. Their retained-data adapter
preserves acquisition clocks. A separate, offline
[retrospective research command](docs/reference/option-retrospective.md) runs
selected 2024-onward archived-price samples under an explicit availability
assumption, preserving original receipts and granting no qualification credit.
The pure [indicator adapter](docs/reference/indicators.md) provides SMA, EMA, RSI,
Wilder ATR, Bollinger bands and rolling return volatility with maintained TA-Lib parity tests.

The [stock strategy library](docs/reference/stock-library.md) adds reviewed trend,
rotation, reversal and low-volatility recipes with pinned upstream replication
tests. [Typed strategy specs](docs/reference/strategy-specs.md) compile bounded
expressions or library recipes into the same engine. The [Kalshi notional
simulator](docs/reference/kalshi-simulation.md) consumes recorded depth and fee
evidence in a separate book, excluded from the portfolio's SPY measure.

The [minimum-capital reporter](docs/reference/strategy-minimum-capital.md)
derives complete fractional recipe baskets at one reviewed snapshot and proves
their financial cent boundaries without changing failed gates. The separate
[Kalshi paper check](docs/reference/kalshi-paper-check.md) retains a diagnostic
notional fill and joins its official settlement to the original forecast and
canonical calibration; its first real-source outcome is still pending.
The read-only [paired score report](docs/reference/kalshi-paper-check.md#matched-forecast-scores) compares each weather and claims model with the market midpoint retained at forecast time.

Daily stock history can be collected by the opt-in [`serve` daily-bar worker](docs/reference/daily-bars-worker.md), with missing-session catch-up and its own readiness scope. The [independent SPY comparison](docs/reference/spy-comparison.md) checks the retained history against another source; its explicit primary-close check passes at the unchanged 5 bps tolerance, with the original raw-SIP and Yahoo-only failures retained as diagnostics.

The [SPY engine check](docs/reference/spy-engine-check.md) compares cash/margin
accounting with scheduled deposits against an independent reference on the
manifest-verified 2016-to-date history.

[Daily strategy oversight](docs/reference/daily-strategy-review.md) adds authenticated, retained evidence reviews and owner retirement. Review reductions take effect on a strictly later decision/rebalance; growth stays inside the existing admitted stage and grants no qualification. Missing comparisons hold or request inactive investigation.

[Owner daily briefs](docs/reference/daily-brief.md) freeze a finalized book prefix for terminal output and an explicitly configured notification outbox. Deposit-adjusted TWR needs exact flow-boundary valuations; SPY needs comparable sourced total-return evidence. Missing evidence remains unavailable. Delivery retries retain one payload and idempotency key; no model, host timer or trading authority is added.

Canonical strategy forward windows use the separate [forward declaration contract](docs/reference/forward-declarations.md). It binds prospective clocks, its own benchmark, minimums and actual trial-family search bound to the capped-book runner, with multiweek holds and no qualification credit. Legacy threshold replay retains its original rules.

Use `mantik forward-trials --action show` or the terminal Forward trials detail to trace stock paper orders, fills, fees and sleeve P&L. The [trial reference](docs/reference/forward-trials.md#paper-order-attribution) explains missing marks and the assessed SPY comparison.

[Forward trials](docs/reference/forward-trials.md) are step 4 of the [research loop](docs/plans/research-loop.md). Each weekday, `mantik forward-trials --action admit` takes history-check leads, best score first, onto a trial book on a second paper account: at most 8 at once and 64 symbols per book. It declares each trial's 126-session window and plan before the trial trades. `mantik trial-collect` then stages one cycle with a sleeve per running trial for that book's own supervisor. The book is funded from the account's recorded equity, and each trial gets at most 1% of it. The units in `scripts/systemd/mantik-trial-*` ship disabled; the reference lists the owner's setup steps. Step 5: once a trial's outcome deadline passes, `trial-collect` assesses it on its forward t alone, at a level divided by the number of trials in the programme. A pass promotes the trial's sleeve to a qualified sleeve on the same book, sized from the qualified share (65% by inverse volatility, at most 20% each), and the daily overseer reviews it like any qualified sleeve. Outcomes are kept for step 6 in `mantik_forward_trial_outcomes` (schema 140). No model admits, sizes, trades, assesses or promotes a trial, and a pass is forward evidence on paper, not proof of profit. Step 6: each theory's [whole record](docs/reference/theories.md#theory-records), from proposal to its trial's outcome, is read back by the next investigation of its stocks and, as counts by kind, by the research desk; a theory that repeats one already tried on the same stocks is dropped.

Prospective strategy qualification uses [predeclared assessments](docs/reference/forward-assessments.md), distinct execution evidence, and automatic paper sleeve admission. Incubation and synthetic fixtures earn no qualification credit.
Daily-alpha assessments exclude the whole episode for a DAY execution after its scheduled regular or early close, even within benchmark custody.

Qualification collection is accepted only by the compiled durable collection
path, which recomputes pinned inputs and decisions. Ordinary journal commands
cannot supply collection authority; see [forward assessments](docs/reference/forward-assessments.md#durable-collection-authority).

The [`book` terminal controls](docs/reference/owner-book-controls.md) show capped
paper equity, sleeves, lifecycle and retained refusal reasons. The configured
owner service session can confirm pause, permanent retirement, one real cash
receipt or hard-halt clear with immutable action IDs and version fences. Real
receipts require a new immutable `owner_receipts` funding mode; legacy synthetic
books cannot mix in real receipts, and receipt-mode workers never auto-credit
missed schedule slots. Missing
owner authentication refuses mutations even in development. The isolated
walkthrough is automated evidence; the owner's terminal checkpoint is outstanding.

The same readback includes [per-fill cash attribution](docs/reference/owner-book-controls.md#per-fill-cash-attribution):
original broker activities, fractional quantity, gross amount, explicit fee,
economic/receipt clocks and cash reconciliation. The separate
[decision attribution](docs/reference/paper-attribution.md#paper-execution) path
retains modeled fill details for new financial ledgers, with entry-only quantity
and both entry/exit fees. Historical missing detail stays unavailable.
