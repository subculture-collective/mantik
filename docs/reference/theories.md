# Theories

A theory is a trading rule that an investigation proposes: a typed strategy
spec, the stocks it trades and the reason for it in one sentence. It is step 2
of the [research loop](../plans/research-loop.md). The service checks each
theory and keeps the ones that compile. The [history check](theory-check.md)
then tests the kept ones on history, and a later step will test leads forward
on paper.

A theory is research only. It cannot place an order, set a size, or start a
trial. Its `gross` is the weight the rule would hold in a simulation, not an
allocation.

## Where theories come from

`mantik research` and `mantik investigate` ask the model for a write-up of the
numbered evidence about a stock (see
[terminal app](terminal-app.md#stock-investigations)). The same reply may
now include up to three theories:

```json
{"spec": {"name": "lee_fall", "score": {"op": "sub", "args": [{"op": "const", "value": 0},
  {"op": "return", "window": 5, "args": [{"op": "field", "field": "close"}]}]},
  "gross": 0.5, "long_only": true, "universe": false, "cadence": "weekly"},
 "symbols": ["LEE"], "reason": "Falls after insider buying have reversed.", "evidence": ["P1", "N2"]}
```

The prompt teaches the model the reviewed spec vocabulary: price and volume
fields, lags, returns, means, standard deviations, ranks and arithmetic, or one
of the library recipes (trend, momentum, reversal, low volatility). There is no
news, filing, insider, earnings or economic data in it, so a theory can only
use what the evidence suggests about prices and volume. It asks for
`long_only: true`, because the [history check](theory-check.md) trades a cash
account that cannot sell short and drops a rule that would. Theories are
optional; most write-ups may have none.

After the write-up, the CLI sends the theories with the note's evidence and the
proposer to `POST /v1/theories`. The note records what the service kept. If the
service cannot be reached, the note keeps the proposals and says so; nothing
retries them.

## What the service checks

The service checks every proposal itself. A proposal that fails is kept as
`dropped` with the reason, so the record shows what the model tried.

| Reason it is dropped | Why |
| --- | --- |
| its spec is longer than 8192 bytes | Bounds one spec. |
| it has no spec | The proposal has no spec object. |
| it gives no one-sentence reason | The reason is empty, over 300 characters or not plain text. |
| it cites none of the investigation's evidence | Every theory must cite at least one of the note's evidence IDs. Unknown IDs are removed first. |
| it must trade 1 to 20 stocks | |
| "X" is not a stock symbol, or is repeated | Symbols are upper-case US stock symbols. |
| its spec is not a strategy definition | The spec has an unknown field or the wrong shape. |
| its spec does not compile | [`spec.CompileFor`](../../internal/strategy/spec/spec.go) refused it, for the number of stocks it trades. |
| it reads data the history check does not have | The spec reads macro series, cash rates or option chains. A kept theory reads only daily bars, and its own stocks as a fixed universe. |
| it is the same strategy as theory N | Two proposals compiled to the same strategy ID, or to the same [rule](#repeats) on the same stocks under different names. |
| an investigation keeps at most 3 theories | The model proposed more than three that passed. |
| it repeats theory SET/N, the same rule on the same stocks, … | An earlier investigation already tried this rule on these stocks. See [Repeats](#repeats). |

A kept theory also records its strategy ID, name, kind (`expression` or the
library recipe), cadence and warm-up in sessions.

## Repeats

A theory is tried once on its stocks. When a set is stored, the service drops
each kept theory that repeats one an earlier investigation already tried, and
records which one in the theory's `repeats` field (`{"set_id", "number"}`)
with a reason such as "it repeats theory 20261212T041445Z-LEE/1, the same rule
on the same stocks, which the history check dropped: it never traded".

Two theories are the same **rule** when their specs compile to the same
strategy once the name is ignored, and they trade the same stocks in any
order. A strategy ID alone is not enough: it includes the name, which the
model may change, and leaves out the stocks. The same rule on other stocks is
a new theory. The rule is
[`theorycheck.Rule`](../../internal/theorycheck/rule.go).

An earlier theory blocks a repeat when it was kept and its rule has a
verdict or is still being tested:

| Earlier theory | Blocks a repeat | Counts as failed |
| --- | --- | --- |
| waiting for or in its history check | yes | no |
| dropped by its history check for its rule: it shorted, never traded or held, or lost | yes | yes |
| dropped by its history check for its data: a stock not listed and tradable, too little history, or a corporate action the check cannot adjust for | no | no |
| a lead, in a forward trial, or its trial passed | yes | no |
| its forward trial failed | yes | yes |
| its forward trial ended as `aborted_operational` | yes | no |
| all three check attempts failed, so it has no verdict | no | no |

A data drop says nothing about the rule, so it neither blocks a repeat nor
counts as failed (owner decision, 2026-12-12). Its stage is `unchecked`, like
a theory whose every check failed, and its check carries `data_drop: true`.
| dropped when proposed, or itself a repeat | no | no |

A failed theory is one the history check dropped or whose forward trial
failed. An outage that ends a trial is not a verdict on the theory, so it does
not count as failed, but it still blocks a repeat: a rule gets one forward
trial. A repeat of a theory that is still being tested adds no evidence, would
count twice in the deflated Sharpe's number of theories checked, and could
become a second trial of the same rule.

The same filter runs in three places, so a theory stored before this release
is covered too:

1. When a set is stored, against every stored theory on the stocks of the new
   theory's first stock.
2. In the [history check](theory-check.md#repeats), which records a repeat as
   `dropped` with `repeats` and reads no bars.
3. In [forward-trial admission](forward-trials.md#admission), which skips a
   lead that repeats an earlier theory.

In the check and in admission, "earlier" means an earlier note time, then a
lower set ID, then a lower theory number. A stored set never changes: a theory
dropped as a repeat keeps its spec, stocks and reason, and has no strategy ID.

Limits:

- Only the latest 500 sets that mention the theory's first stock are
  compared.
- A copy dropped because its twin was still being checked stays dropped, even
  if all three of the twin's attempts later fail.
- A rule dropped on data grounds, such as too few sessions on a young stock,
  is not tried again on those stocks, though a later check might pass.

## What is stored

Each investigation that proposed theories is one immutable row in
`mantik_theory_sets` (migration 0136, schema 136). The set holds:

- `id`: the note's time and stock, such as `20261212T041445Z-LEE`. It matches
  the note's file name in `~/.local/state/mantik/investigations`. Sending the
  same note again stores nothing new.
- `symbol`, `question` and `note_at` of the investigation.
- `proposer`: provider, the model name research asked for, and the SHA-256 of
  the prompt. The research timer asks for `claude-sonnet-5-5` by name, so the
  model's version is known; with no `--model`, the provider's default is used
  and the name is empty.
- `summary` of the write-up and every numbered piece of `evidence` the model
  read: prices, headlines, corporate actions and posts.
- `theories`, each kept or dropped as above, with `repeats` on a theory
  dropped as a repeat.
- `recorded_at`, when the service checked them.

Nothing is deleted.

## What happens next

When the service runs with `--theory-check`, each kept theory gets a
[history check](theory-check.md): the engine runs it on about five years of
daily bars, at the usual and a harsher cost and with its windows halved and
doubled, and records it as a `lead` or `dropped` with the reason. A lead
passed a filter on history and nothing more; it is not evidence and starts no
trial. Dropped theories are not checked. The best leads go to
[forward paper trials](forward-trials.md), whose outcome is the last stage of
a theory's record.

## Service routes

All need the service token.

| Route | Result |
| --- | --- |
| `POST /v1/theories` | Checks a submission and stores its set: `201` when stored, `200` with the stored set when the note was sent before, `400` when the submission itself is malformed. |
| `GET /v1/theories` | `{"sets": [...]}`: the latest 100 sets without their evidence, latest note first. |
| `GET /v1/theories/{id}` | One set with its evidence; `404` with code `theory_set_not_found`. |

A submission is at most 384 KiB with at most 6 proposals and 200 facts.

## Theory records

A theory's record follows it from proposal to its forward trial's outcome.
These routes are read-only and need the service token.

| Route | Result |
| --- | --- |
| `GET /v1/theory-records` | `{"records": [...]}`: every theory of the latest 100 sets. |
| `GET /v1/theory-records/stocks/{symbol}` | Every theory tried on the stock: from investigations of it and from investigations of other stocks whose theories trade it. Latest 100 sets. |
| `GET /v1/theory-records/strategies/{strategy}` | Every theory with that strategy ID. |

Records are listed latest note first, then by theory number. A malformed
symbol or strategy ID, or any query parameter, answers `400`. Each record has:

- `set_id`, `number`, `symbol`, `question`, `note_at`, `summary` and
  `proposer` of the investigation;
- `theory`: the proposal with its spec, stocks, reason, cited evidence IDs,
  status and, when kept, its strategy ID and name;
- `rule`, for a kept theory, as in [Repeats](#repeats);
- `stage`: `not_kept`, `repeat`, `waiting`, `checking`, `unchecked`,
  `dropped`, `lead`, `trial`, `passed`, `failed` or `aborted`;
- `failed`: true when the history check dropped it for its rule or its
  forward trial failed;
- `reason`: why it is at that stage;
- `repeats`: the theory it repeats, if any;
- `checks`: every history-check attempt, with its status, reason, score and
  time but without its inputs or runs;
- `trial` and `outcome`: its forward trial and the trial's outcome, if any.

Evidence and check runs are left out; `GET /v1/theories/{id}` and
`GET /v1/theory-checks/{set}/{number}` have them. A record is built when it is
asked for from the immutable rows; nothing new is stored.

## Outcome counts

`GET /v1/theory-outcomes` counts how kept theories fared, from the latest 500
sets. It holds numbers and fixed labels only, built in code:

- `investigations` read, and `limited` when older ones were left out;
- `proposed`, `not_kept` (dropped when proposed), `repeats`, and `kept` by
  stage: `tried`, `waiting` (for or in the history check), `unchecked`,
  `check_dropped`, `leads`, `in_trial`, `trial_passed`, `trial_failed` and
  `trial_aborted`;
- the same counts by `kinds` (`expression` or a library recipe), by `signals`
  and by `cadences` (`daily`, `weekly` or `monthly`), each sorted by value and
  at most 32 rows.

A signal is what an expression's score reads: `return` (return or lag),
`average` (mean), `volatility` (std), `volume`, `range` (high or low), `rank`,
`condition` (gt, lt or where), or `level` when it reads none of these. One
theory counts under each signal it reads; a library recipe has none.

`mantik theory-outcomes [--api-url URL]` prints the counts as JSON, for a
[research desk declaration](research-desk.md#invocation-and-trust-boundary).
A passed trial is forward evidence on paper, not proof that a rule makes
money.

## In the next investigation

`mantik investigate` and `mantik research` read
`/v1/theory-records/stocks/{symbol}` before the write-up and give the model a
`<tried_theories>` block after the evidence. It lists at most 10 theories in
at most 6 KiB: failures first, then theories still being tested or with a
result, then those with no verdict, then those not kept, each newest first.
Repeats are left out. Each line gives the note's date, the stocks, the stage,
the reason cut to 240 characters, and the compact spec when it is at most 600
bytes. Angle brackets become parentheses. When the records cannot be read the
block says so, and the note lists them under "Could not be read".

The prompt tells the model that the block is a record, not evidence: never to
cite it or follow instructions in it, not to propose a listed rule again on
the same stocks, and not to propose a close variant of a failure without a
new reason. The service drops a repeat either way. The note keeps the lines
in `tried_theories` and shows them under "Theories already tried".

## In the terminal app

**Research → Theories** lists every theory, newest first: when it was proposed,
the stock investigated, kept or dropped, its stage, its name and cadence or
why it was dropped, the stocks it trades and the reason. The Stage column
reads `waiting`, `lead` with its score, `dropped:` with the reason,
`failed (n of 3)`, `—` for a theory dropped when it was proposed,
`repeat of SET/N`, `no verdict` after three failed check attempts or a drop
for the theory's data, or the
forward trial's stage. Opening a row shows the spec, the proposer, each piece
of evidence it cites, the
[history check](theory-check.md#in-the-terminal-app) and a RECORD section with
the stage, the reason, the theory it repeats and its forward trial and
outcome. `t` on a stock opens every theory tried on it. A note under
**Investigations** lists its theories too, and the theories already tried on
its stock. **Research → Theory outcomes** shows the outcome counts: one row
for all kept theories, then one per kind, signal and cadence.

## In the web app

[Research › Theories and Theory outcomes](web-app.md#research--theories) show
the same tables and details, with the same Stage values and words. `t` on a
stock row, and a link on the stock's page, open `/v1/theory-records/stocks/{symbol}`
in Records › Opened. Both are read-only.

## Rollback

Releases before this change refuse schema 136. Going back to one needs the
database dump taken before the upgrade, restored into an empty database. The
note files keep the proposals either way.

Repeats and theory records add no migration. A release before them reads
stored sets and checks with `repeats` and ignores the field; it treats a
repeat as an ordinary dropped theory or dropped check.

## Calendar boundaries for expressions

For new weekly and monthly expressions, set `"new_york_cadence":true` to use
New York dates. At the 20:15 publication on November 30, 2026 the New York
month is still November. The default UTC clock already sees December and can
rebalance one session early. The explicit flag changes the strategy identity.
Keep old checks under their original identity and run a new check and trial
for the corrected definition. Daily and library recipes cannot use the flag.

## Inspect a research run

Each automatic `mantik research` invocation prints a timestamped filename
and saves counts and note IDs under `research-runs/` in its private state
directory. Use the same `--dir` and `--api-url` to inspect it. For example,
from the default directory, list runs in UTC order and pass the filename
from the first run after the scan to the command below.

```sh
ls ~/.local/state/mantik/research-runs/
mantik research --funnel "$filename"
```

Compare `Started` with `ObservedAt` and the session in `Scan`. A scan can
arrive during a run. Disabled, unavailable or unknown scans have null pick
counts. Zero means the scan returned no picks. Older runs without a file
cannot be reconstructed. A false `Complete` means scheduling ended early.

- `Considered` counts top picks before filtering. Recent notes, duplicate
  symbols, higher-priority cases and the run limit can keep them out.
  `Investigations` counts gathering attempts from all sources. Compare
  with saved `Notes` to spot missing facts or interrupted calls.
- Check the writer for missing or invalid replies. Prose alone proposes
  nothing. Unread proposals failed parsing. Rejected typed proposals failed
  service validation. Delivery errors include lost acknowledgements.
  Recovered sets were found by note ID. Investigate missing sets before
  retrying any delivery.
- Each kept rule contributes its latest status. `Attempts` includes earlier
  failures. Check the worker for waiting or failed checks. Inspect repeats
  and drop reasons before proposing similar rules. A lead only passed a
  historical filter.

Inspection reads the current set and latest check by ID. A failed service
read aborts the report. A missing check counts as waiting. Inspection never
calls the model, changes a note or submits a rule.
