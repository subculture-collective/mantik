package commands

// Help is what `mantik help` prints. It lists every command; List reads the
// commands the apps offer from it.
const Help = `Mantik — autonomous paper research bootstrap

Commands:
  book  Inspect capped paper equity, sleeves and refusals; confirm authenticated owner controls
  capped-risk  Direct-database inspection/protective observation; owner controls use book
  model-analyst  Run or inspect a bounded subscription analyst cycle
  forward-declaration Declare and inspect prospective strategy windows; no qualification credit
  research-desk  Run a bounded advisory desk or inspect retained trials
  theory-outcomes  Count how kept theories fared, by kind, signal and cadence, as JSON for a research desk declaration
  incubation  Run gated strategies in the fixed capped paper pool; no qualification credit
  bars-backfill  Retain daily price history for chosen stocks
  bars-coverage  Compare retained daily prices between sources
  options-backfill  Retain daily option price history
  rates-backfill  Retain a published interest-rate series
  rtdsm-fetch  Retain a real-time economic series
  stock-assets  Retain Alpaca's list of stocks
  stock-universe  List the stocks that meet price and volume limits
  strategy-gate  Declare, run or show a strategy test on retained prices
  programme  Run or show a registered strategy research programme
  forward-assessment  Declare or show the assessment of a trading window
  daily-brief  Write the daily report for a paper book
  qual-collect  Collect one qualification cycle from daily bars + live quotes (missed cycles recorded, never back-filled)
  forward-trials  Admit history-check leads or Kalshi recipes (--venue kalshi) to forward paper trials, or show the trials and admission log
  trial-collect  Collect one cycle for every running forward trial on a trial book
  safety-quotes  Keep a supervisor's safety quotes file current
  alpaca-paper  Submit, recover and reconcile stock or protected multi-leg paper orders
  bluesky-watch  Follow a Bluesky account for posts about chosen stocks, or pause one
  investigate  Gather prices, news, corporate actions and posts about one stock, with an optional advisory write-up
  research  Investigate the stocks that are due: ones followed accounts posted about, held, watched or followed
  social-bluesky-resolve  Resolve a Bluesky handle or DID via the public API to pin a watch DID
  sec-cik-resolve  Resolve a ticker to its EDGAR CIK and company name via company_tickers.json
  kalshi-collect  Retain public weather markets and order books
  kalshi-book  Create, show, pause or resume a Kalshi paper book, or open one of its sleeves
  kalshi-weather-predict  Store one pre-close next-day weather probability
  kalshi-weather-settle  Retain a final venue weather result
  kalshi-weather-calibration  Report Brier scores and probability buckets
  kalshi-history-check  Replay the longshot recipe on settled Kalshi markets (a filter, no credit)
  subscription-model  Run a bounded subscription research prompt
  converse  Route operator messages through bounded model-selected supervision tools
  paper-decision-draft-reconcile  Inspect the original retained review without model or review submission
  paper-decision-draft  Retain one advisory model draft and check its typed claims against an actual finalized decision
  supervision-mcp  Serve typed supervision tools over MCP stdio
  paper-attribution  Inspect owner-backed decision, observation and allocation attribution
  social-delay-profile  Summarize retained social/copy source observation, ingestion and availability delays
  paper-decision-finalize  Finalize a research proposal from owned strategy and feed evidence
  paper-decision  Inspect one pinned owned proposal
  paper-history  Page sealed decisions or outcomes at a fixed archive boundary
  allocation-history  Page sealed comparisons and execution records at a fixed archive boundary
  allocation-history-index  Rebuild missing archive indexes through native full-history audit
  allocation-contribution  Sum one decision's reserved funding and execution effects from native history pages
  paper-decisions  Inspect the active owned proposal catalogue
  version  Print the build version and source revision
  serve    Persistent PostgreSQL-backed loopback service
  demo     Run synthetic entry/stop lifecycle (memory, or --api-url URL)
  status   Inspect service state (--format table|json)
  activity Inspect a bounded page of retained audit events
  supervise Interactive read-only activity, cases, news, portfolio, exceptions and library, line by line
  tui     Interactive terminal app: account, stocks, posts, trading records and runs (mantik without a command opens it)
  web     Browser app on loopback behind a sign-in; mantik web link prints a one-time sign-in link
  cases    Inspect current fixture and routing cases with retained references
  observe  Submit fixture observation JSON from stdin
  replay   Run a sealed synthetic dataset at explicit cutoffs
  alpaca-run-collector  Acquire, renew and release a lease for finite quote collection/delivery/publication
  alpaca-collector-loop  Repeat finite regular-session runs on one journal until stopped
  paper-research-loop  Schedule advisory model reviews of finalized entry candidates
  alpaca-collector-status  Inspect retained finite collector history
  alpaca-publish  Publish one validated retained capture under a collector fence
  feed-coverage  Inspect server-validated evidence and collector state
  alpaca-coverage  Inspect retained regular-session calendar/quote coverage
  alpaca-archive  Copy all journal evidence to a new private archive
  alpaca-archive-verify  Verify an archive against its expected SHA-256
  alpaca-restore  Restore and audit an isolated journal copy
  alpaca-session  Run a finite collection session within journal capacity
  alpaca-session-status  Inspect retained session history
  alpaca-collect  Acquire one bounded Alpaca read into a private journal
  alpaca-collection  Inspect retained acquisition status
  issuer-document-collect  Acquire one method-bound issuer distribution document into a private journal
  issuer-document  Inspect a retained issuer document and its rederived parse
  polygon-corporate-collect  Acquire one complete Polygon dividend or split query into a private journal
  polygon-corporate-collection  Inspect a retained Polygon reference collection and its rederived parse
  alpaca-retain  Durably retain an attributed recording in a private journal
  alpaca-submit  Submit bounded pending research inputs to a pinned receiver
  alpaca-journal  Inspect local retained and pending capture counts
  alpaca-normalize  Normalize retained Alpaca price/calendar recordings
  experiment  Compare synthetic baselines and retain attempts
  trial-research-history Inspect native assessments and every retained external attempt
  hypothesis-research-history Inspect combined research history across all plans
  trial-worker-attempt-start Retain an external execution intent
  trial-worker-attempt-report Retain a caller-reported external outcome
  trial-worker-attempt Inspect an external intent and reported outcome
  trial-worker-attempts Inspect every retained attempt for one external job
  trial-worker-attempt-output Export exact reported stdout or stderr
  trial-worker-declare Retain an external job bound to a native trial
  trial-worker Inspect a retained external job declaration
  trial-worker-input Inspect or export one pinned external job input
  external-worker-job Declare a pinned Python fixture comparison
  external-worker-launch Run one owned external comparison attempt
  external-worker-reconcile Inspect or cancel an owned external attempt
  external-worker-result Validate exact external comparison bytes
  worker-job Declare a pinned offline native-fixture worker job
  worker-execute Execute a validated native-fixture job without service access
  worker-result Validate a worker result against its job identity
  worker-launch Launch one explicit private worker attempt in local Docker
  worker-reconcile Inspect or explicitly cancel one retained owned attempt
  library  Inspect the service's compiled synthetic methods and contracts
  news-extraction-admit Approve exact retained candidates for provenance-bound research admission
  news-extraction-admission Inspect reviewed admission and verify its retained links
  news-extraction-start Retain an article, event key and extraction deadline
  news-extraction-complete Complete a retained extraction with exact recorded bytes
  news-extraction Inspect a retained extraction attempt and result
  news-extractions Inspect every retained extraction attempt
  news-extraction-evaluate Compare all recorded outputs with supplied expected claims
  news-local-admit Approve exact retained local candidates for research
  news-local-admission Verify local capture approval and news provenance
  news-local-import Retain caller-reported local captures without model calls
  news-local-capture Inspect one retained local capture with full evidence
  news-local-captures Inspect compact local capture history
  news-local-evaluate Compare every retained local capture with supplied annotations
  news-local-inspect Verify retained local extraction receipts without network calls
  news-extract-switchyard Retain one selected OpenAI route request through Switchyard
  news-switchyard-evaluate Compare all retained Switchyard captures with supplied annotations
  news-switchyard-admit Approve exact retained Switchyard candidates for research
  news-switchyard-admission Verify Switchyard approval and news provenance
  news-switchyard-import Retain caller-reported Switchyard captures without model calls
  news-switchyard-capture Inspect a retained Switchyard capture
  news-switchyard-captures Inspect compact Switchyard capture history
  news-switchyard-inspect Verify retained Switchyard receipts offline
  news-extract-local Retain one bounded local-model extraction request and result
  news-extract Check recorded extractor output against a source-only article
  news-normalize Validate recorded news claims against exact source excerpts
  news-retain Retain a source/claim revision in a private append-only journal
  news-journal Audit retained news records and revision chains
  news-events Inspect declared event groups at an explicit receipt cutoff
  trial-run-execute Execute one retained intent with the native synthetic fixture
  trial-run Inspect retained run metadata or a targeted artifact
  trial-run-resolve Record a missing durable result after its deadline
  trial-assessment Compare retained native metrics with declared conditions
  trial-assessments Inspect all attempt assessments for one registered trial
  trial-attempt-start Retain a pre-execution attempt intent
  trial-attempt-cancel Cancel an intent before execution
  trial-attempt Inspect one retained attempt intent
  trial-attempts Inspect all intents for one registered trial
  hypothesis-trial-register Retain a publication-linked experiment plan
  hypothesis-trial Inspect one registered trial plan
  hypothesis-trials Inspect planned trial lineage for a hypothesis
  hypothesis-assessments Inspect all plans and attempt assessments for a hypothesis
  hypothesis-publish Retain a declaration bound to a current service review
  hypotheses Discover every retained question and publication
  hypothesis Inspect all retained publications for one exact question
  hypothesis-declare Validate and hash a pre-test synthetic hypothesis declaration
  candidate-worker-capture Export retained bound outcome evidence without host inspection
  candidate-capture-inspect Validate a pinned caller-reported capture or export exact output bytes
  candidate-worker-run Execute or reconcile one pinned service intent in its receiver-bound local journal
  candidate-worker-reconcile Collect or explicitly cancel its original owned handle
  candidate-worker-outcomes Inspect one coherent intent/report snapshot and unreported requests
  candidate-worker-outcome-report Retain a pinned caller-reported outcome capture without execution
  candidate-worker-outcome Inspect a pinned outcome or export capture/stdout/stderr
  candidate-worker-intent-start Retain a registration-bound worker intent without execution
  candidate-worker-intent Inspect a pinned intent or export its declared job
  candidate-worker-intents Inspect every retained worker intent and registration pin
  generated-candidate-register Register an exact owner-retained generation candidate
  generated-candidate Inspect a pinned full provenance link or exact artifacts
  generated-candidates Inspect coherent manual/generated registration history
  candidate-register Retain a publication-bound candidate and exact dataset
  candidate-registration Inspect one receiver and registration pin
  candidate-registrations Inspect the complete receiver-owned candidate registry
  candidate-dataset Export a pinned retained dataset with exact bytes
  candidate-generation-outcome-report  Retain exact intent-bound recorded output without model calls
  candidate-generation-outcome  Inspect a pinned outcome/recording or exact output/source
  candidate-generation-outcomes  Inspect coherent generation intent/report history
  candidate-generation-intent-start  Retain an own-publication generation plan and dataset; no model call
  candidate-generation-intent  Inspect a pinned retained intent or exact plan/prompt/dataset
  candidate-generation-intents  Inspect complete retained generation intent history
  candidate-generation-plan Seal an offline generation request without provider calls
  candidate-generation-record Retain exact recorded output and a candidate or rejection
  candidate-generation-inspect Inspect pinned generation evidence or export exact artifacts
  candidate-seal Pin caller-supplied research source without compiling or executing it
  candidate-inspect Validate a sealed source declaration and optional exact dataset
  candidate-build-job Declare a fixed compile-only candidate check
  candidate-build-execute Run a sealed compile job inside its container
  candidate-build-launch Compile one candidate in a credential-free owned container
  candidate-build-reconcile Inspect/recover one retained candidate compile attempt
  candidate-build-result Validate a retained compile-only worker result
  candidate-replay-plan Derive a cutoff-visible synthetic candidate job
  candidate-replay-input Export verified replay inputs with exact dataset bytes
  candidate-property-plan Seal finite sample property requirements
  candidate-property-evaluate Check every eligible sample pair in a retained worker result
  candidate-attempt-run Retain intent and execute or reconcile a candidate request
  candidate-attempt-reconcile Collect the original request handle without relaunching
  candidate-attempt-history Inspect every local candidate attempt and pending intent
  candidate-behavior-job Declare a pinned synthetic behavior worker
  candidate-behavior-execute Run a sealed behavior job inside its container
  candidate-behavior-launch Execute a candidate in a bounded owned container
  candidate-behavior-reconcile Inspect/recover a retained behavior attempt
  candidate-behavior-result Validate a retained synthetic behavior result
  candidate-test-plan Seal explicit synthetic signal expectations for every dataset record
  candidate-test-evaluate Compare caller-reported outputs without executing source
  research-review Run a bounded recorded-model review over targeted news excerpts
  news-review-start Pin and retain a service case review attempt
  news-review-complete Complete a retained attempt using recorded model artifacts
  paper-ledger-rehearsal Inspect one durable synthetic account ledger rehearsal
  paper-ledger-record Record one explicit pinned synthetic ledger entry
  paper-ledger-audit Replay a recorded synthetic reservation ledger offline
  fixture-capital Inspect validated synthetic fixture cash and position
  fixture-capital-bind Bind a pristine fixture to explicit paper funding
  paper-strategy-register Retain an immutable safety-bound native paper definition
  paper-strategy Inspect a pinned receiver-owned definition
  paper-strategies Inspect native paper configuration catalog
  allocation-policy-register Retain one immutable owner policy per account
  allocation-policy Inspect a pinned owned policy
  allocation-policies Inspect the receiver-owned policy catalog
  paper-account-create Retain finite operator-declared paper capital
  paper-accounts List bounded paper account configurations
  paper-account Inspect one paper funding receipt
  news-reviews Inspect every retained review for one news case
  news-review Inspect a retained attempt and current applicability
  news-submit Admit one retained news revision to a pinned research receiver
  news-cases Inspect server news research cases and evidence versions
  news-record Inspect one server-retained news record
  news-close Close a news research case at its current evidence version
  news-inspect Inspect retained claims, with original text only when requested
  trigger-register  Register a fixture trigger from --file JSON
  route-input  Submit attributed routing input from --file JSON
  close-routing-case  Close an operator-owned case explicitly
  operations  Inspect persisted exceptions and recovery attempts
  exceptions  Page retained exceptions without loading audit history
  readiness  Inspect a specific capability scope
  recover  Attempt bounded exception recovery

Use COMMAND --help for flags. The default lifecycle is synthetic paper; explicit provider commands access real services.`
