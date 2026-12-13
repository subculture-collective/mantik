import { describe, expect, it } from "vitest";
import type { account } from "@/api/types.gen";
import type { Pane } from "@/table/pane";
import { bookPage, depositsPane, fillsPane, holdingsPane, ordersPane, type AccountRead } from "./portfolio";
import expected from "./testdata/portfolio.json";
import input from "./testdata/portfolio-input.json";

const views = input.views as unknown as Record<string, account.OwnerBookView>;
const accountOf = (v: unknown) => v as AccountRead;
const at = new Date("2026-12-12T15:30:00.123456789Z");

// The pane as Go's fixture writes it: columns without ids, the facts above the
// table, and each row's key and cells. A time column's text is left out,
// because each side writes times in its own zone, and so is the market state.
function shape(pane: Pane, timeColumn: number, blank?: string) {
  return {
    columns: pane.columns.map((c) => ({ title: c.title, ...(c.width ? { width: c.width } : {}), ...(c.right ? { right: true } : {}), ...(c.optional ? { optional: true } : {}) })),
    ...(pane.head ? { head: pane.head.map((f) => [f.label, f.label === blank ? "" : f.text, f.tone ?? "none"]) } : {}),
    empty: pane.empty,
    rows: pane.rows.map((r) => ({
      key: r.key,
      cells: r.cells.map((c, i) => ({ text: i === timeColumn ? "" : c.text, tone: c.tone ?? "none", ...(c.num === undefined ? {} : { num: c.num }) })),
    })),
  };
}

describe("Portfolio panes give the terminal app's columns, rows and tones", () => {
  it("Holdings, with the account's facts above the table", () => {
    expect(shape(holdingsPane(accountOf(input.account), at), -1, "Market")).toEqual(expected.holdings);
    expect(shape(holdingsPane(accountOf(input.accountClosed), at), -1, "Market")).toEqual(expected.holdingsClosed);
  });

  it("Holdings and Orders without a paper account say so", () => {
    expect(shape(holdingsPane(accountOf(input.accountOff), at), -1)).toEqual(expected.holdingsOff);
    expect(shape(ordersPane(accountOf(input.accountOff), at), 0)).toEqual(expected.ordersOff);
    expect(ordersPane({ configured: false }, at).empty).toBe("The service was started without an Alpaca paper account.");
  });

  it("Orders, newest first as the service sends them", () => {
    expect(shape(ordersPane(accountOf(input.account), at), 0)).toEqual(expected.orders);
  });

  it("Fills, newest first, and a book that has traded nothing", () => {
    expect(shape(fillsPane(views.ready, at), 0)).toEqual(expected.fills);
    expect(shape(fillsPane(views.paused, at), 0)).toEqual(expected.fillsNone);
  });

  it("Deposits, newest first, and a book with none", () => {
    expect(shape(depositsPane(views.ready, at), 0)).toEqual(expected.deposits);
    expect(shape(depositsPane(views.paused, at), 0)).toEqual(expected.depositsNone);
  });
});

describe("Paper book page", () => {
  // "As of" is written in each side's own zone.
  const page = (name: string) => {
    const p = bookPage(views[name], at);
    p.facts[7][1] = "";
    return p;
  };

  it("gives the terminal app's state, facts and blocks for each state a book can be in", () => {
    for (const name of ["ready", "paused", "halted", "reduceOnly"] as const) {
      const p = page(name);
      expect({ id: p.id, state: p.state, tone: p.tone, facts: p.facts, sections: p.sections }, name).toEqual(expected.book[name]);
    }
  });

  it("lists the strategies with their state and the version of the book", () => {
    const p = page("ready");
    const strategies = p.sections.find((s) => s.heading === "Strategies");
    expect(strategies?.groups?.map((g) => g.find(([k]) => k === "Status")?.[1])).toEqual(["active", "paused", "retired"]);
    expect(p.facts.find(([k]) => k === "Changes recorded")?.[1]).toBe("1.2K");
  });

  it("says when no strategy runs yet", () => {
    const strategies = page("paused").sections.find((s) => s.heading === "Strategies");
    expect(strategies?.note).toBe("No strategy runs in this book yet. The first collector run adds it.");
    expect(strategies?.groups).toBeUndefined();
  });
});

describe("rows open to a stock", () => {
  it("links the holdings and orders whose symbol is a stock, and no other", () => {
    const holdings = holdingsPane(accountOf(input.account), at);
    expect(holdings.rows.map((r) => [r.key, r.detail?.stock])).toEqual([
      ["SPY", "SPY"],
      ["AAPL", "AAPL"],
      ["BTC/USD", undefined],
      ["ODD", "ODD"],
    ]);
    const orders = ordersPane(accountOf(input.account), at);
    expect(orders.rows.map((r) => r.detail?.stock)).toEqual(["SPY", undefined, "AAPL", "QQQ"]); // the second order has several stocks
    expect(orders.rows[0].detail).toEqual({ title: "Order", parts: [{ value: input.account.status.orders[0] }], stock: "SPY" });
  });

  it("opens a holding to the position itself", () => {
    const holdings = holdingsPane(accountOf(input.account), at);
    expect(holdings.rows[0].detail?.parts).toEqual([{ value: input.account.status.positions[0] }]);
  });
});
