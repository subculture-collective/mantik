// A section's table, shaped like the terminal app's tuiPane
// (internal/cli/tui.go): columns, rows of plain cells each with one tone, and
// what each row opens to. A later section ports its Go loader to a function
// that returns a Pane.

/** Tone carries the terminal app's meaning; colours come from the theme. */
export type Tone = "none" | "dim" | "good" | "bad" | "warn";

export interface Cell {
  text: string;
  tone?: Tone;
  /** num sorts the column numerically, as Go's numeric cells do. */
  num?: number;
}

export interface Column {
  /** id names the column in the URL (sort=<id>). */
  id: string;
  title: string;
  /** width in characters; none shares what is left. */
  width?: number;
  right?: boolean;
  /** optional columns are hidden on narrow screens, as the terminal app drops them first. */
  optional?: boolean;
}

/** Detail is what an opened row shows: a title, then records, each under an
 * optional heading, drawn by the generic field viewer. */
export interface Detail {
  title: string;
  parts: { heading?: string; value: unknown }[];
  /** stock is a symbol whose page (/stocks/<symbol>) the row opens to. */
  stock?: string;
}

/** Fact is one labelled line above a table or on a page, as the terminal
 * app's factLines draw it. */
export interface Fact {
  label: string;
  text: string;
  tone?: Tone;
}

export interface Row {
  /** key names the row in the URL (row=<key>). */
  key: string;
  cells: Cell[];
  detail?: Detail;
}

export interface Pane {
  columns: Column[];
  rows: Row[];
  /** head is what the terminal app draws above the table: facts about the rows as a whole. */
  head?: Fact[];
  /** empty is said instead of a table without rows. */
  empty: string;
}

/** rowText is what the filter searches: the key and every cell. */
export function rowText(r: Row): string {
  return [r.key, ...r.cells.map((c) => c.text)].join(" ").toLowerCase();
}

/** matches is the terminal app's filter: every word must appear in the row. */
export function matches(r: Row, filter: string): boolean {
  const text = rowText(r);
  return filter
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .every((w) => text.includes(w));
}

/** compareText orders strings as Go's strings.Compare does for most text. */
export function compareText(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

/** numericColumn reports whether a column sorts by number: some row has a
 * number in it. Rows without one then sort last either way. */
export function numericColumn(pane: Pane, index: number): boolean {
  return pane.rows.some((r) => r.cells[index]?.num !== undefined);
}
