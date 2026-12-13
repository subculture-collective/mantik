// Research › Theories and Research › Theory outcomes, copied from
// internal/cli/tui_theories.go, tui_theory_checks.go and
// tui_theory_records.go. TestWebTheoriesFixture writes Go's rows, head text
// and detail text for testdata/theories.json to testdata/theories-rows.json,
// and theories.test.ts expects the same here.
import type { theory, theoryrecord } from "@/api/types.gen";
import { decimal, fixed, percent, plainText, plural, trimDecimal } from "@/lib/money";
import { isSymbol } from "@/stock/view";
import { lazy, lazyOrNone, timeCell, type Cell, type Detail, type NoteLine, type Pane, type Part, type Row, type Tone } from "@/table/pane";

/** MaxCheckAttempts is theory.MaxCheckAttempts. */
const maxCheckAttempts = 3;

/** TheoriesAnswer is what Research › Theories reads: the theory sets, and,
 * when the service could be asked, the history checks and the records. */
export interface TheoriesAnswer {
  sets: theory.Summary[];
  checks: theory.Check[];
  records: theoryrecord.Record[];
}

const cell = (text: string, tone?: Tone): Cell => ({ text: plainText(text), tone });
const theoryKey = (set: string, number: number) => `${set} ${number}`;

/** theoryCount is "1 theory" or "n theories". */
export const theoryCount = (n: number) => (n === 1 ? "1 theory" : `${n} theories`);

/** theoryKind words a theory's kind. */
const theoryKind = (kind: string | undefined) => (kind === "expression" ? "rule" : `${kind ?? ""} recipe`);

/** returnText writes a decimal return as a signed percentage. */
export function returnText(s: string | undefined): string {
  const v = decimal(s);
  return Number.isNaN(v) ? trimDecimal(s) : percent(v * 100);
}

const sessionsText = (n: number) => (n === 1 ? "1 session" : `${n} sessions`);
const sharpeText = (v: number | undefined | null) => (v === undefined || v === null ? "no Sharpe" : `Sharpe ${fixed(v, 3)}`);

/** utc writes a time as Go's "2006-01-02 15:04 MST" does for the service's UTC times. */
function utcMinute(iso: string): string {
  const t = new Date(iso);
  return Number.isNaN(t.getTime()) ? "—" : `${t.toISOString().slice(0, 10)} ${t.toISOString().slice(11, 16)} UTC`;
}

const utcDay = (iso: string) => (Number.isNaN(Date.parse(iso)) ? "—" : new Date(iso).toISOString().slice(0, 10));

/** refText is theory.Ref.String. */
const refText = (r: theory.Ref) => `${r.set_id}/${r.number}`;

/** latestChecks keeps each theory's latest attempt. */
export function latestChecks(list: theory.Check[]): Map<string, theory.Check> {
  const checks = new Map<string, theory.Check>();
  for (const c of list) {
    const key = theoryKey(c.set_id, c.number);
    const had = checks.get(key);
    if (!had || had.attempt < c.attempt) checks.set(key, c);
  }
  return checks;
}

/** theoryCheckCell says where a theory's history check stands. */
export function theoryCheckCell(t: theory.Theory, c: theory.Check | undefined): Cell {
  if (t.status === "dropped") return cell("—", "dim");
  if (!c) return cell("waiting", "dim");
  if (c.status === "lead") return cell(c.score !== undefined && c.score !== null ? `lead ${fixed(c.score, 2)}` : "lead", "good");
  if (c.status === "dropped") return cell(`dropped: ${c.reason}`, "dim");
  return cell(`failed (${c.attempt} of ${maxCheckAttempts})`, "bad");
}

/** theoryStageCell says where a theory stands, from proposal to its forward
 * trial's outcome. Without its record it falls back to the history check. */
