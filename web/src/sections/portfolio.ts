// The Portfolio tab, copied from holdingsPane, ordersPane, bookPage, fillsPane
// and depositsPane in internal/cli/tui_sections.go. TestWebPortfolioFixture
// writes Go's panes and page for testdata/portfolio-input.json to
// testdata/portfolio.json, and portfolio.test.ts expects the same here.
import type { account, alpaca } from "@/api/types.gen";
import { compact, decimal, known, moveTone, percent, percentMove, plainText, plural, shareText, signedDollars, trimDecimal, usd, wordTone } from "@/lib/money";
import { phaseAt, type Phase } from "@/lib/market";
import { longDate, longTime, shortTime, unixSeconds } from "@/lib/time";
import type { Cell, Fact, Pane, Row, Tone } from "@/table/pane";

/** AccountRead is what the terminal app's brokerAccount holds: whether the
 * service has a paper account and, if so, its status. A failure to read the
 * account is an error, not a value. */
export interface AccountRead {
  configured: boolean;
  status?: alpaca.PaperAccountStatus;
}

/** stockSymbol is hostinfo.StockSymbol: a symbol the stock page can open. */
const stockSymbol = /^[A-Z][A-Z0-9.]{0,15}$/;

export const noAccount = "The service was started without an Alpaca paper account.";

const two = (n: number) => String(n).padStart(2, "0");

/** localClock writes a time as the terminal app's "Mon 15:04", in the
 * browser's zone. */
function localClock(iso: string): string {
  const t = new Date(iso);
  return `${["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"][t.getDay()]} ${two(t.getHours())}:${two(t.getMinutes())}`;
}

/** marketState says in words what the market is doing. The market is open
 * when Alpaca says so; Alpaca knows the days that close early. */
function marketState(s: alpaca.PaperAccountStatus, now: Date): string {
  let phase: Phase = "regular hours";
  if (!s.market_open) {
    phase = phaseAt(now);
    if (phase === "regular hours") phase = "after hours";
  }
  switch (phase) {
    case "regular hours":
      return "open until " + localClock(s.next_close);
    case "closed":
      return "closed, opens " + localClock(s.next_open);
    case "overnight":
      return "overnight trading, opens " + localClock(s.next_open);
    default:
      return `${phase}, opens ${localClock(s.next_open)}`;
  }
}

/** accountFacts is accountFactList in Go: the account's labelled facts, the
 * second coloured by the day's move. */
export function accountFacts(s: alpaca.PaperAccountStatus, now: Date): Fact[] {
  const positions = s.positions ?? [];
  const before = decimal(s.last_equity);
  const nowEquity = decimal(s.equity);
  const move = percentMove(before, nowEquity);
  const today = known(move) ? `${signedDollars(nowEquity - before)} (${percent(move)})` : "—";
  const status = s.status.toLowerCase() + (s.blocked ? ", trading blocked" : "");
  return [
    { label: "Equity", text: usd(s.equity) },
    { label: "Last move", text: today, tone: moveTone(move) },
    { label: "Cash", text: usd(s.cash) },
    { label: "Buying power", text: usd(s.buying_power) },
    { label: "Holdings", text: compact(positions.length) },
    { label: "Market", text: marketState(s, now) },
    { label: "Status", text: status },
  ];
}

const numCell = (text: string, v: number): Cell => (known(v) ? { text, num: v } : { text });

function timeCell(iso: string, now: Date): Cell {
  return { text: shortTime(new Date(iso), now), tone: "dim", num: unixSeconds(iso) };
}

/** holdingsPane lists the account's positions, as holdingsPane in Go does. A
 * row opens to the position, with a link to the stock's page. */
export function holdingsPane(a: AccountRead, now: Date): Pane {
  const columns = [
    { id: "stock", title: "Stock", width: 8 },
    { id: "shares", title: "Shares", width: 12, right: true },
    { id: "price", title: "Price", width: 11, right: true },
    { id: "worth", title: "Worth", width: 13, right: true },
    { id: "gain", title: "Gain or loss", width: 13, right: true },
    { id: "share", title: "Share", width: 7, right: true, optional: true },
  ];
  if (!a.configured || !a.status) return { columns, rows: [], empty: noAccount };
  const s = a.status;
  const equity = decimal(s.equity);
  const rows: Row[] = (s.positions ?? []).map((p) => {
    const worth = decimal(p.market_value);
    const gain = decimal(p.unrealized_pl);
    const gainCell = { ...numCell(signedDollars(gain), gain), tone: moveTone(gain) };
    return {
      key: p.symbol,
      cells: [
        { text: plainText(p.symbol) },
        numCell(trimDecimal(p.qty), decimal(p.qty)),
        numCell(usd(p.current_price), decimal(p.current_price)),
        numCell(usd(p.market_value), worth),
        gainCell,
        numCell(shareText(worth / equity), worth / equity),
      ],
      detail: { title: p.symbol, parts: [{ value: p }], stock: stockSymbol.test(p.symbol) ? p.symbol : undefined },
    };
  });
  return { columns, head: accountFacts(s, now), rows, empty: "The account holds nothing." };
}

