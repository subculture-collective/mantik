// The generic field viewer: any record as labelled fields, nested records
// indented under their name, as the terminal app's record view lays them out.
import { recordFields } from "@/lib/fields";

export function FieldView({ value }: { value: unknown }) {
  const { lines, truncated } = recordFields(value);
  return (
    <div className="text-sm">
      {lines.map((line, i) => {
        const indent = { paddingLeft: `${line.depth * 0.875}rem` };
        if (line.text === undefined) {
          return (
            <div key={i} style={indent} className="py-px text-tone-label">
              {line.name}
            </div>
          );
        }
        const dim = line.text === "—" || line.text === "none";
        return (
          <div key={i} style={indent} className="grid grid-cols-[7rem_1fr] sm:grid-cols-[minmax(6rem,11rem)_1fr] gap-x-3 py-px">
            <span className="text-tone-dim [overflow-wrap:anywhere]">{line.name}</span>
            <span className={dim ? "text-tone-dim" : "[overflow-wrap:anywhere]"}>{line.text}</span>
          </div>
        );
      })}
      {truncated && <p className="mt-1 text-tone-warn">The rest of this record is too long to show.</p>}
    </div>
  );
}
