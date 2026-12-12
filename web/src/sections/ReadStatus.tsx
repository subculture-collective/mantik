import { readState, readText, type ReadInput } from "@/lib/status";
import { useNow } from "@/lib/useNow";
import { cn } from "@/lib/utils";

const kindClass = { loading: "text-tone-dim", fresh: "text-tone-dim", stale: "text-tone-warn", failed: "text-tone-bad" };

/** ReadStatus says when the section's data was read, or why it was not. */
export function ReadStatus({ read, everySeconds, className }: { read: ReadInput; everySeconds: number; className?: string }) {
  const now = useNow();
  const state = readState(read, now, everySeconds);
  return (
    <p data-read={state.kind} className={cn("text-xs", kindClass[state.kind], className)}>
      {readText(state, now)}
    </p>
  );
}
