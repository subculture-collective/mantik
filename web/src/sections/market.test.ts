import { describe, expect, it } from "vitest";
import type { marketscan, service } from "@/api/types.gen";
import { stockLink } from "@/lib/stock";
import type { Pane } from "@/table/pane";
import { allStocksPane, closesKeys, noScan, scanPane } from "./market";
import closes from "./testdata/market-closes.json";
import scan from "./testdata/market-scan.json";
import expected from "./testdata/market.json";

const all: service.MarketCloses = closes;
const latest: marketscan.Scan = scan as marketscan.Scan;
// The scan is dated a year before the test's clock, so its time is a date.
const now = new Date("2026-12-13T10:00:00");

const rows = (p: Pane) => p.rows.map((x) => ({ key: x.key, cells: x.cells.map((c) => ({ text: c.text, tone: c.tone ?? "none", ...(c.num === undefined ? {} : { num: c.num }) })) }));
const head = (p: Pane) => (p.headLines ?? []).map((l) => l.map((x) => x.text).join(""));
// The terminal app's last sentence names its keys.
const goKeys = "Press / to find a stock and enter for its live price.";
const webHead = (lines: string[]) => lines.map((l) => l.replace(goKeys, closesKeys));

describe("scanPane", () => {
  it("gives the terminal app's rows, lists and head line", () => {
    const pane = scanPane(latest, now);
    expect(head(pane)).toEqual(expected.scan.headLines);
    expect(rows(pane)).toEqual(expected.scan.rows);
  });

  it("lists picks first, then each list in the terminal app's order", () => {
    expect(scanPane(latest, now).rows.map((r) => r.key)).toEqual(["a-1", "a-2", "a-3", "a-4", "a-5"]);
  });

  it("gives a stock on several lists one row that names them all", () => {
    const pane = scanPane(latest, now);
    expect(pane.rows.map((r) => [r.cells[0].text, r.cells[1].text])).toEqual([
      ["ACHR", "pick, 52w high"],
      ["QQQ", "pick"],
      ["BRK.B", "mover"],
      ["FUND", "volume"],
      ["TWO", "volume"],
    ]);
  });

  it("says there is no scan yet, with the terminal app's columns", () => {
    const pane = scanPane(null, now);
    expect(rows(pane)).toEqual(expected["no-scan"].rows);
    expect(head(pane)).toEqual(expected["no-scan"].headLines);
    expect(pane.empty).toBe(noScan);
    expect(pane.columns.map((c) => c.title)).toEqual(["Stock", "Lists", "Move", "Gap", "Volume", "Close", "Why"]);
  });

  it("reads a scan whose lists are null", () => {
    expect(scanPane({ ...latest, picks: null, movers: null, volume: null, gaps: null, new_highs: null, new_lows: null }, now).rows).toEqual([]);
  });

  it("opens each row to its stock, and keeps the scan's figures as its details", () => {
    const pane = scanPane(latest, now);
    expect(pane.rows.map((r) => r.link)).toEqual(pane.rows.map((r) => stockLink(r.detail?.stock ?? "")));
    expect(pane.rows.map((r) => r.detail?.stock)).toEqual(["ACHR", "QQQ", "BRK.B", "FUND", "TWO"]);
    const facts = (i: number) => Object.fromEntries(pane.rows[i].detail?.parts.flatMap((p) => ("facts" in p ? p.facts : [])) ?? []);
    expect(pane.rows[0].detail?.title).toBe("ACHR in the market scan");
    expect(facts(0)).toMatchObject({ Session: "2026-12-11", Lists: "pick, 52w high", Close: "8.9100", Move: "+18.80%", Volume: "41.2M", "Usual volume": "1.2M", "52-week high": "9.5", "52-week low": "2.1" });
    expect(facts(1)["52-week high"]).toBeUndefined();
    expect(facts(2)["Split or similar"]).toBe("2026-11-02; figures across it are left out");
  });

  it("shows the last four distributions, and how many there were", () => {
    const pane = scanPane(latest, now);
    const text = (i: number) => pane.rows[i].detail?.parts.flatMap((p) => ("facts" in p ? p.facts : [])).find(([l]) => l === "Distributions")?.[1];
    expect(text(3)).toBe(
      "5 in the year, the last 2026-06-01 $0.51, 2026-09-01 $0.52, 2026-11-01 $0.53, 2026-12-11 $0.54; added back to the move and gap of the session they went ex on, and taken off earlier prices for the 52-week figures",
    );
    expect(text(4)).toMatch(/^2026-12-11 \$0\.1, 2026-12-04 \$0\.1; added back/);
  });
});

describe("allStocksPane", () => {
  it("gives the terminal app's rows, with the web app's key hint", () => {
    const pane = allStocksPane(all);
    expect(head(pane)).toEqual(webHead(expected.closes.headLines));
    expect(rows(pane)).toEqual(expected.closes.rows);
    expect(head(allStocksPane({ ...all, stocks: all.stocks?.slice(0, 1) ?? null }))).toEqual(webHead(expected["one-close"].headLines));
  });

  it("says closes are as traded, not adjusted for splits", () => {
    expect(head(allStocksPane(all))[0]).toContain("Closes are as traded, not adjusted for splits, so a split shows as a move.");
  });

  it("dims a row from an older session", () => {
    const sessions = allStocksPane(all).rows.map((r) => r.cells[4].tone ?? "none");
    expect(sessions).toEqual(["none", "dim", "none", "none", "none", "none"]);
  });

  it("has the terminal app's columns and says when nothing is stored", () => {
    const pane = allStocksPane({ session: "", stocks: null });
    expect(pane.columns.map((c) => c.title)).toEqual(["Stock", "Close", "Move", "Volume", "Session"]);
    expect(pane.rows).toEqual([]);
    expect(head(pane)).toEqual(expected["no-closes"].headLines);
    expect(pane.empty).toBe("No stored daily prices yet. The market scan stores them after each session's close.");
  });

  it("opens each row to its stock and names it for the stock actions", () => {
    const pane = allStocksPane(all);
    expect(pane.rows.map((r) => r.detail?.stock)).toEqual(["SPY", "OLD", "NEW", "FLAT", "BIG", "BAD"]);
    expect(pane.rows.map((r) => r.link)).toEqual(["SPY", "OLD", "NEW", "FLAT", "BIG", "BAD"].map(stockLink));
  });
});
