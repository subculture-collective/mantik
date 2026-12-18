import type { service } from "@/api/types.gen";
import { timeCell, type Pane } from "@/table/pane";
import { TableSection } from "./TableSection";
import type { SectionProps } from "./types";

export function PositionHistorySection(props: SectionProps) {
  return <TableSection path="/v1/position-history" toPane={positionHistoryPane} {...props} />;
}

function facts(rows: service.HistoryFact[] | null): [string, string][] {
  return (rows ?? []).map((f) => [f.Label, f.Value]);
}

export function positionHistoryPane(v: service.PositionHistory, now: Date): Pane {
  return {
    columns: [
      { id: "opportunity", title: "Opportunity" },
      { id: "record", title: "Record", width: 17 },
      { id: "state", title: "Last reviewed state", width: 22 },
      { id: "market", title: "Market", width: 24, optional: true },
      { id: "time", title: "Time", width: 12, optional: true },
    ],
    empty: "No finalized position or expired proposal available.",
    headLines: [
      [{ text: `Main paper portfolio · ${v.At}`, tone: "dim" }],
      v.Notice ? [{ text: v.Notice, tone: "warn" }] : [],
    ],
    rows: (v.Positions ?? []).flatMap((p) =>
      (p.Records ?? []).map((r) => ({
        key: r.Key,
        cells: [{ text: p.Opportunity }, { text: r.Kind }, { text: p.State }, { text: p.Market }, timeCell(r.At, now)],
        detail: {
          title: `${p.Opportunity} · ${p.Market} · ${p.State}`,
          parts: [
            { heading: r.Kind, facts: [["Time", r.At], ...facts(r.Facts)] },
            { heading: "Plan and reviewed outcome", facts: facts(p.Summary) },
          ],
        },
      })),
    ),
  };
}
