import type { domain } from "@/api/types.gen";
import { phaseAt } from "@/lib/market";
import { healthPane } from "./health";
import { TableSection } from "./TableSection";
import type { SectionProps } from "./types";

// The market phase is taken when the snapshot was read, as the terminal app
// takes it when it loads the section.
const toPane = (ops: domain.OperationsSnapshot, readAt: Date) => healthPane(ops, phaseAt(readAt) === "regular hours", readAt);

export function HealthSection(props: SectionProps) {
  return <TableSection path="/v1/operations" toPane={toPane} {...props} />;
}
