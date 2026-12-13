// Trading › Windows, copied from windowsPane and windowEligibilityFacts in
// internal/cli/tui_sections.go and overview.WindowState. TestWebTradingFixture
// writes Go's rows for testdata/trading-input.json to testdata/trading.json,
// and trading.test.ts expects the same rows here.
import type { forward, storage } from "@/api/types.gen";
import { until } from "@/lib/format";
import { plainText, plural } from "@/lib/money";
import { lazy, timeCell, type Pane, type Part, type Row, type Tone } from "@/table/pane";
import { dateTime, textCell } from "./trading-words";

const ms = (iso: string) => Date.parse(iso);

/** entryEnd is when a window stops opening new positions (Declaration.EntryEnd). */
export function entryEnd(d: forward.Declaration): number {
  let end = ms(d.window_start) + d.eligibility_ttl_seconds * 1000;
  if (ms(d.window_end) < end) end = ms(d.window_end);
  const exit = ms(d.window_end) - (d.exit_lead_seconds ?? 0) * 1000;
  if (d.hold_to_window_end && exit < end) end = exit;
  return end;
}

/** windowState says where a forward window is in its life. A later window for
 * the same book, strategy and share of the book replaces it. */
export function windowState(w: forward.Record, all: forward.Record[], now: Date): [string, Tone] {
  const d = w.declaration;
  const t = now.getTime();
  if (all.some((o) => o.declaration.book_id === d.book_id && o.declaration.sleeve_id === d.sleeve_id && o.declaration.strategy_id === d.strategy_id && ms(o.declared_at) > ms(w.declared_at))) {
    return ["replaced", "dim"];
  }
  if (t < ms(d.window_start)) return ["opens " + until(ms(d.window_start) - t), "warn"];
  if (t < entryEnd(d)) return ["open", "good"];
  if (t < ms(d.outcome_deadline)) return ["closing its holdings", "warn"];
  return ["finished", "dim"];
}

/** holdingText says how long a window holds each position. */
export function holdingText(d: forward.Declaration): string {
  if (d.hold_to_window_end) return "as long as its rule says, until the window ends";
  return "at most " + plural(Math.trunc(d.max_holding_seconds / 86400), "day");
}

const when = (ms: number) => dateTime(new Date(ms).toISOString());

const yesNo = (b: boolean | undefined) => (b ? "yes" : "no");

/** eligibilityFacts says what the service allows a window now. */
export function eligibilityFacts(v: forward.Eligibility): [string, string][] {
  return [
    ["May buy now", yesNo(v.entry_eligible)],
    ["Results are open", yesNo(v.outcome_open)],
    ["Must sell now", yesNo(v.exit_due || v.hold_expired)],
  ];
}

/** eligibilityPath is the service's answer to whether a window may buy now. */
export const eligibilityPath = (declaration: string) => `/v1/forward-declarations/${encodeURIComponent(declaration)}/eligibility`;

export function windowsPane(records: storage.TradingRecords, now: Date): Pane {
  const all = records.windows ?? [];
  const rows: Row[] = all.map((w) => {
    const d = w.declaration;
    const [state, tone] = windowState(w, all, now);
    const kind = d.rehearsal ? "rehearsal" : "qualifying";
    const facts: Record<string, string> = {
      State: state,
      Kind: kind,
      Strategy: plainText(d.spec.name) + " " + plainText(d.spec.version),
      "Paper book": plainText(d.book_id),
      "Compared with": plainText(d.benchmark.spec.name),
      Opens: dateTime(d.window_start),
      "Buys until": when(entryEnd(d)),
      Ends: dateTime(d.window_end),
      "All sold by": dateTime(d.outcome_deadline),
      "Holds each for": holdingText(d),
      Needs: plural(d.min_sessions, "session") + " and " + plural(d.min_independent_decisions, "decision"),
      "Must beat by": plainText(d.minimum_net_excess),
      "Largest fall": plainText(d.maximum_drawdown),
    };
    const parts: { heading?: string; value: unknown }[] = [{ value: facts }];
    for (const p of records.plans ?? []) {
      if (p.Plan.DeclarationID === d.id) parts.push({ heading: "Assessment plan", value: p.Plan });
    }
    parts.push({ heading: "Full record", value: w });
    return {
      key: d.id,
      cells: [textCell(d.id), { text: plainText(state), tone }, timeCell(d.window_end, now), textCell(d.spec.name), timeCell(d.window_start, now), textCell(kind)],
      // As in the terminal app, an opened window first asks the service what
      // it allows now.
      detail: { title: plainText(d.id), parts: [], read: lazy(eligibilityPath(d.id), (v: forward.Eligibility): Part[] => [{ facts: eligibilityFacts(v) }]), after: parts },
    };
  });
  return {
    columns: [
      { id: "window", title: "Window" },
      { id: "state", title: "State", width: 20 },
      { id: "closes", title: "Closes", width: 12 },
      { id: "strategy", title: "Strategy", width: 18, optional: true },
      { id: "opens", title: "Opens", width: 12, optional: true },
      { id: "kind", title: "Kind", width: 10, optional: true },
    ],
    rows,
    empty: "No trading window is declared.",
  };
}
