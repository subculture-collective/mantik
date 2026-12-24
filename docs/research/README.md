# Research and design references

This library will connect literature, executable methods, assumptions, tests,
and retained experiment evidence. Implemented or published methods still need
qualification in Mantik's intended setting. Include unsuccessful experiments
and search history when assessing a candidate.

The October 13 rebuild discussion surveyed these upstream projects for design
ideas. These links are references, not adopted dependencies or verified trading
results:

- [LEAN](https://github.com/QuantConnect/Lean): interchangeable asset-selection,
  signal, portfolio, risk, and execution components.
- [NautilusTrader](https://github.com/nautechsystems/nautilus_trader): shared
  event-driven strategy semantics across replay and ongoing execution.
- [Freqtrade](https://github.com/freqtrade/freqtrade): strategy diagnostic tools,
  including lookahead and indicator warm-up analysis.
- [Qlib](https://github.com/microsoft/qlib): configurable research workflows,
  model examples, and separate signal/portfolio evaluation.
- [RD-Agent](https://github.com/microsoft/RD-Agent): research material to
  implementation, experimentation, and feedback.
- [Hummingbot](https://github.com/hummingbot/hummingbot): reusable controllers
  and terminal operation.
- [OpenBB](https://github.com/OpenBB-finance/OpenBB): shared data interfaces
  for applications and agent tools.
- [VectorBT](https://github.com/polakowo/vectorbt): fast candidate screening
  before more detailed execution evaluation.

The [Augr corpus assessment](augr-corpus-assessment.md) locates the original
reports, paper tracker and downloaded files, records relevant source history,
and maps literature and implementations to candidate library work. Original
papers, reports and operational data remain outside Mantik Git. Recovery and
source inspection do not establish reproduction or performance.

- [Pre-2016 daily history source](pre-2016-daily-history-source.md) — #159
  chooses Tiingo's free tier; source checks, known issues and a proposed
  publication rule.
- [Kalshi poll and news forecasts](../../research/kalshiforward/README.md) —
  scored forward against the market's price, without trading; rules fixed
  2026-12-23.
- [Kalshi economic-release source](kalshi-economic-source.md) — #400 recommends weekly
  jobless claims; waiting on the owner.
- [Non-price data source](non-price-data-source.md) — #195 recommends the
  Philadelphia Fed's real-time data set over FRED/ALFRED, SEC EDGAR and
  Shiller's file; licence checks, owner decisions and a proposed publication
  rule.
- [Social and copy sources](social-and-copy-sources.md) — #14 starts with
  Bluesky and adds X once credits exist; #15 proposes SEC filings, with
  their reporting delays.
- [News acceptance audit](news-acceptance.md) — recorded, local and Switchyard
  extraction interfaces, retained rehearsals and remaining real-news limits.
- [Recorded research contract audit](research-contract-acceptance.md) — review,
  hypothesis and worker coverage, retained evidence and open dependencies.

- [First OpenAI real-news diagnostic](openai-diagnostic-20261019.md) — three
  bounded requests, retained source-bound outputs, strict disagreements and limits.

- [Six-case reported-revenue diagnostic](revenue-diagnostic-20261019.md) — three
  revenue extractions, three abstentions and preserved exact wording differences.