export function theoryStageCell(t: theory.Theory, c: theory.Check | undefined, r: theoryrecord.Record | undefined): Cell {
  if (!r) return theoryCheckCell(t, c);
  switch (r.stage) {
    case "repeat":
      return cell(r.repeats ? `repeat of ${refText(r.repeats)}` : "repeat", "dim");
    case "unchecked": {
      const checks = r.checks ?? [];
      return cell(checks.length > 0 && checks[checks.length - 1].data_drop ? "no verdict: its data" : "no verdict: every check failed", "bad");
    }
    case "trial":
      return cell("in forward trial", "good");
    case "passed":
      return cell("trial passed", "good");
    case "failed":
      return cell("trial failed", "bad");
    case "aborted":
      return cell("trial ended by an outage", "warn");
  }
  return theoryCheckCell(t, c);
}

/** theoriesHead says what the theories are and what happens to them next. */
export const theoriesHead = (kept: number, investigations: number) =>
  `${theoryCount(kept)} kept from ${plural(investigations, "investigation")}. A kept theory compiled and reads only prices and volume; the history check then tests it on five years of daily bars and keeps it as a lead or drops it, and the best leads go to forward paper trials. A lead passed a filter and nothing more. A theory that repeats one already tried on the same stocks is dropped. None of these can place an order.`;

/** theoryCheckNote ends the history check of a theory that was checked. */
export const theoryCheckNote = "A lead passed a filter on history and nothing more. The check is not evidence and cannot place an order, size a position or start a trial.";

const recordNote = "A theory is tried once on its stocks: a later theory with the same rule is dropped as a repeat unless every history check of this one failed.";
const passedNote = "A pass is forward evidence on paper, not proof that the rule makes money. ";

const text = (s: string): NoteLine => ({ kind: "text", text: s });
const meta = (s: string): NoteLine => ({ kind: "meta", text: s });

/** theoryTitle is "Theory 2 from LEE: lee_fall". */
export function theoryTitle(symbol: string, t: theory.Theory): string {
  return `Theory ${t.number} from ${symbol}${t.name ? `: ${t.name}` : ""}`;
}

/** theoryFacts are the labelled lines under a theory's reason. */
export function theoryFacts(p: theory.Proposer, t: theory.Theory): [string, string][] {
  const who = p.model ? `${p.provider} (${p.model})` : p.provider;
  const facts: [string, string][] = [["Status", t.status], ["Trades", (t.symbols ?? []).join(", ")], ["Proposed by", who]];
  if (t.status === "dropped") return [...facts, ["Dropped because", t.dropped ?? ""]];
  return [...facts, ["Kind", theoryKind(t.kind)], ["Cadence", t.cadence ?? ""], ["Warm-up", plural(t.warmup ?? 0, "session")], ["Strategy", t.strategy_id ?? ""]];
}

/** evidenceText is each piece of evidence a theory cites: the whole of it when
 * the set's evidence was read, else its ID. */
export function evidenceText(t: theory.Theory, evidence: theory.Fact[] | null | undefined): string[] {
  return (t.evidence ?? []).map((id) => {
    let line = id;
    for (const f of evidence ?? []) if (f.id === id) line = `${id}  ${f.at ?? ""}  ${f.source}: ${f.text}`.trim();
    return line;
  });
}

function runLine(r: theory.Run): string {
  const name = r.change ? `${r.role} (${r.change})` : r.role;
  if (r.skipped) return `${name}: skipped, ${r.skipped}`;
  let line = `${name}: ${returnText(r.net_return)} net over ${sessionsText(r.sessions ?? 0)}, ${sharpeText(r.sharpe)}, ${plural(r.fills, "fill")}, ${r.cash_days} of them in cash`;
  const drawdown = decimal(r.max_drawdown);
  if (!Number.isNaN(drawdown)) line += `, worst drawdown ${fixed(drawdown * 100, 2)}%`;
  return `${line}, ${trimDecimal(r.slippage_bps)} bps slippage`;
}

function periodLine(name: string, p: theory.Period): string {
  if (p.sessions === 0) return `${name}: no sessions`;
  let line = `${name}, ${p.from ?? ""} to ${p.to ?? ""}: ${returnText(p.net_return)} net over ${sessionsText(p.sessions)}, ${sharpeText(p.sharpe)}`;
  if (p.unavailable) line += ` (${p.unavailable})`;
  return line;
}

