# Account compliance

`account.CheckCompliance` is a deterministic entry check. It accepts an
authenticated account observation, one intended stock action, and, only for a
legacy broker, an authenticated complete broker-wide order window. It does not
submit, cancel, or approve an order.

The runtime checks eligibility at review and checks the funded cost again before stock submission. A protective sell request returns allowed so
that portfolio safety and the broker's native controls can deliver an exit even
when new entries are unavailable. The caller must still use the usual native
price, ownership, quantity, session, and broker checks.

## Frameworks

| Framework | Entry rule |
| --- | --- |
| `alpaca_intraday` | Require cash, non-marginable buying power and any reported effective power. Reserve the full fee-inclusive cost against reported equity less maintenance margin. This conservative local check uses no PDT count. |
| `unleveraged_margin` | The same cash-only entry rule for a margin account whose portfolio policy forbids borrowing. |
| `cash` | The cash-only rule plus an explicit settled-cash observation. Sale proceeds cannot fund another entry before settlement. |
| `legacy_pdt` | The cash-only rule plus a complete authenticated broker-wide rolling five-NYSE-session order window. It refuses an entry whose possible same-day exit would reach four round trips. |

The modern Alpaca framework reflects the intraday-margin system. It neither
uses the former $25,000 threshold nor infers leverage from reported buying
power. Broker implementations may impose stricter rules, and their refusal is
final.

## Evidence and refusal

Entry evidence must name the expected account, be active, have a nonzero
maximum age, and show neither a block nor a trading suspension. Amounts are
exact decimal strings. Malformed, missing, future, stale, or insufficient
values fail closed.

For legacy PDT, the window is accepted only when it belongs to the same
account, is authenticated and complete, ends no later than the account read,
and is no older than the declared maximum age. Completed same-day round trips,
today's pending same-day position, and a proposed entry that could close today
are counted conservatively. Missing pages and uncertain timestamps refuse the
entry.

`ComplianceResult.Code` distinguishes evidence, cash, settled-cash, account,
leverage, legacy-window, and legacy-limit refusals. It contains no account ID
or order ID.

## Boundaries

This component does not determine whether a strategy has an edge or whether a
trade is profitable. It does not model broker-specific settlement records,
maintenance-margin calculations, or a broker's proprietary intraday deficit
logic. Mantik's settlement reconciler, capped account book, shared-cash check,
and final broker submission validation supply those independent controls.
