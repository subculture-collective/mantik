import { describe, expect, it } from "vitest";
import type { forward, storage } from "@/api/types.gen";
import { until } from "@/lib/format";
import { compact, plainText, plural, wordTone } from "@/lib/money";
import type { Pane } from "@/table/pane";
import { decisionsPane } from "./decisions";
import { gatesPane } from "./gates";
import { type IdeasAnswer, ideasPane } from "./ideas";
import expected from "./testdata/trading.json";
import input from "./testdata/trading-input.json";
import { jsonPath } from "./trading-words";
import { eligibilityFacts, entryEnd, windowsPane, windowState } from "./windows";

const now = new Date(input.now);
const records = input.records as unknown as storage.TradingRecords;
const ideas = input.ideas as unknown as IdeasAnswer;

// A pane as Go's fixture writes it: the text of times is left out, because
// each side writes it in its own zone.
function written(pane: Pane, timeColumns: number[] = []) {
  return {
    columns: pane.columns.map((c) => ({ title: c.title, width: c.width ?? 0, right: c.right ?? false, optional: c.optional ?? false })),
    empty: pane.empty,
    rows: pane.rows.map((r) => ({
      key: r.key,
      cells: r.cells.map((c, i) => ({ text: timeColumns.includes(i) ? "" : c.text, tone: c.tone ?? "none", ...(c.num === undefined ? {} : { num: c.num }) })),
    })),
  };
}

describe("windowsPane", () => {
  it("gives the terminal app's columns, rows, states and tones", () => {
    expect(written(windowsPane(records, now), [2, 4])).toEqual(expected.windows);
  });

  it("says where each window is in its life", () => {
    const all = records.windows ?? [];
    const state = (id: string) => windowState(all.find((w) => w.declaration.id === id) as (typeof all)[number], all, now);
    expect(state("window-open")).toEqual(["open", "good"]);
    expect(state("window-closing")).toEqual(["closing its holdings", "warn"]);
    expect(state("window-opens-soon")).toEqual(["opens in 41 minutes", "warn"]);
    expect(state("rehearsal-window-3")).toEqual(["opens in 30 hours", "warn"]);
    expect(state("window-finished")).toEqual(["finished", "dim"]);
    expect(state("window-replaced")).toEqual(["replaced", "dim"]);
  });

  it("closes entry at the eligibility limit, or earlier at the exit lead of a window that holds to its end", () => {
    const d = (records.windows ?? [])[0].declaration;
    const iso = (ms: number) => new Date(ms).toISOString();
    expect(iso(entryEnd(d))).toBe(iso(Date.parse(d.window_start) + 60 * 86400_000));
    const long = { ...d, eligibility_ttl_seconds: 400 * 86400 };
    expect(iso(entryEnd(long))).toBe(iso(Date.parse(d.window_end) - 3600_000));
    expect(iso(entryEnd({ ...long, hold_to_window_end: false }))).toBe(iso(Date.parse(d.window_end)));
  });

  it("opens a row to its dates, book, state, plan and full record", () => {
    const pane = windowsPane(records, now);
    const open = pane.rows.find((r) => r.key === "window-open");
    expect(open?.detail?.title).toBe("window-open");
    expect(open?.detail?.parts).toEqual([]);
    const facts = open?.detail?.after?.[0].value as Record<string, string>;
    expect(Object.keys(facts)).toEqual(["State", "Kind", "Strategy", "Paper book", "Compared with", "Opens", "Buys until", "Ends", "All sold by", "Holds each for", "Needs", "Must beat by", "Largest fall"]);
    expect(facts).toMatchObject({ State: "open", Kind: "qualifying", Strategy: "tom-spy v2", "Paper book": "book-1", "Compared with": "buy-and-hold-spy", "Holds each for": "at most 5 days", Needs: "30 sessions and 1.5K decisions", "Must beat by": "0.01", "Largest fall": "0.2" });
    expect(facts.Opens).toMatch(/^\d{1,2} [A-Z][a-z]{2} \d{4} \d\d:\d\d$/);
    expect(open?.detail?.after?.map((p) => p.heading)).toEqual([undefined, "Assessment plan", "Full record"]);
    const rehearsal = pane.rows.find((r) => r.key === "rehearsal-window-3")?.detail?.after?.[0].value as Record<string, string>;
    expect(rehearsal["Holds each for"]).toBe("as long as its rule says, until the window ends");
    expect(pane.rows.find((r) => r.key === "window-finished")?.detail?.after?.map((p) => p.heading)).toEqual([undefined, "Full record"]);
  });

  it("first asks the service whether an opened window may buy now, as the terminal app does", () => {
    const open = windowsPane(records, now).rows.find((r) => r.key === "window-open")?.detail;
    expect(open?.read?.path).toBe("/v1/forward-declarations/window-open/eligibility");
    const v = expected.eligibility[0].eligibility as forward.Eligibility;
    expect(open?.read?.toParts(v)).toEqual([{ facts: [["May buy now", "yes"], ["Results are open", "yes"], ["Must sell now", "no"]] }]);
  });

  it("words each eligibility as Go does", () => {
    for (const c of expected.eligibility) {
      expect(eligibilityFacts(c.eligibility as forward.Eligibility), c.eligibility.declaration_id).toEqual(c.facts);
    }
    expect(expected.eligibility).toHaveLength(6);
  });

  it("reads no windows", () => {
    const pane = windowsPane({ ...records, windows: null }, now);
    expect(pane.rows).toEqual([]);
    expect(pane.empty).toBe("No trading window is declared.");
  });
});