/** CheckText is what a theory's HISTORY CHECK says: theoryCheckText in Go. */
export interface CheckText {
  note?: string;
  facts?: [string, string][];
  results: boolean;
  runs: string[];
  years: string[];
  scores: string[];
}

/** theoryCheckParts words a theory's latest history check. */
export function theoryCheckParts(t: theory.Theory, c: theory.Check | undefined): CheckText {
  const none = { results: false, runs: [], years: [], scores: [] };
  if (t.status === "dropped") return { ...none, note: "Not checked: the theory was dropped before the check." };
  if (!c) return { ...none, note: "Waiting. The service checks one kept theory at a time when it runs with --theory-check." };
  const status = c.score !== undefined && c.score !== null ? `${c.status}, score ${fixed(c.score, 3)}` : c.status;
  const inputs = c.inputs;
  const facts: [string, string][] = [["Outcome", status], ["Why", c.reason], ["Attempt", `${c.attempt} of ${maxCheckAttempts}`], ["Checked", utcMinute(c.checked_at)]];
  if (inputs.from) facts.push(["Window", `${inputs.from} to ${inputs.to ?? ""}, ${sessionsText(inputs.sessions ?? 0)} after a ${inputs.warmup}-session warm-up`]);
  let budget = `$${trimDecimal(inputs.cash)}, ${inputs.account} account`;
  if (inputs.unlevered) budget += ", buys limited to settled cash";
  facts.push(["Budget", budget], ["Cutoff", inputs.cutoff_note]);
  if (inputs.bar_rule) facts.push(["Bars", inputs.bar_rule], ["Actions", `${inputs.splits} splits and ${inputs.dividends} dividends; ${inputs.action_rule}`]);
  if (inputs.data_sha256) facts.push(["Data", inputs.data_sha256]);
  if ((inputs.trials ?? []).length > 0) facts.push(["Trials", inputs.trials!.join(", ")]);
  const out: CheckText = { ...none, facts, runs: [], years: [], scores: [] };
  const r = c.results;
  if (r) {
    out.results = true;
    for (const run of [r.base, r.stress, ...(r.neighbours ?? [])]) if (run.role) out.runs.push(runLine(run));
    for (const y of r.years ?? []) out.years.push(`${y.year}  ${returnText(y.net_return)} over ${sessionsText(y.sessions)}`);
    out.scores.push(periodLine("Whole window", r.whole), periodLine("Before the cutoff", r.before_cutoff), periodLine("After the cutoff", r.after_cutoff));
    const d = r.deflated;
    const value = d.value === undefined || d.value === null ? "unavailable" : fixed(d.value, 3);
    let line = `Deflated Sharpe ${value}, from ${theoryCount(d.theories)} checked and a spread of ${fixed(d.trial_sharpe_sd, 3)}`;
    if (d.unavailable) line += ` (${d.unavailable})`;
    out.scores.push(line);
  }
  return out;
}

/** theoryRecordText is what a theory's RECORD says: labelled facts, then a note. */
export function theoryRecordText(r: theoryrecord.Record): { facts: [string, string][]; note: string } {
  const facts: [string, string][] = [["Stage", r.stage.replaceAll("_", " ")], ["Why", r.reason]];
  if (r.repeats) facts.push(["Repeats", `theory ${refText(r.repeats)}, the same rule on the same stocks`]);
  if (r.rule) facts.push(["Rule", r.rule]);
  const checks = r.checks ?? [];
  if (checks.length > 0) facts.push(["Checks", `${checks.length} of ${maxCheckAttempts} attempts`]);
  const tr = r.trial;
  if (tr) facts.push(["Forward trial", `${tr.id} on ${tr.book_id}, window ${utcDay(tr.window_start)} to ${utcDay(tr.window_end)}, outcome by ${utcDay(tr.outcome_deadline)}`]);
  const o = r.outcome;
  if (o) facts.push(["Outcome", `${o.status.replaceAll("_", " ")} on ${utcDay(o.at)}: ${o.reason}`]);
  return { facts, note: (r.stage === "passed" ? passedNote : "") + recordNote };
}

