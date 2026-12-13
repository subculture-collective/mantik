# Kalshi paper book

Kalshi has no paper account that fills against the real market, so Mantik
keeps its own paper trading for Kalshi. A paper book holds a paper balance in
PostgreSQL and splits it into sleeves. Each sleeve trades through its own
[`NotionalBook`](kalshi-simulation.md): taker fills against recorded depth,
Kalshi's fees, and official settlement. Nothing in the book places a real
Kalshi order or holds Kalshi credentials. Amounts are integer microdollars.

## Sleeves

A sleeve is funded from the book's unallocated balance when it opens and
keeps its own cash, positions, quotes and fills. Its label is fixed:

| Label | Credit |
| --- | --- |
| `rehearsal` | None. The report says "none: a rehearsal sleeve earns no credit". |
| `trial` | Only from its forward-trial assessment. |
| `promoted` | Passed its forward trial. |

The sum of the sleeves' capital cannot exceed the book's paper balance.

## Command log

The book is an append-only log of commands. Loading a book replays the log
through `NotionalBook`, so a reloaded book gives the same report as the run
that wrote it. Commands:

| Kind | What it records | Evidence hashes |
| --- | --- | --- |
| `open` | A sleeve, its label and capital | none |
| `order` | A taker order and its cutoff, with the number of fills that follow; or a maker quote | taker: market, series, event, book; maker: market, event, book, calibration, prediction |
| `fill` | One taker fill, right after its order | book, series, event |
| `cancel` | A maker quote withdrawn | the quote's hashes |
| `expiry` | Elapsed maker quotes ended at a clock | none |
| `settlement` | Kalshi's official result for one market | the retained result |
| `pause`, `resume` | The owner's pause, for the whole book | none |

Replay does not re-read source records: it applies the recorded fills with
the arithmetic `Execute` used and checks that each fill belongs to its order,
respects its limit and carries its order's evidence hashes. The hashes name
the retained market, book, event and settlement records, so a fill can be
checked against its sources later.

A paused book refuses new orders and maker quotes. Cancels, expiry and
settlement still apply, so a pause never strands risk. Maker quotes never
fill yet (maker fills are later work), and no worker runs the book on a
schedule yet.

## Versions

A book's version is the number of commands in its log. A writer loads the
book, makes its changes in memory and saves them at the version it read
(`kalshi.PaperBook.Save`). If another writer saved first, the save fails with
`ErrPaperBookStale` and the writer must reload. PostgreSQL locks the book row
for each append, so of two writers at the same version exactly one succeeds.

## Tables

Migration `0144_kalshi_paper_books.sql` (schema 144) adds three append-only tables:

- `mantik_kalshi_books`: ID, paper balance, creation time;
- `mantik_kalshi_book_sleeves`: each sleeve's label and capital, written with
  its `open` command;
- `mantik_kalshi_book_commands`: the log, keyed by book and sequence number,
  with kind, sleeve, clock, evidence hashes and JSON payload.

Triggers refuse `UPDATE`, `DELETE` and `TRUNCATE` on all three. Checks refuse
an unknown kind or label, a malformed hash, an order, fill or settlement
without evidence, and a command for a sleeve that was never opened.

## Command

```sh
mantik kalshi-book --action init --book weather --balance 1000
mantik kalshi-book --action open --book weather --sleeve rehearsal --label rehearsal --capital 100
mantik kalshi-book --action show --book weather
mantik kalshi-book --action pause --book weather
mantik kalshi-book --action resume --book weather
```

The command reads `--database-url`, or `DATABASE_URL` when the flag is
absent. Balances and capital are dollar amounts such as `250` or `12.50`.
`init` is repeatable with the same balance and refused with another one.
Every action prints the book's report as JSON: kind `kalshi_paper_book`, the
version, whether it is paused, the paper balance and unallocated balance, and
one entry per sleeve with its label, credit and notional report. Like the
notional report it has no return field and is never compared with SPY.
