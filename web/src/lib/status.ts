// What a section says about its data: being read, read at a time, out of
// date, or not updated because the last read failed.
import { ago, shortTime } from "./time";

export type ReadState =
  | { kind: "loading" }
  | { kind: "failed"; message: string; readAt?: number }
  | { kind: "stale"; readAt: number }
  | { kind: "fresh"; readAt: number };

export interface ReadInput {
  hasData: boolean;
  /** When the shown data was read, in milliseconds; 0 when never. */
  dataUpdatedAt: number;
  error: unknown;
}

/** readState decides the state. Data is out of date when it is older than
 * twice the section's refresh interval: a read is hanging or the page was
 * hidden. */
export function readState(q: ReadInput, now: number, everySeconds: number): ReadState {
  const readAt = q.hasData ? q.dataUpdatedAt : undefined;
  if (q.error) {
    return { kind: "failed", message: q.error instanceof Error ? q.error.message : String(q.error), readAt };
  }
  if (readAt === undefined) return { kind: "loading" };
  if (now - readAt > 2 * everySeconds * 1000) return { kind: "stale", readAt };
  return { kind: "fresh", readAt };
}

/** readText is the sentence shown for a state. */
export function readText(s: ReadState, now: number): string {
  const at = (ms: number) => shortTime(new Date(ms), new Date(now));
  switch (s.kind) {
    case "loading":
      return "Reading…";
    case "failed":
      return s.readAt === undefined ? `Not read: ${s.message}` : `Not updated: ${s.message} Showing what was read at ${at(s.readAt)}.`;
    case "stale":
      return `Out of date: read at ${at(s.readAt)}, ${ago(now - s.readAt)}.`;
    case "fresh":
      return `Read at ${at(s.readAt)}, ${ago(now - s.readAt)}.`;
  }
}
