# Free delisting-return dataset (Epic L #261, implemented 2026-12-10)

**Status: implemented as a survivorship-reduced free dataset. It does not
claim completeness.**

## Sources (all free)

- **Membership/removal facts:** SEC EDGAR Form 25 / 25-NSE filings
  (`internal/secfilings/delisting.go`). Acceptance timestamp is the
  conservative `KnownAt`. Raw responses retained in the private SEC
  journal by the existing worker patterns (`RecordRaw`).
- **Final bars:** Alpaca/Tiingo retained bars already in Mantik, joined by
  stable asset ID — never by ticker alone (ticker reuse).
- **Terminal consideration:** derived only from retained facts (cash
  per-share, stock ratio × acquirer close, mixed, or zero-recovery
  bankruptcy/liquidation) via `DeriveTerminalReturn`. Anything else is
  `unavailable` — never a conventional -30% guess.

## Retained shape

`marketdata.Delisting{asset_id, cik, leave_date, known_at, source_id,
terminal_return, return_basis}` with bases `cash|stock|cash_stock|
zero_recovery|unavailable`. Validation: observed bases require a return
≥ -1; unavailable requires empty.

## Gate binding

`WalkForwardGate.Delistings` validated at preparation (declared gate
assets, valid facts, one per asset). **Terminal returns are not applied yet**,
so preparation refuses an asset that leaves before the gate's last session: its
missing sessions would fail the evaluation's coverage check only after the
trials ran.
`CheckCoverageWithDelistings` can already count a mid-window leaver
(`DelistedObserved`/`DelistedUnavailable`). Gates without
delistings keep the legacy `CheckCoverage` and identical digests (pinned
test passes). `GateSource.DelistingsKnown(at)` serves known-at filtered
facts; `DelistingSetSource` adapts the retained set for strategy reads.

## Limits (explicit)

- Alpaca's inactive catalogue is incomplete; some delisted companies are
  absent entirely.
- Form 25 layouts vary; unparseable documents are retained raw and skipped.
- Many performance/regulatory delistings have `unavailable` terminal
  returns. Reports continue to set `possibly_survivor_biased: true`.
- This is **survivorship-reduced, not survivorship-free**. Upgrade path:
  CRSP (or Sharadar) when access exists — the retained shape above already
  matches what such a source would populate.
