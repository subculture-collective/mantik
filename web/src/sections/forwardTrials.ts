// Trading › Forward trials and Trial admissions, copied from
// forwardTrialsPane, trialNextCycle, trialAdmissionsPane and trialStandingFacts in
// internal/cli/tui_forward_trials.go. TestWebForwardTrialsFixture writes Go's
// rows for testdata/forward-trials.json to testdata/forward-trials-rows.json,
// and forwardTrials.test.ts expects the same rows here.
import type { account, forward, forwardtrial, service } from "@/api/types.gen";
import { fixed, plainText, plural, trimDecimal, usd } from "@/lib/money";
import { compareTimes } from "@/lib/time";
import { compareText, lazy, timeCell, type Cell, type Detail, type Pane, type Part, type Row, type Tone } from "@/table/pane";
import { dateTime } from "./trading-words";
import { eligibilityPath } from "./windows";

/** holdingsText lists what a sleeve holds, by stock. */
export function holdingsText(h: { [key: string]: string } | null | undefined): string {
  const stocks = Object.keys(h ?? {}).sort(compareText);
  if (stocks.length === 0) return "nothing";
  return stocks.map((s) => `${trimDecimal(h![s])} ${s}`).join(", ");
}

/** scoreText writes a history score to three places. */
export function scoreText(v: number | undefined | null): string {
  return v === undefined || v === null ? "no score" : fixed(v, 3);
}

const noRecord: account.SleeveRecord = { cycles: 0, first_cycle: "", last_cycle: "", orders: 0, open_orders: 0, fills: 0, holdings: null };
const zeroTime = Date.parse("0001-01-01T00:00:00Z");
const isZero = (iso: string) => iso === "" || Date.parse(iso) === zeroTime;

/** trialTargetText says what the sleeve's last cycle aimed for. */
export function trialTargetText(r: account.SleeveRecord): string {
  const t = r.target;
  if (!t) return "no cycle yet";
  if (t.HoldExposure) return "keep what it holds";
  const targets = t.Targets ?? [];
  if (targets.length === 0 && !t.KeepPositions) return "hold nothing";
  const parts = targets.map((w) => `${w.Asset} ${trimDecimal(w.Weight)}`);
  if (t.KeepPositions) parts.push("keep other positions");
  return parts.join(", ");
}

/** trialState is service.TrialStateWith: where a trial is in its life. */
export function trialState(t: forwardtrial.Trial, r: account.SleeveRecord, s: service.TrialStanding | undefined, at: Date): string {
  if (s?.promotion === "promoted") return "qualified";
  const ms = at.getTime();
  if (ms < Date.parse(t.window_start)) return "waiting";
  if (ms < Date.parse(t.window_end)) return "running";
  if (ms < Date.parse(t.outcome_deadline) || r.open_orders > 0 || Object.keys(r.holdings ?? {}).length > 0) return "closing";
  return "finished";
}

/** trialStateTone colours a trial's state. */
export function trialStateTone(state: string): Tone {
  switch (state) {
    case "running":
    case "qualified":
      return "good";
    case "closing":
      return "warn";
    case "finished":
    case "waiting":
      return "dim";
  }
  return "bad";
}

/** trialStandingFacts describes a trial's concluded assessment and what came
 * of it. */
export function trialStandingFacts(s: service.TrialStanding): [string, string][] {
  const out: [string, string][] = [
    ["Result", `${plainText(s.status)} (${plainText(s.reason)})`],
    ["Assessed", dateTime(s.at)],
  ];
  if (s.alpha_t && s.critical_t) {
    out.push(["Forward t", `${plainText(s.alpha_t)}, needed ${plainText(s.critical_t)} with ${plural(s.programme_total, "trial")} in the programme`]);
  }
  let promotion = "not promoted";
  if (s.promotion === "promoted") promotion = "promoted to a qualified sleeve on the trial book";
  else if (s.promotion === "demoted" || s.promotion === "retired") promotion = `${s.promotion} by a daily review`;
  out.push(["Promotion", promotion]);
  if (s.review) out.push(["Last review", `${plainText(s.review)}, ${s.reviewed_at ? dateTime(s.reviewed_at) : "—"}`]);
  return out;
}

/** trialNextCycle says what a trial's next cycle does, from its standing and
 * what its window's declaration allows now. */
export function trialNextCycle(standing: service.TrialStanding | undefined, v: forward.Eligibility): [string, string][] {
  const promotion = standing?.promotion ?? "";
  let next = "may buy or sell toward its rule";
  if (promotion === "promoted") next = "trades toward its rule as a qualified sleeve, sized from the qualified share";
  else if (promotion !== "") next = "sells everything it holds; a review withdrew its promotion";
  else if (v.exit_due || v.hold_expired) next = "sells everything it holds";
  else if (!v.entry_eligible && v.outcome_open) next = "buys nothing new; keeps what it holds until its exit";
  else if (!v.entry_eligible) next = "takes no part";
  return [
    ["Plan", next],
    ["When", "the trial collector's next weekday run, 20 minutes after the open"],
  ];
}

const facts = (pairs: [string, string][]) => Object.fromEntries(pairs);

const trialNote = "A trial trades paper money with at most 1% of the trial account. Its record is evidence for a later assessment, not proof that the rule works.";
const promotedNote = "A promoted trial trades paper money from the qualified share, up to 20% of the trial account. Its pass is forward evidence on paper, not proof that the rule makes money.";

/** forwardTrialsPane lists the trials, newest admission first. An opened
 * trial first reads its window's declaration for a "Next cycle" part, as the
 * terminal app's does. */
