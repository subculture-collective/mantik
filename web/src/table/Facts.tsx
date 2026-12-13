// Labelled facts, as the terminal app's factLines draw them: a dim label and
// its value, one line each.
import { cn } from "@/lib/utils";
import { toneClass } from "./DataTable";
import type { Fact } from "./pane";

export function Facts({ facts, className }: { facts: Fact[]; className?: string }) {
  return (
    <dl className={cn("grid grid-cols-[minmax(6rem,max-content)_1fr] gap-x-3 text-sm", className)}>
      {facts.map((f) => (
        <div key={f.label} className="col-span-2 grid grid-cols-subgrid py-px">
          <dt className="text-tone-dim">{f.label}</dt>
          <dd className={cn("[overflow-wrap:anywhere]", toneClass[f.tone ?? "none"])}>{f.text}</dd>
        </div>
      ))}
    </dl>
  );
}
