// The URL keeps a section's view: /<tab>/<section>?q=<filter>&sort=<column>&desc=1&row=<key>.
// Search values are plain strings, not the router's default JSON.

export interface TableView {
  /** q filters rows: every word must appear in the row. */
  q?: string;
  /** sort is a column id; without it rows keep the order the section gives them. */
  sort?: string;
  /** desc sorts largest first. */
  desc?: boolean;
  /** row is the opened row's key. */
  row?: string;
}

const text = (v: unknown) => (typeof v === "string" && v !== "" ? v : undefined);

/** tableView reads a view from parsed search values, in a fixed key order. */
export function tableView(raw: Record<string, unknown>): TableView {
  const view: TableView = {};
  const q = text(raw.q);
  const sort = text(raw.sort);
  const row = text(raw.row);
  if (q) view.q = q;
  if (sort) {
    view.sort = sort;
    if (raw.desc === "1" || raw.desc === true) view.desc = true;
  }
  if (row) view.row = row;
  return view;
}

export function parseSearch(search: string): Record<string, unknown> {
  return Object.fromEntries(new URLSearchParams(search.startsWith("?") ? search.slice(1) : search));
}

export function stringifySearch(search: Record<string, unknown>): string {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(search)) {
    if (value === undefined || value === null || value === "" || value === false) continue;
    params.set(key, value === true ? "1" : String(value));
  }
  const s = params.toString();
  return s ? `?${s}` : "";
}
