// A section's table, shaped like the terminal app's tuiPane
// (internal/cli/tui.go): columns, rows of plain cells each with one tone, and
// what each row opens to. A later section ports its Go loader to a function
// that returns a Pane.
import type { stockLink } from "@/lib/stock";
import { jsonTime } from "@/lib/fields";
import { shortTime } from "@/lib/time";

/** Tone carries the terminal app's meaning; colours come from the theme. */
export type Tone = "none" | "dim" | "good" | "bad" | "warn";

export interface Cell {
  text: string;
  tone?: Tone;
  /** num sorts the column numerically, as Go's numeric cells do. */
  num?: number;
  /** stocks makes the cell's text a link to each stock's page, in order. The
   * text still says them, for the filter and the sort. */
  stocks?: string[];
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

/** NoteLine is one line of a note's plain text, laid out as the terminal app's
 * stockNoteLines does, without the wrapping the browser does itself. */
export type NoteLine = {
  kind: "text" | "meta" | "heading" | "bullet" | "item";
  text: string;
};

/** Part is one block of an opened row: a record drawn by the generic field
 * viewer, labelled facts, or lines of text. Only a record has a value, so a
 * part's value can be read without asking which kind it is. */
export type Part =
  | { heading?: string; value: unknown }
  | { heading?: string; facts: [label: string, text: string][]; value?: never }
  | { heading?: string; lines: NoteLine[]; value?: never };

/** WatchTarget is what the actions of a followed account's row need: the
 * terminal app's socialwatch.WatchView policy. */
export interface WatchTarget {
  provider: string;
  /** accountId is what bluesky-watch's --account takes. */
  accountId: string;
  name: string;
  enabled: boolean;
  anyStock: boolean;
  symbols: string[];
}

/** Detail is what an opened row shows: a title, then parts, each under an
 * optional heading, then, when the row has one, text lines read from a local
 * route. */
export interface Detail {
  title: string;
  /** stocks are linked to their pages above the parts. */
  stocks?: string[];
  parts: Part[];
  /** stock is a symbol whose page (/stocks/<symbol>) the row opens to. */
  stock?: string;
  /** question is what investigating the row's stock asks: a market scan
   * row's reason and "What explains that?". */
  question?: string;
  /** watch is the followed account a Social › Accounts row stands for, which
   * its actions change. */
  watch?: WatchTarget;
  /** service says what System › Services' actions need of a row: whether it
   * is a container, and what the terminal app warns before each verb. */
  service?: { docker: boolean; warnings?: Record<string, string> };
  /** problem says what System › Problems' action needs of a row. */
  problem?: { id: string; code: string; open: boolean };
  /** read is a record the row's own route answers. It is read once when the
   * row opens, and what toParts makes of it follows the parts. */
  read?: Read;
  /** alsoRead are more records read when the row opens, each shown after
   * read in turn. Each says its own error, so one that fails leaves the
   * others. */
  alsoRead?: Read[];
  /** after follows what read and alsoRead give, so a row can put parts it
   * already has after parts that are read when it opens. */
  after?: Part[];
  /** log is read when the row is opened: path answers {"lines": string[]}.
   * With stream, a server-sent event route (see web/src/jobs/stream.ts), the
   * lines are followed over it instead, until it ends or drops, and then read
   * once from path; Runs › Output gives a stream only while the run runs.
   * With follow the log stays scrolled to its newest line. empty is said when
   * it has no lines. */
  log?: { heading: string; path: string; stream?: string; follow?: boolean; empty?: string };
}

/** Read is a record to read when a row opens. With orNone, a 404 means
 * there is no such record, and toParts gets null instead of an error. */
export interface Read {
  path: string;
  toParts: (data: unknown) => Part[];
  orNone?: boolean;
}

/** lazy describes a record to read when its row opens. */
export function lazy<T>(path: string, toParts: (data: T) => Part[]): Read {
  return { path, toParts: toParts as (data: unknown) => Part[] };
}

/** lazyOrNone describes a record to read when its row opens, which may not
 * exist: toParts gets null when the route answers 404. */
export function lazyOrNone<T>(path: string, toParts: (data: T | null) => Part[]): Read {
  return { path, toParts: toParts as (data: unknown) => Part[], orNone: true };
}

/** Fact is one labelled line above a table or on a page, as the terminal
 * app's factLines draw it. */
export interface Fact {
  label: string;
  text: string;
  tone?: Tone;
}

/** RowLink is where a row goes instead of opening its details. */
export type RowLink = ReturnType<typeof stockLink>;

export interface Row {
  /** key names the row in the URL (row=<key>). */
  key: string;
  cells: Cell[];
  detail?: Detail;
  /** link makes the row a link: its first cell is the anchor, and pressing
   * the row follows it. */
  link?: RowLink;
}

/** HeadLine is one line above the table, as pieces that each have a tone. */
export type HeadLine = { text: string; tone?: Tone }[];

export interface Pane {
  columns: Column[];
  rows: Row[];
  /** head is what the terminal app draws above the table: facts about the rows as a whole. */
  head?: Fact[];
  /** empty is said instead of a table without rows. */
  empty: string;
  /** headLines is what the section says above the table, rows or not, as
   * lines of toned pieces rather than labelled facts. */
  headLines?: HeadLine[];
}

/** timeCell is the terminal app's timeCell: a dim time that sorts by its
 * second. A missing or unreadable time is Go's zero time, "—". */
export function timeCell(iso: string | undefined, now: Date): Cell {
  const t = (iso === undefined ? undefined : jsonTime(iso)) ?? new Date("0001-01-01T00:00:00Z");
  return { text: shortTime(t, now), tone: "dim", num: Math.floor(t.getTime() / 1000) };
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
