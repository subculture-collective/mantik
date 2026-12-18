# Portfolio market feed

The paper portfolio's active universe comes only from Alpaca's authenticated
`active` `us_equity` asset list. Mantik accepts a symbol only when Alpaca marks
it tradable, gives it a unique asset ID and a supported uppercase symbol, and
lists it on a recognized national exchange. Unknown exchanges and OTC listings
are excluded. The reader skips malformed listings. The source response is bounded at 16 MiB. `Fractionable`
is one input to the funding check.

Each batch obtains at most 150 requested symbols in one authenticated
GET to Alpaca's latest-quotes endpoint, with `feed=iex` and `currency=USD`.
There is no delayed-feed or previous-price fallback. A closed or sparse IEX
response is a valid empty or partial result, so it cannot manufacture an entry.

For every returned quote Mantik requires both positive bid and ask prices and
positive displayed sizes. Bid cents round down and ask cents round up. A quote
older than one minute, from the future, malformed, locked or crossed before
rounding, or outside the requested symbols is rejected. The response digest,
source timestamp and local receipt timestamp travel with each valid quote.

The broker calendar determines the New York regular session date and its exact
open and close. The paper-request journal retains the raw calendar response.
The returned session has revision `1` and input ID `calendar-<sha256(raw)>` so
an automatic review can bind exactly that response. A day missing from the
calendar is closed. This
read-only feed does not approve an opportunity, reserve capital, or submit an
order. A later review must bind suitable retained evidence and its own policy
before any paper execution can occur.

The scanner waits at least 600 milliseconds between batches and at least
30 seconds between the starts of two sweeps. Failed batches increase the
delay. Scan, protection and preflight quote reads share a rolling ceiling
of 160 requests per minute per paper trader. HTTP 429 pauses quote reads
according to the provider retry or reset time. Order cancellation and
reconciliation operate independently of this allowance.
