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
| it is the same strategy as theory N | Two proposals compiled to the same strategy ID. |
| an investigation keeps at most 3 theories | The model proposed more than three that passed. |

A kept theory also records its strategy ID, name, kind (`expression` or the
library recipe), cadence and warm-up in sessions.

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
- `theories`, each kept or dropped as above.
- `recorded_at`, when the service checked them.

Nothing is deleted.

## What happens next

When the service runs with `--theory-check`, each kept theory gets a
[history check](theory-check.md): the engine runs it on about five years of
daily bars, at the usual and a harsher cost and with its windows halved and
doubled, and records it as a `lead` or `dropped` with the reason. A lead
passed a filter on history and nothing more; it is not evidence and starts no
trial. Dropped theories are not checked.

## Service routes

All need the service token.

| Route | Result |
| --- | --- |
| `POST /v1/theories` | Checks a submission and stores its set: `201` when stored, `200` with the stored set when the note was sent before, `400` when the submission itself is malformed. |
| `GET /v1/theories` | `{"sets": [...]}`: the latest 100 sets without their evidence, latest note first. |
| `GET /v1/theories/{id}` | One set with its evidence; `404` with code `theory_set_not_found`. |

A submission is at most 384 KiB with at most 6 proposals and 200 facts.

## In the terminal app

**Research → Theories** lists every theory, newest first: when it was proposed,
the stock investigated, kept or dropped, its history check, its name and
cadence or why it was dropped, the stocks it trades and the reason. The Check
column reads `waiting`, `lead` with its score, `dropped:` with the reason,
`failed (n of 3)`, or `—` for a theory dropped when it was proposed. Opening a
row shows the spec, the proposer, each piece of evidence it cites and the
[history check](theory-check.md#in-the-terminal-app). A note under
**Investigations** lists its theories too.

## Rollback

Releases before this change refuse schema 136. Going back to one needs the
database dump taken before the upgrade, restored into an empty database. The
note files keep the proposals either way.
