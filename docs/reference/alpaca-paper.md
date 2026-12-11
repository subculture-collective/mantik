# Alpaca paper adapters

`mantik alpaca-paper` provides a separate, fixed-paper-endpoint adapter for
simple stock day orders. The existing `alpaca.Client` remains market-read only.
This adapter is a manual integration path for #59. Capped-book allocation,
risk admission and automatic strategy execution still belong to #71–#77.

The credential file is current-user mode 0600 JSON containing either `key`
and `secret`, or `oauth_token`. The command requires the expected paper
`--account-id` and an absolute private `--journal` directory. Every operation
checks `/v2/account` against that account and the journal's immutable binding.
Blocked or inactive accounts fail closed. Redirects are refused. No live
origin or endpoint override is exposed.

The separate [multi-leg lifecycle](alpaca-mleg-paper.md) adds `mleg-open` and
`mleg-close` actions with local OptionBook admission, one dedicated funding
snapshot and reconciled protection-preserving closes. Its signed option limits
do not change the stock order grammar.

## Submit and recover

`--action submit --input` takes a JSON order with `client_order_id`, `symbol`,
`qty`, `side`, `type`, `time_in_force` and, for limits, `limit_price`. Supported
types are market and limit, with day time in force and exact decimal strings.
The asset endpoint must identify a tradable US equity. A limit price must sit
on the venue tick: a whole cent at $1 and above, $0.0001 below. The adapter
refuses an off-tick limit before writing any intent; `alpaca.StockLimit` rounds
buys up and sells down to the tick.

The journal owns a process lock. It fsyncs the order intent before the only
POST. Every later invocation with the same client ID does only a lookup using
`/v2/orders:by_client_order_id`, including after a process exit or HTTP 404.
Research-journal rollover retains the paper account binding, every order
intent, and every `paper-rejected-*` rejection record in the active
directory, including when cleanup resumes on reopen.
Raw response files are exported with the other working evidence. These
permanent submission fences cannot be retired by rollover.
An unavailable lookup leaves the submission unresolved. It never authorizes
another POST. A different order under that ID conflicts. Do not use a fresh
client ID to work around an unresolved submission.

A definite rejection is different. When the POST returns 400, 403 or 422 and
the lookup by client ID then returns 404, the venue never created the order.
The adapter writes `paper-rejected-<client ID>.json` and returns
`alpaca.ErrPaperRejected`; later lookups that still return 404 return the same
error. The client ID stays fenced and is never posted again. The capped book
records a `reject` event that releases the reservation, so the next cycle can
try again under a new client ID. A 408, 429, 5xx, transport failure or an
order the venue can find is never recorded as rejected.

A lookup that still returns 404 two minutes (`alpaca.AbsentAfter`) after the
intent was retained records the same rejection, with reason
`resolved_absent_after_2m0s`, so the capped book releases the reservation on
that sync without an operator (decision 30). `--action resolve-absent
--client-order-id` is the operator's form of the same check. It does not POST
and records the rejection only when the intent is at least two minutes old and
the venue still returns 404 for that client ID.

`AbortUnsubmitted` fences a client ID that has no intent, so the capped book
can release a reservation whose POST never happened. It first looks the client
ID up at the venue. When the venue has that order, the journal is older than
the book, for example after restoring one without the other: abort returns
`alpaca.ErrJournalBehindVenue` and writes nothing. An inconclusive lookup
returns `alpaca.ErrSubmissionUnknown`. Only a 404 writes the abort fence.

`(*alpaca.Journal).PaperRecords` reads a stock journal's intents, aborts,
rejections and response count, with a digest of its file inventory, without
contacting the venue. The incubation recovery identity uses it. The recovery
drill's `intent-retained` and `order-posted` interruption points sit just
before and just after the POST.

Raw HTTP responses (including errors and partial bodies) are stored with
method, path, status, observation time, digest and original bytes before any
normalization. Retention failures stop the operation. Order responses must
match the retained intent. The journal keeps credentials out of its records;
account and order records remain private financial data outside Git.

`--action cancel --client-order-id` looks up a previously declared order and
requests cancellation by venue ID. Cancellation acknowledgement is not final
cancellation; read the order again with its retained submit input to confirm.

## Fills and reconciliation

`--action fills --after` takes an explicit RFC3339 lower bound, retains the raw
fill activities, and paginates up to 100 pages of 100 records. It returns the
original fill objects, including quantities, prices and any venue fee fields.
It does not infer fills from order status or assume missing fees are zero.

`--action reconcile --input` takes a JSON map from venue asset ID to signed
share quantity for the **whole account**. It returns every missing, unexpected
or unequal quantity, using exact rational comparison. An empty result means
the positions matched that snapshot. It does not establish ledger equity,
cash, pending-order or fee reconciliation. Other books in the same paper
account must be included explicitly; they are never canceled or adjusted.

## Account view

`mantik serve --paper-account-credentials-file FILE --paper-account-id ID`
shows the paper account in the TUI: equity, cash, buying power, positions and
the latest orders, on the Overview and Portfolio tabs and in the sidebar. The
Overview also says which live data sources are on. The synthetic demo stays
hidden while an account is configured.

The service reads the account with GET requests only, at most once every 15
seconds, and refuses an account whose ID differs. It cannot place or cancel an
order. The endpoint is fixed to Alpaca paper, so live-account credentials do
not work. `GET /v1/broker-account` returns the same reading: 404 when no
account is configured, 502 when Alpaca could not be read. Readings are not
retained and are not evidence for a decision, a fill or qualification.

## Evidence limits

Loopback tests exercise ambiguous transport/HTTP results, restart recovery,
immutable identity, raw-before-decode retention and signed share differences.
A manual placed/canceled paper order is adapter evidence, not protected
positions, a capped strategy book, profitability or forward qualification.

Provider contracts: [create order](https://docs.alpaca.markets/us/reference/postorder)
and [lookup by client ID](https://docs.alpaca.markets/us/reference/getorderbyclientorderid).

On 2026-11-15 on Kvant, the adapter used the existing paper OAuth profile to
place one SPY day buy limit for one share at $1, read back `accepted`, cancel
that exact declared order, and recover it by the original client ID with
status `canceled`. Its full-account position comparison returned zero
quantity differences against the preflight snapshot. The order did not fill.
Private original responses and the result receipt are retained under
`/tmp/mantik-wave1-paper-evidence/`; no credential or account response is in
Git. This is order-submission and reconciliation evidence only, not the
later protected-position exit check #107.