export function forwardTrialsPane(r: service.ForwardTrialListing, now: Date): Pane {
  const rows: Row[] = [];
  const trials = [...(r.trials ?? [])].sort((a, b) => compareTimes(b.admitted_at, a.admitted_at));
  for (const t of trials) {
    const book = r.books?.[t.book_id];
    const rec = book?.sleeves?.[t.sleeve_id] ?? noRecord;
    const standing = book?.standings?.[t.sleeve_id];
    let state = trialState(t, rec, standing, now);
    if (book?.unavailable) state = "unknown";
    const symbols = t.symbols ?? [];
    const record: [string, string][] = [
      ["Holds", holdingsText(rec.holdings)],
      ["Last target", trialTargetText(rec)],
      ["Cycles", String(rec.cycles)],
      ["Orders", `${rec.orders}, ${rec.open_orders} still open, ${plural(rec.fills, "fill")}`],
    ];
    if (rec.allocation) record.push(["Budget", `${usd(rec.allocation.Budget)} (${plainText(rec.allocation.Status)})`]);
    if (!isZero(rec.last_cycle)) record.push(["First cycle", dateTime(rec.first_cycle)], ["Last cycle", dateTime(rec.last_cycle)]);
    const unavailable = book?.unavailable;
    const title = `${plainText(t.name)} on ${symbols.join(", ")}`;
    const detail: Detail = {
      title,
      parts: [],
      read: lazy(eligibilityPath(t.declaration_id), (v: forward.Eligibility): Part[] => [{ heading: "Next cycle", facts: trialNextCycle(standing, v) }]),
      after: [
        {
          value: facts([
            ["State", state],
            ["Theory", `${plainText(t.set_id)} #${t.number}, proposed from ${plainText(t.symbol)}`],
            ["History score", scoreText(t.score)],
            ["Trial book", plainText(t.book_id)],
            ["Sleeve", plainText(t.sleeve_id)],
            ["Strategy", plainText(t.strategy_id)],
            ["Admitted", dateTime(t.admitted_at)],
            ["Opens", dateTime(t.window_start)],
            ["Ends", dateTime(t.window_end)],
            ["All sold by", dateTime(t.outcome_deadline)],
          ]),
        },
        { heading: "Forward record", value: facts(unavailable ? [["Book", `unavailable (${plainText(unavailable)})`]] : record) },
        ...(standing ? [{ heading: "Assessment", value: facts(trialStandingFacts(standing)) }] : []),
        { heading: "Records", value: facts([["Gate", plainText(t.gate_id)], ["Window", plainText(t.declaration_id)], ["Assessment plan", plainText(t.plan_id)], ["Admission run", plainText(t.run_id)]]) },
        { value: { note: standing?.promotion === "promoted" ? promotedNote : trialNote } },
      ],
    };
    rows.push({
      key: t.id,
      cells: [
        { text: plainText(t.name) },
        { text: state, tone: trialStateTone(state) },
        { text: plainText(symbols.join(" ")) },
        { text: holdingsText(rec.holdings) },
        { text: String(rec.cycles), num: rec.cycles },
        timeCell(t.window_start, now),
      ],
      detail,
    });
  }
  return {
    columns: [
      { id: "trial", title: "Trial" },
      { id: "state", title: "State", width: 9 },
      { id: "stocks", title: "Stocks", width: 18 },
      { id: "holds", title: "Holds", width: 20, optional: true },
      { id: "cycles", title: "Cycles", width: 7, right: true },
      { id: "opens", title: "Opens", width: 12, optional: true },
    ],
    rows,
    empty: "No forward trial is admitted. Admission takes history-check leads onto a trial book; see docs/reference/forward-trials.md.",
  };
}

/** decisionLine is one admission decision, as the terminal app words it. */
function decisionLine(d: forwardtrial.Decision): string {
  const score = d.score === undefined ? "" : ` (score ${scoreText(d.score)})`;
  return `${d.status} ${plainText(d.set_id)} #${d.number} on ${(d.symbols ?? []).join(", ")}${score}: ${plainText(d.reason)}`;
}

/** trialAdmissionsPane lists each admission run, as the service gives them. */
export function trialAdmissionsPane(r: service.ForwardTrialListing, now: Date): Pane {
  const rows: Row[] = [];
  for (const run of r.runs ?? []) {
    const decisions = run.decisions ?? [];
    const admitted = decisions.filter((d) => d.status === "admitted").length;
    const skipped = decisions.length - admitted;
    const symbols = run.symbols ?? [];
    const num = (n: number): Cell => ({ text: String(n), num: n });
    rows.push({
      key: run.id,
      cells: [timeCell(run.at, now), { text: plainText(run.book_id) }, num(admitted), num(skipped), num(run.running), num(symbols.length)],
      detail: {
        title: `Admission run ${plainText(run.id)}`,
        parts: [
          {
            value: facts([
              ["Book", plainText(run.book_id)],
              ["Ran", dateTime(run.at)],
              ["Windows open", dateTime(run.window_start)],
              ["Leads waiting", String(run.leads)],
              ["Trials running after", String(run.running)],
              ["Book's stocks", symbols.join(" ")],
            ]),
          },
          { heading: "Decisions", value: decisions.length > 0 ? decisions.map(decisionLine) : "No new decision: every lead's last recorded decision still stands." },
        ],
      },
    });
  }
  return {
    columns: [
      { id: "run", title: "Run", width: 13 },
      { id: "book", title: "Book", width: 16, optional: true },
      { id: "admitted", title: "Admitted", width: 9, right: true },
      { id: "skipped", title: "Skipped", width: 8, right: true },
      { id: "running", title: "Running", width: 8, right: true },
      { id: "stocks", title: "Stocks", width: 7, right: true },
    ],
    rows,
    empty: "Admission has not run. It runs once a weekday before the trial collector.",
  };
}
