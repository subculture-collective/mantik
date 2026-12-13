import { describe, expect, it } from "vitest";
import type { theory, theoryrecord } from "@/api/types.gen";
import type { Pane } from "@/table/pane";
import expected from "./testdata/theories-rows.json";
import inputJson from "./testdata/theories.json";
import { evidenceText, theoriesPane, theoryCheckParts, theoryOutcomeFacts, theoryOutcomesPane, theoryRecordText, theoryTitle, type TheoriesAnswer } from "./theories";

const input = inputJson as unknown as {
  sets: theory.Summary[];
  full: Record<string, theory.Set>;
  checks: theory.Check[];
  records: theoryrecord.Record[];
  outcomes: theory.Outcomes;
  empty_outcomes: theory.Outcomes;
};
const answer: TheoriesAnswer = { sets: input.sets, checks: input.checks, records: input.records };
/** Want is a detail as Go's fixture writes it: what its omitempty fields leave out is missing. */
interface Want {
  title: string;
  reason: string;
  facts: [string, string][];
  spec: string;
  evidence: string[] | null;
  check: { note?: string; facts?: [string, string][]; results: boolean; runs?: string[]; years?: string[]; scores?: string[] };
  record: { facts: [string, string][]; note: string } | null;
}
const readAt = new Date("2026-12-12T12:00:00Z");

// The rows as Go's fixture writes them: the first column of Theories is a
// time, which each side writes in its own zone.
function rows(pane: Pane, timeColumn: number) {
  return pane.rows.map((r) => ({
    key: r.key,
    cells: r.cells.map((c, i) => ({ text: i === timeColumn ? "" : c.text, tone: c.tone ?? "none", ...(c.num === undefined ? {} : { num: c.num }) })),
  }));
}