/** unixNano is Go's Time.UnixNano for an RFC 3339 time, as text. */
function unixNano(iso: string): string {
  const m = /^(.*?)(?:\.(\d+))?(Z|[+-]\d\d:\d\d)$/.exec(iso);
  if (!m) return "0";
  const seconds = Math.floor(Date.parse(m[1] + m[3]) / 1000);
  return (BigInt(seconds) * 1_000_000_000n + BigInt((m[2] ?? "").padEnd(9, "0").slice(0, 9))).toString();
}

/** ordersPane lists the account's recent orders, as ordersPane in Go does. */
export function ordersPane(a: AccountRead, now: Date): Pane {
  const columns = [
    { id: "sent", title: "Sent", width: 13 },
    { id: "order", title: "Order", width: 6 },
    { id: "stock", title: "Stock", width: 8 },
    { id: "shares", title: "Shares", width: 11, right: true },
    { id: "filled", title: "Filled", width: 11, right: true },
    { id: "at", title: "At", width: 11, right: true },
    { id: "status", title: "Status" },
  ];
  const empty = a.configured ? "The account has no recent orders." : noAccount;
  const rows: Row[] = (a.status?.orders ?? []).map((o, i) => ({
    key: `${unixNano(o.submitted_at)} ${i}`,
    cells: [
      timeCell(o.submitted_at, now),
      { text: plainText(o.side) },
      { text: plainText(o.symbol === "" ? "several" : o.symbol) },
      numCell(trimDecimal(o.qty), decimal(o.qty)),
      numCell(trimDecimal(o.filled_qty), decimal(o.filled_qty)),
      numCell(usd(o.filled_avg_price), decimal(o.filled_avg_price)),
      { text: plainText(o.status.replaceAll("_", " ")), tone: wordTone(o.status) },
    ],
    detail: { title: "Order", parts: [{ value: o }], stock: stockSymbol.test(o.symbol) ? o.symbol : undefined },
  }));
  return { columns, rows, empty };
}

/** BookPage is the Paper book page as data: bookPageData in Go. */
export interface BookPage {
  id: string;
  state: string;
  tone: Tone;
  facts: [string, string][];
  sections: BookSection[];
}

export interface BookSection {
  heading: string;
  /** groups are aligned facts, one block each. */
  groups?: [string, string][][];
  /** note stands in for the groups when there is nothing to list. */
  note?: string;
  /** spaced puts a blank line after each group. */
  spaced?: boolean;
}

/** bookState says whether a paper book can trade (overview.BookState). */
export function bookState(v: account.OwnerBookView): [string, Tone] {
  switch (true) {
    case v.Halted:
      return ["halted", "bad"];
    case v.Risk.Kill:
      return ["stopped by its kill switch", "bad"];
    case v.Risk.Paused:
      return [`paused (${plainText(v.Risk.PauseReason).replaceAll("_", " ")})`, "warn"];
    case v.Risk.ReduceOnly:
      return ["only allowed to reduce its holdings", "warn"];
  }
  return ["ready", "good"];
}

const yesNo = (b: boolean) => (b ? "yes" : "no");

