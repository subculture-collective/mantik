// The Kalshi panes against what the terminal app makes of the same answers.
// TestWebKalshiFixture writes testdata/kalshi.json (the service's answers)
// and testdata/kalshi-rows.json (Go's columns, heads, rows, opened details and
// the calibration page). Go writes times in UTC, so this reads them in UTC.
import { beforeAll, describe, expect, it } from "vitest";
import type { kalshi, service } from "@/api/types.gen";
import type { Detail, Pane } from "@/table/pane";
import { calibrationPage, kalshiBookPane, kalshiForecastsPane, kalshiMarketsPane, kalshiMoney, kalshiOpportunitiesPane, unavailablePane } from "./kalshi";
import input from "./testdata/kalshi.json";
import expected from "./testdata/kalshi-rows.json";

beforeAll(() => {
  process.env.TZ = "UTC";
});

const now = new Date(expected.now);
const squash = (s: string) => s.replace(/\s+/g, " ").trim();

/** rows is what Go's fixture writes for a pane's rows: times are left out. */
function rows(pane: Pane, timeColumn: number) {
  return pane.rows.map((r) => ({
    key: r.key,
    cells: r.cells.map((c, i) => ({ text: i === timeColumn ? "" : c.text, tone: c.tone ?? "none", ...(c.num === undefined ? {} : { num: c.num }) })),
  }));
}

/** head is the lines above the table as plain text, one per line. */
const head = (pane: Pane) => (pane.headLines ?? []).map((l) => squash(l.map((p) => p.text).join("")));

/** detailLines flattens an opened row as Go's detail lines read after
 * whitespace is squashed, up to the Legs heading. */
function detailLines(d: Detail, withTitle: boolean): string[] {
  const out: string[] = withTitle ? [squash(d.title)] : [];
  for (const part of d.parts) {
    if (part.heading === "Legs") break;
    if (part.heading) out.push(part.heading);
    if ("facts" in part) for (const [label, text] of part.facts) out.push(squash(`${label} ${text}`));
    if ("lines" in part) for (const l of part.lines) out.push(squash(l.text));
  }
  return out.filter(Boolean);
}

interface Want {
  columns: string[];
  head: string[];
  empty: string;
  rows: { key: string; cells: { text: string; tone: string; num?: number }[]; detail: string[] }[];
}

function expectPane(pane: Pane, want: Want, timeColumn: number, withTitle: boolean) {
  expect(pane.columns.map((c) => c.title)).toEqual(want.columns);
  expect(head(pane)).toEqual(want.head);
  expect(pane.empty).toBe(want.empty);
  expect(rows(pane, timeColumn)).toEqual(want.rows.map((r) => ({ key: r.key, cells: r.cells })));
  for (const r of want.rows) {
    const got = pane.rows.find((x) => x.key === r.key)!;
    const at = r.detail.indexOf("Legs");
    expect(detailLines(got.detail!, withTitle)).toEqual(at < 0 ? r.detail : r.detail.slice(0, at));
  }
}

describe("Kalshi panes", () => {
  it("Markets gives the terminal app's rows, head and details", () => {
    expectPane(kalshiMarketsPane(input.markets as service.KalshiMarkets, now), expected.markets, 2, true);
  });

  it("Markets says how many are listed when the service has more", () => {
    expect(head(kalshiMarketsPane(input.markets as service.KalshiMarkets, now))[0]).toBe("3 markets collected, each as last seen. The first 2 are listed, newest first.");
  });

  it("Forecasts gives the terminal app's rows, head and details", () => {
    expectPane(kalshiForecastsPane(input.forecasts as service.KalshiForecasts, now), expected.forecasts, 0, false);
  });

  it("Book gives the terminal app's rows, head and sleeve details, with a rehearsal sleeve in amber", () => {
    const pane = kalshiBookPane(input.book as service.KalshiBookView);
    expectPane(pane, expected.book, -1, true);
    expect(pane.rows[0].cells[1]).toMatchObject({ text: "rehearsal", tone: "warn" });
    expect(pane.rows[1].cells[1]).toMatchObject({ text: "credited", tone: "good" });
    expect(pane.headLines![0][1]).toEqual({ text: "paused: no new orders or quotes", tone: "warn" });
    expect(pane.rows[0].detail!.parts[0]).toMatchObject({ facts: expect.arrayContaining([["Credit", "none: a rehearsal sleeve earns no credit"]]) });
  });

  it("Book says running in green, and keeps Kalshi money out of the portfolio totals", () => {
    const pane = kalshiBookPane({ ...(input.book as service.KalshiBookView), paused: false });
    expect(pane.headLines![0][1]).toEqual({ text: "running", tone: "good" });
    expect(head(pane).at(-1)).toContain("It is not in the portfolio totals or the SPY comparison");
  });

  it("Opportunities gives the terminal app's rows, head and details", () => {
    expectPane(kalshiOpportunitiesPane(input.opportunities as service.KalshiOpportunities, now), expected.opportunities, 0, false);
  });

  it("Calibration gives the terminal app's page", () => {
    const page = calibrationPage(input.calibration as (kalshi.WeatherCalibration | null)[]);
    const lines = [page.title, squash(page.note)];
    for (const r of page.reports) lines.push(r.version, ...r.facts.map(([l, t]) => squash(`${l} ${t}`)), ...r.buckets.map(squash));
    expect(lines).toEqual(expected.calibration);
  });

  it("Calibration says so when the service has no report", () => {
    expect(calibrationPage([null, null]).none).toBe("The service has no calibration route.");
  });

  it("an unavailable route is one empty Record column", () => {
    const pane = kalshiMarketsPane({ unavailable: "The service has no Kalshi markets route." }, now);
    expect(pane).toEqual(unavailablePane("The service has no Kalshi markets route."));
    expect(pane.columns.map((c) => c.title)).toEqual(["Record"]);
  });

  it("writes microdollars as dollars with at least two decimals", () => {
    expect([0, 20000, 1000000000, 899999999, -1500000, 1234567].map(kalshiMoney)).toEqual(["$0.00", "$0.02", "$1000.00", "$899.999999", "-$1.50", "$1.234567"]);
  });
});
