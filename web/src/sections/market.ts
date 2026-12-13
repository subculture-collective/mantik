// Stocks › Market scan and Stocks › All stocks, copied from scanPane and
// allStocksPane in internal/cli (tui_scan.go, tui_all_stocks.go).
// TestWebMarketFixture writes Go's rows and head line for the fixtures
// market-scan.json and market-closes.json to testdata/market.json, and
// market.test.ts expects the same here.
import type { marketscan, service } from "@/api/types.gen";
import { price } from "@/lib/format";
import { compact, decimal, fixed, known, moveTone, percent, percentMove, plainText, plural } from "@/lib/money";
import { stockLink } from "@/lib/stock";
import { shortTime } from "@/lib/time";
import type { Cell, Column, Pane, Row } from "@/table/pane";

const numCell = (text: string, v: number): Cell => (known(v) ? { text, num: v } : { text });
const moveCell = (v: number): Cell => ({ text: percent(v), tone: moveTone(v), ...(known(v) ? { num: v } : {}) });

export const noScan = "No market scan yet. The service scans the market after each session's close when it runs with --market-scan.";

const scanColumns: Column[] = [
  { id: "stock", title: "Stock", width: 7 },
  { id: "lists", title: "Lists", width: 20 },
  { id: "move", title: "Move", width: 8, right: true },
  { id: "gap", title: "Gap", width: 8, right: true, optional: true },
  { id: "volume", title: "Volume", width: 7, right: true, optional: true },
  { id: "close", title: "Close", width: 10, right: true, optional: true },
  { id: "why", title: "Why", optional: true },
];

/** scanFacts is scanRowLines in Go: one stock's scan figures, labelled.
 * lists names the lists it is on. */
function scanFacts(session: string, lists: string, r: marketscan.Row): [string, string][] {
  const facts: [string, string][] = [
    ["Session", session],
    ["Lists", lists],
    ["Close", r.close],
    ["Previous close", r.previous_close],
    ["Open", r.open],
    ["Move", percent(r.move_percent)],
    ["Opening gap", percent(r.gap_percent)],
    ["Volume", compact(r.volume)],
  ];
  if (r.average_volume != null) facts.push(["Usual volume", compact(r.average_volume)]);
  if (r.year_high) facts.push(["52-week high", r.year_high], ["52-week low", r.year_low ?? ""]);
  const actions = r.share_actions ?? [];
  if (actions.length > 0) facts.push(["Split or similar", actions.join(", ") + "; figures across it are left out"]);
  const paid = r.distributions ?? [];
  if (paid.length > 0) {
    let text = paid
      .slice(-4)
      .map((d) => `${d.ex_date} $${d.amount}`)
      .join(", ");
    if (paid.length > 4) text = `${paid.length} in the year, the last ${text}`;
    facts.push(["Distributions", text + "; added back to the move and gap of the session they went ex on, and taken off earlier prices for the 52-week figures"]);
  }
  return facts;
}

/** scanPane lists the latest scan, one row per stock, picks first, naming
 * every list the stock is on. scan is null when the service has none yet (a 404). A row opens its stock's
 * page; the scan's own figures are its details. */
export function scanPane(scan: marketscan.Scan | null, now: Date): Pane {
  const pane: Pane = { columns: scanColumns, rows: [], empty: noScan };
  if (!scan) return pane;
  const c = scan.counts;
  pane.headLines = [
    [
      {
        text: `Session ${scan.session_date}, scanned ${shortTime(new Date(scan.observed_at), now)}: ${c.listed} listed stocks, ${c.priced} traded, ${c.liquid} passed the liquidity screen, ${c.ranked} ranked. ${plural(c.share_actions, "stock")} left out of a figure for a split or similar; ${plural(c.distributions, "stock")} had a distribution added back to the move.`,
        tone: "dim",
      },
    ],
  ];
  const lists: [string, marketscan.Row[] | null][] = [
    ["pick", scan.picks],
    ["mover", scan.movers],
    ["volume", scan.volume],
    ["gap", scan.gaps],
    ["52w high", scan.new_highs],
    ["52w low", scan.new_lows],
  ];
  // A stock that leads several lists is one row: the lists hold the same
  // figures for it.
  const stocks = new Map<string, { row: marketscan.Row; lists: string[] }>();
  for (const [name, rows] of lists) {
    for (const r of rows ?? []) {
      const seen = stocks.get(r.asset_id);
      if (seen) seen.lists.push(name);
      else stocks.set(r.asset_id, { row: r, lists: [name] });
    }
  }
  for (const { row: r, lists: on } of stocks.values()) {
    const names = on.join(", ");
    const ratio = r.volume_ratio;
    const close = decimal(r.close);
    const closing = known(close) ? close : 0; // Go ignores a close it cannot read
    pane.rows.push({
      key: r.asset_id,
      cells: [
        { text: plainText(r.symbol) },
        { text: plainText(names), tone: "dim" },
        moveCell(r.move_percent),
        moveCell(r.gap_percent),
        ratio == null ? { text: "—" } : { text: `${fixed(ratio, 1)}×`, num: ratio },
        numCell(price(closing), closing),
        { text: plainText(r.reason) },
      ],
      link: stockLink(r.symbol),
      detail: {
        title: `${r.symbol} in the market scan`,
        stock: r.symbol,
        question: `${r.reason} What explains that?`, // marketscan.Row.Question
        parts: [{ lines: [{ kind: "text", text: plainText(r.reason) }] }, { facts: scanFacts(scan.session_date, names, r) }],
      },
    });
  }
  return pane;
}

const closesColumns: Column[] = [
  { id: "stock", title: "Stock", width: 7 },
  { id: "close", title: "Close", width: 10, right: true },
  { id: "move", title: "Move", width: 8, right: true },
  { id: "volume", title: "Volume", width: 8, right: true, optional: true },
  { id: "session", title: "Session", width: 10, optional: true },
];

/** closesNote is the line above All stocks. The terminal app's last sentence
 * names its keys; the web app's names its own. */
export const closesKeys = "Press / to find a stock and Enter to open its page.";

/** allStocksPane lists every stock with a stored close, in the service's
 * order. A stock from an older session than the newest is dimmed. */
export function allStocksPane(v: service.MarketCloses): Pane {
  const stocks = v.stocks ?? [];
  const pane: Pane = { columns: closesColumns, rows: new Array<Row>(stocks.length), empty: "No stored daily prices yet. The market scan stores them after each session's close." };
  if (stocks.length > 0) {
    pane.headLines = [
      [
        {
          text: `${plural(stocks.length, "stock")} with stored daily prices, to the session of ${v.session}. Closes are as traded, not adjusted for splits, so a split shows as a move. ${closesKeys}`,
          tone: "dim",
        },
      ],
    ];
  }
  stocks.forEach((c, i) => {
    const closing = decimal(c.close);
    pane.rows[i] = {
      key: c.asset_id,
      cells: [
        { text: plainText(c.symbol) },
        numCell(price(closing), closing),
        moveCell(percentMove(decimal(c.previous_close), closing)),
        numCell(compact(c.volume), c.volume),
        { text: plainText(c.date), ...(c.date !== v.session ? { tone: "dim" as const } : {}) },
      ],
      link: stockLink(c.symbol),
      detail: { title: c.symbol, parts: [], stock: c.symbol },
    };
  });
  return pane;
}
