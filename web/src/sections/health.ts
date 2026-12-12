// System › Health, copied from healthPane in internal/cli/tui_sections.go:
// the service's parts, then each paper book's safety workers, failing ones
// first. TestWebHealthFixture writes Go's rows for testdata/operations.json
// to testdata/health.json, and health.test.ts expects the same rows here.
import type { domain } from "@/api/types.gen";
import { shortTime, unixSeconds } from "@/lib/time";
import type { Cell, Pane, Row, Tone } from "@/table/pane";

// FeedNames in internal/overview/parts.go.
const feedNames: Record<string, string> = {
  daily_bars: "Daily stock prices",
  social_bluesky_intake: "Bluesky posts",
  sec_copy_intake: "SEC insider filings",
  sec_market_intake: "Market insider buys",
  market_scan: "Market scan",
  feed_coverage: "Live quote feed",
};

export function capabilityName(name: string): string {
  if (feedNames[name]) return feedNames[name];
  const text = name.replaceAll("_", " ");
  return text.slice(0, 1).toUpperCase() + text.slice(1);
}

const words = (s: string) => s.replaceAll("_", " ");

/** bookWorkerState: a book's safety cycle fails whenever there is no fresh
 * quote, so outside regular hours a degraded worker is greyed. */
export function bookWorkerState(c: domain.CapabilityReadiness, regularHours: boolean): [string, Tone] {
  if (c.ready) return ["working", "good"];
  if (c.status === "degraded" && !regularHours) return ["market closed", "dim"];
  return [words(c.status), "bad"];
}

function timeCell(iso: string, now: Date): Cell {
  return { text: shortTime(new Date(iso), now), tone: "dim", num: unixSeconds(iso) };
}

const rank: Partial<Record<Tone, number>> = { bad: 0, good: 1, dim: 2 };

/** healthPane builds the table. regularHours is whether the market was in
 * regular hours when the snapshot was read; now writes the times. */
export function healthPane(ops: domain.OperationsSnapshot, regularHours: boolean, now: Date): Pane {
  const rows: Row[] = [];
  const capabilities = ops.readiness.capabilities ?? {};
  for (const name of Object.keys(capabilities).sort()) {
    const c = capabilities[name];
    let state = words(c.status);
    let tone: Tone = "bad";
    if (c.ready) [state, tone] = ["working", "good"];
    else if (c.status === "not_configured") [state, tone] = ["off", "dim"];
    const worker = ops.workers?.[name];
    rows.push({
      key: name,
      cells: [{ text: capabilityName(name) }, { text: state, tone }, { text: words(c.code) }, worker ? timeCell(worker.last_success_at, now) : { text: "" }],
      detail: { title: capabilityName(name), parts: worker ? [{ value: c }, { heading: "Worker", value: worker }] : [{ value: c }] },
    });
  }
  // Each paper book's safety worker keeps its own records. They do not change
  // the service's readiness above, so they never raise an alert.
  for (const b of ops.book_workers ?? []) {
    const [state, tone] = bookWorkerState(b.readiness, regularHours);
    const name = `${capabilityName(b.capability)}, ${b.book}`;
    rows.push({
      key: `book:${b.book}/${b.capability}`,
      cells: [{ text: name }, { text: state, tone }, { text: words(b.readiness.code) }, timeCell(b.worker.last_success_at, now)],
      detail: { title: name, parts: [{ value: b.readiness }, { heading: "Worker", value: b.worker }] },
    });
  }
  // A stable sort, as Go's slices.SortStableFunc.
  rows.sort((a, b) => (rank[a.cells[1].tone ?? "none"] ?? 0) - (rank[b.cells[1].tone ?? "none"] ?? 0));
  return {
    columns: [
      { id: "part", title: "Part" },
      { id: "state", title: "State", width: 16 },
      { id: "why", title: "Why", optional: true },
      { id: "last", title: "Last worked", width: 13 },
    ],
    rows,
    empty: "The service reports no parts.",
  };
}
