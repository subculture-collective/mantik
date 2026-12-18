import { describe, expect, it } from "vitest";
import type { domain } from "@/api/types.gen";
import { capabilityName, healthPane } from "./health";
import expected from "./testdata/health.json";
import operations from "./testdata/operations.json";

const ops: domain.OperationsSnapshot = operations;

// The rows as Go's fixture writes them: times are left out, because each
// side writes them in its own zone.
function rows(regularHours: boolean) {
  return healthPane(ops, regularHours, new Date()).rows.map((r) => ({
    key: r.key,
    cells: r.cells.map((c, i) => ({ text: i === 3 ? "" : c.text, tone: c.tone ?? "none", ...(c.num === undefined ? {} : { num: c.num }) })),
  }));
}

describe("healthPane", () => {
  it("gives the terminal app's rows, order and tones in regular hours", () => {
    expect(rows(true)).toEqual(expected.regular);
  });

  it("greys a degraded paper book worker outside regular hours, as the terminal app does", () => {
    expect(rows(false)).toEqual(expected.closed);
    const closed = rows(false).find((r) => r.key === "book:evidence25-book-2/protective_monitoring");
    expect(closed?.cells[1]).toEqual({ text: "market closed", tone: "dim" });
  });

  it("has the terminal app's columns, with Why the one a phone hides", () => {
    const pane = healthPane(ops, true, new Date());
    expect(pane.columns.map((c) => c.title)).toEqual(["Part", "State", "Why", "Last worked"]);
    expect(pane.columns.filter((c) => c.optional).map((c) => c.id)).toEqual(["why"]);
  });

  it("opens a row to its readiness and, when it has one, its worker", () => {
    const pane = healthPane(ops, true, new Date());
    const bars = pane.rows.find((r) => r.key === "daily_bars");
    expect(bars?.detail).toEqual({ title: "Daily stock prices", parts: [{ value: ops.readiness.capabilities?.daily_bars }, { heading: "Worker", value: ops.workers?.daily_bars }] });
    const sec = pane.rows.find((r) => r.key === "sec_copy_intake");
    expect(sec?.detail?.parts).toHaveLength(1);
    const book = pane.rows.find((r) => r.key === "book:trial-book/protective_monitoring");
    expect(book?.detail?.title).toBe("Protective monitoring, trial-book");
  });

  it("writes today's times as a clock", () => {
    const now = new Date(ops.readiness.at);
    const pane = healthPane(ops, true, now);
    const monitoring = pane.rows.find((r) => r.key === "protective_monitoring");
    expect(monitoring?.cells[3].text).toMatch(/^\d\d:\d\d:\d\d$/);
    const stopped = pane.rows.find((r) => r.key === "social_bluesky_intake");
    expect(stopped?.cells[3].text).toBe("—"); // never worked
  });

  it("names parts as the terminal app does", () => {
    expect(capabilityName("market_scan")).toBe("Market scan");
    expect(capabilityName("protective_monitoring")).toBe("Protective monitoring");
  });

  it("reads a snapshot without capabilities, workers or books", () => {
    const empty: domain.OperationsSnapshot = { ...ops, readiness: { ...ops.readiness, capabilities: null }, workers: null, book_workers: null };
    expect(healthPane(empty, true, new Date()).rows).toEqual([]);
  });
});

it("keeps unresolved session failures visible and separates uncovered positions", () => {
  const b = ops.book_workers!.find((r) => r.readiness.status === "degraded")!;
  const at = "2026-12-18T20:59:00Z";
  const session = { date: "2026-12-18", successful: 350, failed: 3, missed: 1, last_failure_at: at, last_review_at: at };
  const worker = { ...b.worker, session, covered_symbols: ["AAPL", "CRM"], uncovered_symbols: ["REGN"] };
  const row = healthPane({ ...ops, book_workers: [{ ...b, worker, degraded_since: at }] }, false, new Date("2026-12-18T21:12:00Z")).rows.find((r) => r.key.startsWith("book:"));
  expect(row?.cells[1]).toEqual({ text: "review failed", tone: "bad" });
  expect(row?.cells[2].text).toContain("REGN");
  expect(row?.detail?.parts[0]).toMatchObject({
    facts: expect.arrayContaining([["Session 2026-12-18", "350 successful, 3 failed, 1 missed"], ["Covered", "AAPL, CRM"], ["Uncovered", "REGN"]]),
  });
});