describe("theoriesPane", () => {
  const pane = theoriesPane(answer, readAt);

  it("gives the terminal app's rows, order, stages and tones", () => {
    expect(rows(pane, 0)).toEqual(expected.theories.rows);
  });

  it("says the terminal app's words above the table, which keep a lead a filter and nothing more", () => {
    expect(pane.headLines).toEqual([[{ text: expected.theories.head, tone: "dim" }]]);
    expect(expected.theories.head).toContain("A lead passed a filter and nothing more.");
  });

  it("has the terminal app's columns, with Trades and Why the ones a phone hides", () => {
    expect(pane.columns.map((c) => c.title)).toEqual(["Proposed", "From", "Status", "Stage", "Theory", "Trades", "Why"]);
    expect(pane.columns.filter((c) => c.optional).map((c) => c.id)).toEqual(["trades", "why"]);
  });

  it("names every stage the terminal app does", () => {
    const stages = pane.rows.map((r) => r.cells[3].text);
    expect(stages).toEqual(
      expect.arrayContaining([
        "waiting",
        "lead 0.97",
        "lead",
        "dropped: it never traded",
        "failed (1 of 3)",
        "failed (2 of 3)",
        "—",
        "repeat of 20261209T150000Z-LEO/1",
        "repeat",
        "no verdict: every check failed",
        "no verdict: its data",
        "in forward trial",
        "trial passed",
        "trial failed",
        "trial ended by an outage",
      ]),
    );
  });

  it("falls back to the history check when the records cannot be read", () => {
    const without = theoriesPane({ ...answer, records: [] }, readAt);
    const stage = (key: string) => without.rows.find((r) => r.key === key)!.cells[3];
    expect(stage("20261210T150000Z-LEE 6").text).toBe("waiting");
    expect(stage("20261212T041445Z-LEE 2").text).toBe("lead 0.97");
  });

  it("is waiting for every kept theory when the checks cannot be read either", () => {
    const bare = theoriesPane({ ...answer, checks: [], records: [] }, readAt);
    expect(bare.rows.filter((r) => r.cells[2].text === "kept").every((r) => r.cells[3].text === "waiting")).toBe(true);
  });

  it("keeps a theory's latest check attempt", () => {
    const row = pane.rows.find((r) => r.key === "20261211T150000Z-JOF 3")!;
    expect(row.cells[3].text).toBe("failed (2 of 3)");
  });

  it("opens each theory to the terminal app's words", () => {
    for (const s of input.sets) {
      for (const t of s.theories ?? []) {
        const key = `${s.id} ${t.number}`;
        const want = (expected.details as unknown as Record<string, Want>)[key];
        const row = pane.rows.find((r) => r.key === key)!;
        const detail = row.detail!;
        expect(detail.title).toBe(want.title);
        expect(theoryTitle(s.symbol, t)).toBe(want.title);
        expect(detail.parts[0]).toEqual({ lines: [{ kind: "text", text: want.reason }] });
        expect(detail.parts[1]).toEqual({ facts: want.facts });
        if (want.spec) expect(JSON.stringify((detail.parts[2] as { value: unknown }).value, null, 2)).toBe(want.spec);
        else expect(detail.parts).toHaveLength(2);

        const evidence = evidenceText(t, input.full[s.id]?.evidence);
        expect(evidence).toEqual(want.evidence ?? []);

        const latest = input.checks.filter((c) => c.set_id === s.id && c.number === t.number).sort((a, b) => b.attempt - a.attempt)[0];
        const check = theoryCheckParts(t, latest);
        expect({ note: check.note, facts: check.facts, results: check.results, runs: check.runs, years: check.years, scores: check.scores }).toEqual({
          note: want.check.note,
          facts: want.check.facts,
          results: want.check.results,
          runs: want.check.runs ?? [],
          years: want.check.years ?? [],
          scores: want.check.scores ?? [],
        });

        const record = input.records.find((r) => r.set_id === s.id && r.number === t.number);
        if (record) expect(theoryRecordText(record)).toEqual(want.record);
        else expect(want.record).toBeNull();
        // A kept theory reads its check when it opens; without an answer it
        // shows the list's check, as above.
        const checkParts = t.status === "kept" ? detail.alsoRead![0].toParts(null) : [];
        const headings = [...checkParts, ...(detail.after ?? [])].map((p) => p.heading).filter(Boolean);
        expect(headings.filter((h) => h === "RECORD")).toHaveLength(record ? 1 : 0);
        expect(headings[0]).toBe("HISTORY CHECK");
      }
    }
  });

  it("lays a checked theory's history check out under the terminal app's headings", () => {
    const row = pane.rows.find((r) => r.key === "20261212T041445Z-LEE 2")!;
    const check = row.detail!.alsoRead![0].toParts(null);
    expect([...check, ...row.detail!.after!].map((p) => p.heading)).toEqual(["HISTORY CHECK", "RUNS", "BASE RUN BY YEAR", "SCORES", undefined, "RECORD", undefined]);
    // The note a lead carries: a filter on history and nothing more.
    expect(check[4]).toEqual({ lines: [{ kind: "meta", text: expected.checkNote }] });
    expect(expected.checkNote).toMatch(/^A lead passed a filter on history and nothing more\./);
    expect(row.detail!.stocks).toEqual(["LEE", "JOF"]);
  });

  it("says why a theory has nothing to show under its history check", () => {
    const dropped = pane.rows.find((r) => r.key === "20261212T041445Z-LEE 4")!;
    expect(dropped.detail!.after).toEqual([{ heading: "HISTORY CHECK", lines: [{ kind: "text", text: "Not checked: the theory was dropped before the check." }] }]);
    const waiting = pane.rows.find((r) => r.key === "20261212T041445Z-LEE 1")!;
    expect(waiting.detail!.alsoRead![0].toParts(null)).toEqual([
      { heading: "HISTORY CHECK", lines: [{ kind: "text", text: "Waiting. The service checks one kept theory at a time when it runs with --theory-check." }] },
    ]);
    expect(waiting.detail!.after).toEqual([]);
  });

  it("reads a kept theory's latest check when it opens, as the terminal app does, and only a kept theory's", () => {
    const waiting = pane.rows.find((r) => r.key === "20261212T041445Z-LEE 1")!;
    const read = waiting.detail!.alsoRead![0];
    expect(read.path).toBe("/v1/theory-checks/20261212T041445Z-LEE/1");
    expect(read.orNone).toBe(true);
    // A check older than the newest 100 is missing from the list, so the
    // column says waiting, but the detail shows what the service answers.
    expect(waiting.cells[3].text).toBe("waiting");
    const older: theory.Check = { ...input.checks[0], number: 1 };
    const t = input.sets.find((s) => s.id === "20261212T041445Z-LEE")!.theories![0];
    expect(read.toParts(older)[0]).toEqual({ heading: "HISTORY CHECK", facts: theoryCheckParts(t, older).facts });
    expect(read.toParts(older)[0]).not.toEqual(read.toParts(null)[0]);
    expect(pane.rows.find((r) => r.key === "20261212T041445Z-LEE 4")!.detail!.alsoRead).toBeUndefined();
  });

  it("reads the evidence a theory cites when it opens, and says each piece in the terminal app's words", () => {
    const row = pane.rows.find((r) => r.key === "20261212T041445Z-LEE 2")!;
    const parts = row.detail!.read!.toParts(input.full["20261212T041445Z-LEE"]);
    expect(row.detail!.read!.path).toBe("/v1/theories/20261212T041445Z-LEE");
    expect(parts).toEqual([{ heading: "EVIDENCE CITED", lines: expected.details["20261212T041445Z-LEE 2"].evidence.map((text) => ({ kind: "item", text })) }]);
    // A dropped theory cites evidence too, so it reads the set as well.
    expect(pane.rows.find((r) => r.key === "20261212T041445Z-LEE 4")!.detail!.read).toBeDefined();
  });

  it("says a cited fact's ID alone when the set does not hold it", () => {
    const t = input.sets[0].theories![0];
    expect(evidenceText(t, [])).toEqual(["P1", "N2"]);
    expect(evidenceText(t, null)).toEqual(["P1", "N2"]);
  });

  it("says a passed trial is not proof that the rule makes money", () => {
    const passed = pane.rows.find((r) => r.key === "20261210T150000Z-LEE 6")!;
    const note = (passed.detail!.after!.at(-1) as { lines: { text: string }[] }).lines[0].text;
    expect(note).toMatch(/^A pass is forward evidence on paper, not proof that the rule makes money\. /);
    const lead = pane.rows.find((r) => r.key === "20261212T041445Z-LEE 2")!;
    expect((lead.detail!.after!.at(-1) as { lines: { text: string }[] }).lines[0].text).not.toMatch(/^A pass/);
  });

  it("says there are none before a theory is proposed", () => {
    const none = theoriesPane({ sets: [], checks: [], records: [] }, readAt);
    expect(none.rows).toEqual([]);
    expect(none.empty).toBe("No investigation has proposed a theory yet. Research asks for up to three with each write-up.");
    expect(none.headLines![0][0].text).toMatch(/^0 theories kept from 0 investigations\./);
  });
});