/** checkParts and recordParts lay a theory's check and record out under the
 * terminal app's headings. */
function checkParts(t: theory.Theory, c: theory.Check | undefined): Part[] {
  const p = theoryCheckParts(t, c);
  if (p.note) return [{ heading: "HISTORY CHECK", lines: [text(p.note)] }];
  const out: Part[] = [{ heading: "HISTORY CHECK", facts: p.facts ?? [] }];
  if (p.results) {
    out.push({ heading: "RUNS", lines: p.runs.map(text) });
    if (p.years.length > 0) out.push({ heading: "BASE RUN BY YEAR", lines: p.years.map(text) });
    out.push({ heading: "SCORES", lines: p.scores.map(text) });
  }
  out.push({ lines: [meta(theoryCheckNote)] });
  return out;
}

function recordParts(r: theoryrecord.Record | undefined): Part[] {
  if (!r) return [];
  const { facts, note } = theoryRecordText(r);
  return [{ heading: "RECORD", facts }, { lines: [meta(note)] }];
}

/** theoryCheckPath is the route of a theory's latest history check. */
export const theoryCheckPath = (set: string, number: number) => `/v1/theory-checks/${encodeURIComponent(set)}/${number}`;

/** theoriesPane lists the theories investigations proposed, one row each, in
 * the order the service gives the sets. A theory's detail opens on what the
 * set summary holds; the evidence it cites is read when it opens. So is a
 * kept theory's latest history check, as in the terminal app, because the
 * list holds only the newest 100: when the service has none, the detail
 * shows the list's check, or waiting. */
export function theoriesPane(a: TheoriesAnswer, readAt: Date): Pane {
  const checks = latestChecks(a.checks);
  const records = new Map(a.records.map((r) => [theoryKey(r.set_id, r.number), r]));
  const rows: Row[] = [];
  let kept = 0;
  for (const s of a.sets) {
    for (const t of s.theories ?? []) {
      let name = `${t.name ?? ""} (${t.cadence ?? ""})`;
      let status = cell("kept", "good");
      if (t.status === "dropped") [name, status] = [t.dropped ?? "", cell("dropped", "dim")];
      else kept++;
      const key = theoryKey(s.id, t.number);
      const check = checks.get(key);
      const record = records.get(key);
      const symbols = t.symbols ?? [];
      const detail: Detail = {
        title: theoryTitle(s.symbol, t),
        stocks: symbols.filter(isSymbol),
        parts: [
          { lines: [text(t.reason)] },
          { facts: theoryFacts(s.proposer, t) },
          ...(t.spec === undefined || t.spec === null ? [] : [{ heading: "SPEC", value: t.spec }]),
        ],
        after: t.status === "kept" ? recordParts(record) : [...checkParts(t, check), ...recordParts(record)],
      };
      if (t.status === "kept") {
        detail.alsoRead = [lazyOrNone(theoryCheckPath(s.id, t.number), (latest: theory.Check | null) => checkParts(t, latest ?? check))];
      }
      if ((t.evidence ?? []).length > 0) {
        detail.read = lazy(`/v1/theories/${encodeURIComponent(s.id)}`, (set: theory.Set): Part[] => [
          { heading: "EVIDENCE CITED", lines: evidenceText(t, set.evidence).map((line): NoteLine => ({ kind: "item", text: line })) },
        ]);
      }
      rows.push({
        key,
        cells: [timeCell(s.note_at, readAt), cell(s.symbol), status, theoryStageCell(t, check, record), cell(name), cell(symbols.join(" ")), cell(t.reason)],
        detail,
      });
    }
  }
  return {
    columns: [
      { id: "proposed", title: "Proposed", width: 13 },
      { id: "from", title: "From", width: 7 },
      { id: "status", title: "Status", width: 8 },
      { id: "stage", title: "Stage", width: 18 },
      { id: "theory", title: "Theory", width: 24 },
      { id: "trades", title: "Trades", width: 16, optional: true },
      { id: "why", title: "Why", optional: true },
    ],
    rows,
    empty: "No investigation has proposed a theory yet. Research asks for up to three with each write-up.",
    headLines: [[{ text: theoriesHead(kept, a.sets.length), tone: "dim" }]],
  };
}

