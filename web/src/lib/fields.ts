// How a record's fields read, copied from the terminal app's record view
// (recordLines and scalarText in internal/cli/tui_json.go).
import { longTime } from "./time";

const rfc3339 = /^(\d{4})-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;
const hexDigest = /^[0-9a-f]{40,64}$/;

/** jsonTime reads a timestamp, if text is one. */
export function jsonTime(s: string): Date | undefined {
  const m = rfc3339.exec(s);
  if (!m) return undefined;
  // Date.parse takes at most milliseconds.
  const t = new Date(m[2] ? s.replace(m[2], m[2].slice(0, 4)) : s);
  return Number.isNaN(t.getTime()) ? undefined : t;
}

/** scalarText writes one value for a reader, or undefined when the value
 * has fields of its own. */
export function scalarText(v: unknown): string | undefined {
  if (v === null || v === undefined) return "—";
  if (typeof v === "boolean") return v ? "yes" : "no";
  if (typeof v === "number") return String(v);
  if (typeof v === "string") {
    const t = jsonTime(v);
    if (t) return t.getFullYear() < 1900 ? "—" : longTime(t);
    if (hexDigest.test(v)) return v.slice(0, 12) + "…";
    return v === "" ? "—" : v;
  }
  if (Array.isArray(v)) {
    if (v.length === 0) return "none";
    const parts: string[] = [];
    for (const item of v) {
      const text = scalarText(item);
      if (text === undefined || Array.isArray(item)) return undefined;
      parts.push(text);
    }
    return parts.join(", ");
  }
  if (typeof v === "object" && Object.keys(v).length === 0) return "none";
  return undefined;
}

/** fieldName turns "window_start" or "WindowStart" into "window start". */
export function fieldName(key: string): string {
  let out = "";
  const runes = [...key];
  const upper = (r: string) => r !== r.toLowerCase() && r === r.toUpperCase();
  const lower = (r: string) => r !== r.toUpperCase() && r === r.toLowerCase();
  runes.forEach((r, i) => {
    if (r === "_" || r === "-" || r === ".") {
      out += " ";
      return;
    }
    if (i > 0 && upper(r) && (lower(runes[i - 1]) || (i + 1 < runes.length && lower(runes[i + 1]) && upper(runes[i - 1])))) {
      out += " ";
    }
    out += r.toLowerCase();
  });
  return out.split(/\s+/).filter(Boolean).join(" ");
}

/** innerRecord reads a record kept as its original JSON text. */
export function innerRecord(v: unknown): unknown {
  if (typeof v === "string" && v.length > 1 && v[0] === "{") {
    try {
      return JSON.parse(v);
    } catch {
      return v;
    }
  }
  return v;
}

/** FieldLine is one line of a record: a field with its text, or the name of
 * a nested record whose fields follow one level deeper. */
export type FieldLine = { depth: number; name: string; text?: string };

const maxLines = 4000;
const maxDepth = 16;

/** recordFields lays any record out as recordLines does: fields in their
 * order, nested records under their name, list items as "1 of 3". It stops
 * after 4000 lines and says so with truncated. */
export function recordFields(value: unknown): { lines: FieldLine[]; truncated: boolean } {
  const lines: FieldLine[] = [];
  const field = (name: string, v: unknown, depth: number) => {
    if (lines.length > maxLines) return;
    v = innerRecord(v);
    const text = scalarText(v);
    if (text !== undefined) {
      lines.push({ depth, name, text });
      return;
    }
    lines.push({ depth, name });
    walk(v, depth + 1);
  };
  const walk = (v: unknown, depth: number) => {
    if (lines.length > maxLines || depth > maxDepth) return;
    if (Array.isArray(v)) {
      v.forEach((item, i) => {
        const inner = innerRecord(item);
        if (inner !== null && typeof inner === "object" && !Array.isArray(inner)) {
          lines.push({ depth, name: `${i + 1} of ${v.length}` });
          walk(inner, depth + 1);
          return;
        }
        field(String(i + 1), inner, depth);
      });
      return;
    }
    if (v !== null && typeof v === "object") {
      for (const [key, inner] of Object.entries(v)) field(fieldName(key), inner, depth);
      return;
    }
    lines.push({ depth, name: "", text: scalarText(v) });
  };
  walk(innerRecord(value), 0);
  const truncated = lines.length > maxLines;
  return { lines: truncated ? lines.slice(0, maxLines) : lines, truncated };
}
