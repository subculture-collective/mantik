# Two stock recipes for a frozen basket

Freeze a paper-research basket from a completed market scan before looking
at either rule's returns. Keep the input export, source records, receipt and
submission in a private directory outside Git.

```sh
mise exec -- go run ./research/stockrecipes --freeze "$BASKET_DIR/input.json" "$BASKET_DIR/receipt.json"
mise exec -- go run ./research/stockrecipes --submission "$BASKET_DIR/receipt.json" > "$BASKET_DIR/submission.json"
```

Set `BASKET_DIR` to that directory before running the commands.
The command reads local files. It does not fetch data or submit theories.
Freeze creates a new receipt and refuses to overwrite an existing one.
Use the saved submission for every retry. If you need to recover the file,
`--submission` checks the receipt digest and emits the original bytes without
reading the inputs again. The alphabetically first selected symbol keys the
note, and both proposals contain all 20 symbols.

### Prepare the offline input

| JSON field | Required evidence |
| --- | --- |
| `scan_id`, `scan` | Original stored scan identity and complete `market-scan-v2` record. The scan's session and observation time fix the selection date and cutoff. |
| `reference` | Source `id` and RFC 3339 `observed_at` matching the scan's original reference clock. Use that archived roster and eligibility metadata as of the scan. A later roster is a different experiment. |
| `bars`, `actions` | Source `id`, RFC 3339 `observed_at`, and inclusive `from` and `through` session dates covering the 253 exchange sessions ending on the scan session. Use immutable source identities and retain the underlying captures. Each source clock must be at or before the scan clock. |
| `candidates` | Every listed asset counted in the original scan, plus any archived delistings you want recorded. Supply the fields below. The count and all ranked scan identities must reconcile with the roster. |

For each candidate, provide `asset_id`, `symbol` and `kind` (`common_stock`,
`fund` or `other`). For common stocks, explicitly set `eligible` from the
dated metadata. Use `delisted_on` for delistings known by the scan session.
For each eligible listed common stock, supply `listed_from` (the first
listing date), `bars` in Mantik's raw daily-bar format and `actions` in
Mantik's corporate-action format. Raw bars include asset ID, ticker, date,
OHLC and VWAP decimal strings, share volume, trade count, revision and
publication, observation and availability timestamps. Actions carry
`source_id`, `kind` (`split` or `cash_dividend`), `ex_date` and `known_at`.
Supply split ratios as `from` and `to`, and dividends as `amount` and
`pay_date`. Use an empty action array only when the source confirms full
coverage with no actions. A missing array or a missing session bar within
the covered listing period fails the freeze. The command checks the
export's declared coverage and consistency. The operator must verify
source completeness before archiving it.

### Selection and receipt

The 253-session history requirement covers the longer rule's 231-session
return ending 21 sessions ago. A newer listing with complete coverage
since listing is excluded for insufficient history. Funds, other
securities, ineligible assets and known delistings are also excluded.
Rank the remaining stocks by exact average raw closing price times raw
share volume over the 20 exchange sessions ending on the scan date.
Break ties by ticker and require all 20 stocks. Raw dollar turnover uses
the price and share count on each day's basis. For history coverage,
Mantik adjusts earlier prices for splits and cash dividends, and share
volume for splits only.

The receipt records source identities and clocks, per-asset bar digests,
applied corporate actions, exclusions and the ordered basket. Its
SHA-256 covers the compact JSON encoding of the receipt, including the
submission string. Later bar and action revisions are ignored at the
frozen source clocks. The original roster can omit earlier delistings
and other historical constituents. The receipt flags this survivorship
limitation and cannot establish a representative historical universe.

Positional symbols still support a synthetic smoke test.
`mise exec -- go run ./research/stockrecipes AAA BBB CCC DDD EEE FFF GGG HHH`
prints the example submission. Keep the example out of the research loop.

The two proposals came from the December 2026 Codex review. The question
is the excerpt of the brief hashed in the proposer record. The two sources
are published research, recorded as news, with no claim about today's basket.
To enter the ordinary research loop, an authorized operator submits the
reviewed JSON once to [POST /v1/theories](theories.md). Do not submit a
different basket after seeing a result without declaring a new experiment.

| Identity | Score | Rebalance |
| --- | --- | --- |
| `skip_month_v1` | Return over 231 sessions ending 21 sessions ago | First decision each New York month |
| `weekly_reversal_v1` | Negative five-session return | First decision each New York ISO week |

Both rank adjusted closes. Keep a previous pick through rank five, then fill
up to four slots in score order. Ranks are relative even if every return is
negative. Each slot targets 22.5% of the sleeve, so absent scores leave cash.
The rules are long only with at most 90% target gross and no borrowing.
No runtime model, ticker override, external data or separate order path is involved.

The [history check](theory-check.md) must keep a lead at the normal and
stress costs. Keep its neighbour checks and deflated score. Only ordinary
[forward admission](forward-trials.md) can allocate capital. All existing
quote, exposure, protective exit, drawdown and window controls apply.
Budget two tests in the research decision, one per recipe. The service
increments shared K only for each admitted trial. Require positive matched
SPY excess, the forward-only test at 5% divided by K and all existing
evidence checks. Keep a failed rule failed. A change of window, selection,
or sizing needs another version and a new test.