/** bookPage lays out the paper book as bookPage in Go does. */
export function bookPage(v: account.OwnerBookView, now: Date): BookPage {
  const [state, tone] = bookState(v);
  const equity = v.EquityUnavailable !== "" ? `unknown (${plainText(v.EquityUnavailable).replaceAll("_", " ")})` : usd(v.Equity);
  const page: BookPage = {
    id: v.Config.ID,
    state,
    tone,
    facts: [
      ["Equity", `${equity} (from Mantik's own records)`],
      ["Cash", usd(v.Cash)],
      ["Settled cash", usd(v.SettledCash)],
      ["Opened with", `${usd(v.Config.OpeningCash)} on ${longDate(new Date(v.Config.OpenedAt))}`],
      ["Deposits", `${usd(v.Config.DepositAmount)} every ${plural(v.Config.EveryWeeks, "week")}`],
      ["Account type", String(v.Config.Type)],
      ["Changes recorded", compact(v.Version)],
      ["As of", longTime(new Date(v.AsOf))],
    ],
    sections: [],
  };
  const x = v.Execution;
  if (x) {
    page.sections.push({
      heading: "Trading so far",
      groups: [[["Bought", usd(x.GrossBuys)], ["Sold", usd(x.GrossSells)], ["Fees", usd(x.Fees)], ["Fills", compact((x.Fills ?? []).length)]]],
    });
  }
  const positions = v.Positions ?? {};
  let holdings: [string, string][] = Object.keys(positions)
    .sort()
    .map((s) => [s, `${trimDecimal(positions[s])} shares`]);
  if (holdings.length === 0) holdings = [["Nothing", ""]];
  page.sections.push({ heading: "Holdings", groups: [holdings] });
  const strategies: BookSection = { heading: "Strategies", spaced: true };
  const sleeves = v.Sleeves ?? [];
  if (sleeves.length === 0) strategies.note = "No strategy runs in this book yet. The first collector run adds it.";
  else strategies.groups = [];
  for (const s of sleeves) {
    const facts: [string, string][] = [
      ["Strategy", plainText(s.Sleeve.StrategyID)],
      ["Stage", plainText(s.Sleeve.Stage)],
      ["Status", s.Retired ? "retired" : s.Paused ? "paused" : "active"],
      ["Gate", plainText(s.Sleeve.GateID)],
    ];
    if (s.LastAllocation) facts.push(["Last budget", `${usd(s.LastAllocation.Budget)} ${plainText(s.LastAllocation.Status)} ${plainText(s.LastAllocation.Reason.replaceAll("_", " "))}`]);
    if (s.LastReview) facts.push(["Last review", `${plainText(s.LastReview.Action)} on ${shortTime(new Date(s.LastReview.Input.At), now)}`]);
    strategies.groups!.push(facts);
  }
  page.sections.push(strategies, {
    heading: "Safety brakes",
    groups: [[["Halted", yesNo(v.Halted)], ["Paused", yesNo(v.Risk.Paused)], ["Kill switch", yesNo(v.Risk.Kill)], ["Reduce only", yesNo(v.Risk.ReduceOnly)], ["Highest value", usd(v.Risk.HighNAV)]]],
  });
  return page;
}

/** fillsPane lists the book's fills, newest first, as fillsPane in Go does. */
export function fillsPane(v: account.OwnerBookView, now: Date): Pane {
  const columns = [
    { id: "when", title: "When", width: 13 },
    { id: "order", title: "Order", width: 6 },
    { id: "stock", title: "Stock", width: 8 },
    { id: "shares", title: "Shares", width: 13, right: true },
    { id: "price", title: "Price", width: 11, right: true },
    { id: "total", title: "Total", width: 12, right: true },
    { id: "fee", title: "Fee", width: 8, right: true, optional: true },
    { id: "strategy", title: "Strategy", optional: true },
  ];
  const rows: Row[] = [...(v.Execution?.Fills ?? [])].reverse().map((x) => {
    const f = x.Fill;
    return {
      key: f.ID,
      cells: [
        timeCell(f.At, now),
        { text: plainText(f.Side) },
        { text: plainText(f.Symbol) },
        numCell(trimDecimal(f.Quantity), decimal(f.Quantity)),
        numCell(usd(f.Price), decimal(f.Price)),
        numCell(usd(x.Gross), decimal(x.Gross)),
        numCell(usd(f.Fee), decimal(f.Fee)),
        { text: plainText(x.StrategyID) },
      ],
      detail: { title: `Fill ${f.ID}`, parts: [{ value: x }] },
    };
  });
  return { columns, rows, empty: "The paper book has traded nothing yet." };
}

/** depositsPane lists the book's deposits, newest first, as depositsPane in Go does. */
export function depositsPane(v: account.OwnerBookView, now: Date): Pane {
  const columns = [
    { id: "received", title: "Received", width: 13 },
    { id: "amount", title: "Amount", width: 12, right: true },
    { id: "deposit", title: "Deposit", width: 22 },
    { id: "from", title: "Where it came from" },
  ];
  const rows: Row[] = [...(v.Deposits ?? [])].reverse().map((d) => ({
    key: d.ID,
    cells: [timeCell(d.EffectiveAt, now), numCell(usd(d.Amount), decimal(d.Amount)), { text: plainText(d.ID) }, { text: plainText(d.OwnerAction ? d.OwnerAction.Source : "the book's own schedule") }],
    detail: { title: `Deposit ${d.ID}`, parts: [{ value: d }] },
  }));
  return { columns, rows, empty: "The paper book has received no deposits." };
}