describe("theoryOutcomesPane", () => {
  const pane = theoryOutcomesPane(input.outcomes);

  it("gives one row for all kept theories, then one per kind, signal and cadence", () => {
    expect(rows(pane, -1)).toEqual(expected.outcomes.rows);
    expect(pane.rows.map((r) => r.key)).toEqual(["all/kept", "kind/expression", "kind/trend", "signal/return", "cadence/daily", "cadence/weekly"]);
  });

  it("says where the counts come from and that a pass is not proof", () => {
    expect(pane.headLines).toEqual([[{ text: expected.outcomes.head, tone: "dim" }]]);
    expect(expected.outcomes.head).toContain("Older investigations are left out.");
    expect(expected.outcomes.head).toContain("a pass is forward evidence on paper, not proof that a rule makes money");
  });

  it("has the terminal app's columns, with No verdict and Aborted the ones a phone hides", () => {
    expect(pane.columns.map((c) => c.title)).toEqual(["By", "Value", "Tried", "Waiting", "No verdict", "Dropped", "Leads", "In trial", "Passed", "Failed", "Aborted"]);
    expect(pane.columns.filter((c) => c.optional).map((c) => c.id)).toEqual(["no-verdict", "aborted"]);
    expect(pane.columns.filter((c) => c.right)).toHaveLength(9);
  });

  it("opens a row to its counts and what each word means", () => {
    for (const r of pane.rows) {
      const want = expected.outcomeDetails[r.key as keyof typeof expected.outcomeDetails];
      expect(r.detail!.title).toBe(want.title);
      expect(r.detail!.parts[0]).toEqual({ facts: want.facts });
      expect(r.detail!.parts[1]).toEqual({ lines: [{ kind: "meta", text: want.note }] });
    }
    expect(theoryOutcomeFacts(input.outcomes.kept).map(([k]) => k)).toEqual(["Tried", "Waiting", "No verdict", "Check dropped", "Leads", "In trial", "Trial passed", "Trial failed", "Trial aborted"]);
  });

  it("has no all row, and says so, when no theory was kept", () => {
    const none = theoryOutcomesPane(input.empty_outcomes);
    expect(rows(none, -1)).toEqual(expected.emptyOutcomes.rows);
    expect(none.rows).toEqual([]);
    expect(none.empty).toBe("No theory has been kept yet, so there is nothing to count.");
    expect(none.headLines![0][0].text).toBe(expected.emptyOutcomes.head);
  });
});