/** theoryOutcomesHead says where the counts come from. */
export function theoryOutcomesHead(o: theory.Outcomes): string {
  const older = o.limited ? " Older investigations are left out." : "";
  return `From the latest ${plural(o.investigations, "investigation")}: ${theoryCount(o.proposed)} proposed, ${o.kept.tried} kept, ${o.not_kept} not kept when proposed and ${o.repeats} dropped as repeats.${older} A signal is what a rule's score reads; one rule can count under several. Passed and failed are forward paper trials: a pass is forward evidence on paper, not proof that a rule makes money. \`mantik theory-outcomes\` prints these counts for a research desk declaration.`;
}

const outcomesNote = "Waiting: for or in the history check. No verdict: all three check attempts failed. Check dropped: the history check dropped it. Trial aborted: an outage ended its forward trial.";

/** theoryOutcomeFacts are a row's counts as labelled lines. */
export function theoryOutcomeFacts(c: theory.OutcomeCounts): [string, string][] {
  return [
    ["Tried", String(c.tried)], ["Waiting", String(c.waiting)], ["No verdict", String(c.unchecked)], ["Check dropped", String(c.check_dropped)],
    ["Leads", String(c.leads)], ["In trial", String(c.in_trial)], ["Trial passed", String(c.trial_passed)], ["Trial failed", String(c.trial_failed)], ["Trial aborted", String(c.trial_aborted)],
  ];
}

/** theoryOutcomesPane counts how kept theories fared: one row for all kept
 * theories, then one per kind, signal and cadence. As in the terminal app,
 * the counts are text, not numbers to sort by. */
export function theoryOutcomesPane(o: theory.Outcomes): Pane {
  const rows: Row[] = [];
  const add = (by: string, value: string, c: theory.OutcomeCounts) => {
    rows.push({
      key: `${by}/${value}`,
      cells: [cell(by), cell(value), ...[c.tried, c.waiting, c.unchecked, c.check_dropped, c.leads, c.in_trial, c.trial_passed, c.trial_failed, c.trial_aborted].map((n) => cell(String(n)))],
      detail: { title: `${by}: ${value}`, parts: [{ facts: theoryOutcomeFacts(c) }, { lines: [meta(outcomesNote)] }] },
    });
  };
  if (o.kept.tried > 0) add("all", "kept", o.kept);
  for (const [by, list] of [["kind", o.kinds], ["signal", o.signals], ["cadence", o.cadences]] as const) {
    for (const r of list ?? []) add(by, r.value, r);
  }
  return {
    columns: [
      { id: "by", title: "By", width: 8 },
      { id: "value", title: "Value", width: 12 },
      { id: "tried", title: "Tried", width: 6, right: true },
      { id: "waiting", title: "Waiting", width: 8, right: true },
      { id: "no-verdict", title: "No verdict", width: 10, right: true, optional: true },
      { id: "dropped", title: "Dropped", width: 8, right: true },
      { id: "leads", title: "Leads", width: 6, right: true },
      { id: "in-trial", title: "In trial", width: 9, right: true },
      { id: "passed", title: "Passed", width: 7, right: true },
      { id: "failed", title: "Failed", width: 7, right: true },
      { id: "aborted", title: "Aborted", width: 8, right: true, optional: true },
    ],
    rows,
    empty: "No theory has been kept yet, so there is nothing to count.",
    headLines: [[{ text: theoryOutcomesHead(o), tone: "dim" }]],
  };
}