describe("gatesPane", () => {
  it("gives the terminal app's columns, rows and tones", () => {
    expect(written(gatesPane(records, now), [3])).toEqual(expected.gates);
  });

  it("opens a row to its facts, its checks and its record", () => {
    const pane = gatesPane(records, now);
    const passed = pane.rows.find((r) => r.key === "gate-passed");
    expect(passed?.detail?.parts[0].value).toEqual({ Strategy: "tom-spy", Result: "passed", Rules: "backtest-gate-v3", Stocks: "SPY, QQQ", "Compared with": "SPY", Family: "family-a" });
    expect(passed?.detail?.parts[1]).toEqual({ heading: "Checks", value: { "✓ min sessions": "enough sessions", "✗ alpha t": "t 1.2 is below 2.0", "– pbo": "not needed" } });
    expect(passed?.detail?.parts.at(-1)?.heading).toBe("Full record");
    expect(pane.rows.find((r) => r.key === "gate-undecided")?.detail?.parts.map((p) => p.heading)).toEqual([undefined, "Full record"]);
  });
});

describe("ideasPane", () => {
  it("gives the terminal app's columns, rows, states and tones", () => {
    expect(written(ideasPane(ideas))).toEqual(expected.ideas);
  });

  it("explains each state in the row's facts", () => {
    const pane = ideasPane(ideas);
    const facts = (key: string) => pane.rows.find((r) => r.key === key)?.detail?.parts[0].value as Record<string, string>;
    expect(facts("alpha-2026-12/ran-error")).toMatchObject({ State: "error", Result: "error no bars for XYZ", Programme: "alpha-2026-12", "Idea from": "owner", Stocks: "S&P 500" });
    expect(facts("alpha-2026-12/spent-before")).toMatchObject({ State: "tested", Result: "failed: no alpha", "Tested on": "2026-11-20" });
    expect(facts("beta-2026-12/replaced")).toMatchObject({ State: "replaced", "Replaced by": "not-yet", Why: "needs the halt feed" });
    expect(facts("beta-2026-12/held")).toMatchObject({ State: "on hold", "On hold": "needs the halt feed" });
    expect(pane.rows.find((r) => r.key === "alpha-2026-12/running")?.detail?.parts.map((p) => p.heading)).toEqual([undefined, "Run"]);
    expect(pane.rows.find((r) => r.key === "alpha-2026-12/not-yet")?.detail?.parts).toHaveLength(1);
  });

  it("says when no idea is registered", () => {
    expect(ideasPane({ programmes: [], runs: [] })).toMatchObject({ rows: [], empty: "No strategy idea is registered." });
  });
});

describe("decisionsPane", () => {
  const cases = input.decisions as Record<string, unknown[]>;
  for (const name of Object.keys(cases)) {
    it(`gives the terminal app's rows when ${name}`, () => {
      expect(written(decisionsPane(cases[name], now), [3])).toEqual(expected.decisions[name as keyof typeof expected.decisions]);
    });
  }

  it("opens a row to the whole record", () => {
    const pane = decisionsPane(cases.all, now);
    const row = pane.rows.find((r) => r.key === "decision");
    expect(row?.detail).toEqual({ title: "decision", parts: [{ value: { record: "decision", id: "dec-1", action: "buy", at: "2026-12-11T15:00:00Z", symbol: "SPY" } }] });
  });

  it("names the columns and says when nothing is finalized", () => {
    const pane = decisionsPane([null, null, null], now);
    expect(pane.columns.map((c) => c.title)).toEqual(["Record", "ID", "Action", "When"]);
    expect(pane.empty).toBe("No decision is finalized yet. Open trading windows and their decisions appear here.");
  });
});

describe("trading words", () => {
  it("plainText drops control characters and folds spaces", () => {
    expect(plainText(" a\tb\u00a0\u00a0c\u0000d\u200be\n")).toBe("a b cde");
  });

  it("writes counts and distances as the terminal app does", () => {
    expect(compact(999)).toBe("999");
    expect(compact(1500)).toBe("1.5K");
    expect(plural(1, "day")).toBe("1 day");
    expect(plural(2, "day")).toBe("2 days");
    expect(until(0)).toBe("now");
    expect(until(59 * 60_000)).toBe("in 60 minutes");
    expect(until(3 * 3600_000 + 1)).toBe("in 3 hours");
    expect(until(60 * 3600_000)).toBe("in 3 days");
  });

  it("colours words and reads paths", () => {
    expect(wordTone("PASSED")).toBe("good");
    expect(wordTone("blocked")).toBe("bad");
    expect(wordTone("pending")).toBe("warn");
    expect(wordTone("—")).toBe("dim");
    expect(wordTone("other")).toBe("none");
    expect(jsonPath({ a: [{ b: 1 }] }, "a.0.b")).toBe(1);
    expect(jsonPath({ a: 1 }, "constructor")).toBeUndefined();
    expect(jsonPath({ a: [1] }, "a.3")).toBeUndefined();
  });
});
