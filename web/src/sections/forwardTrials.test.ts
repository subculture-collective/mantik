import { describe, expect, it } from "vitest";
import type { forward, service } from "@/api/types.gen";
import { fixed, plainText, trimDecimal, usd } from "@/lib/money";
import { forwardTrialsPane, holdingsText, kalshiDollars, scoreText, trialAdmissionsPane, trialNextCycle, trialStandingFacts } from "./forwardTrials";
import { dateTime } from "./trading-words";
import expected from "./testdata/forward-trials-rows.json";
import listingJson from "./testdata/forward-trials.json";

const listing: service.ForwardTrialListing = listingJson;
const now = new Date(expected.now);

// The rows as Go's fixture writes them: times are left out, because each side
// writes them in its own zone.
function rows(pane: { rows: { key: string; cells: { text: string; tone?: string; num?: number }[] }[] }, timeColumn: number) {
  return pane.rows.map((r) => ({
    key: r.key,
    cells: r.cells.map((c, i) => ({ text: i === timeColumn ? "" : c.text, tone: c.tone ?? "none", ...(c.num === undefined ? {} : { num: c.num }) })),
  }));
}

describe("forwardTrialsPane", () => {
  it("gives the terminal app's rows, order, states and tones", () => {
    expect(rows(forwardTrialsPane(listing, now), 5)).toEqual(expected.trials);
  });

  it("has the terminal app's columns, with Holds and Opens the ones a phone hides", () => {
    const pane = forwardTrialsPane(listing, now);
    expect(pane.columns.map((c) => c.title)).toEqual(["Trial", "State", "Stocks", "Holds", "Cycles", "Opens"]);
    expect(pane.columns.filter((c) => c.optional).map((c) => c.id)).toEqual(["holds", "opens"]);
    expect(pane.columns.find((c) => c.id === "cycles")?.right).toBe(true);
  });

  it("opens a trial to its theory, window, forward record, assessment and records", () => {
    const pane = forwardTrialsPane(listing, now);
    const run = pane.rows.find((r) => r.key === "t-run")!.detail!;
    expect(run.title).toBe("Dip buyer on AAPL, MSFT");
    expect(run.after!.map((p) => p.heading)).toEqual([undefined, "Forward record", "Records", undefined]);
    expect(run.after![0].value).toMatchObject({
      State: "running",
      Theory: "set-t-run #2, proposed from AAPL",
      "History score": "0.062", // exactly halfway: Go rounds to even where toFixed rounds up
      "Trial book": "trial-book",
      Sleeve: "s-run",
      Strategy: "strat-t-run",
    });
    expect(run.after![1].value).toEqual({
      Holds: "3.5 AAPL, 1 MSFT",
      "Last target": "AAPL 0.5, MSFT 0.5",
      Cycles: "4",
      Orders: "6, 1 still open, 5 fills",
      Budget: "$1,000.00 (funded)",
      "First cycle": expect.stringMatching(/^\d+ \w{3} \d{4} \d\d:\d\d$/),
      "Last cycle": expect.stringMatching(/^\d+ \w{3} \d{4} \d\d:\d\d$/),
    });
    expect(run.after![2].value).toEqual({ Gate: "gate-t-run", Window: "decl-t-run", "Assessment plan": "plan-t-run", "Admission run": "ftr-2026-12-13-aaaaaaaaaaaa" });
    expect(run.after![3].value).toEqual({ note: expect.stringContaining("at most 1% of the trial account") });
  });

  it("first reads the trial's window for its next cycle, as the terminal app does", () => {
    const run = forwardTrialsPane(listing, now).rows.find((r) => r.key === "t-run")!.detail!;
    expect(run.parts).toEqual([]);
    expect(run.read?.path).toBe("/v1/forward-declarations/decl-t-run/eligibility");
    const open = expected.next[0].eligibility as forward.Eligibility;
    expect(run.read?.toParts(open)).toEqual([{ heading: "Next cycle", facts: [["Plan", "may buy or sell toward its rule"], ["When", "the trial collector's next weekday run, 20 minutes after the open"]] }]);
    const promoted = forwardTrialsPane(listing, now).rows.find((r) => r.key === "t-qual")!.detail!;
    expect(promoted.read?.toParts(open)).toEqual([{ heading: "Next cycle", facts: [["Plan", "trades toward its rule as a qualified sleeve, sized from the qualified share"], expect.anything()] }]);
  });

  it("says what the next cycle does for each standing and eligibility, as Go does", () => {
    for (const c of expected.next) {
      const standing = c.promotion === "" ? undefined : ({ promotion: c.promotion } as service.TrialStanding);
      expect(trialNextCycle(standing, c.eligibility as forward.Eligibility), `${c.promotion} ${c.eligibility.declaration_id}`).toEqual(c.facts);
    }
    expect(expected.next).toHaveLength(18);
  });

  it("adds the assessment of a trial that concluded, and the promoted note", () => {
    const pane = forwardTrialsPane(listing, now);
    const failed = pane.rows.find((r) => r.key === "t-fin")!.detail!;
    expect(failed.after!.map((p) => p.heading)).toContain("Assessment");
    expect(failed.after!.find((p) => p.heading === "Assessment")?.value).toMatchObject({
      Result: "failed (forward t below the level)",
      "Forward t": "0.8, needed 2.9 with 5 trials in the programme",
      Promotion: "not promoted",
    });
    const promoted = pane.rows.find((r) => r.key === "t-qual")!.detail!;
    expect(promoted.after!.find((p) => p.heading === "Assessment")?.value).toMatchObject({ Promotion: "promoted to a qualified sleeve on the trial book" });
    expect(promoted.after!.at(-1)?.value).toEqual({ note: expect.stringContaining("up to 20% of the trial account") });
    expect(promoted.after![0].value).toMatchObject({ "History score": "3.142", Strategy: "strat-t-qual" });
    const waiting = pane.rows.find((r) => r.key === "t-wait")!.detail!;
    expect(waiting.after![0].value).toMatchObject({ "History score": "no score" });
    expect(waiting.after![1].value).toMatchObject({ "Last target": "no cycle yet", Orders: "0, 0 still open, 0 fills" });
    expect(waiting.after![1].value).not.toHaveProperty("First cycle");
  });

  it("says a book it could not read is unavailable", () => {
    const unknown = forwardTrialsPane(listing, now).rows.find((r) => r.key === "t-unknown")!.detail!;
    expect(unknown.after![1]).toEqual({ heading: "Forward record", value: { Book: "unavailable (book_unreadable)" } });
  });

  it("words what the last cycle aimed for", () => {
    const targets = forwardTrialsPane(listing, now);
    const target = (key: string) => (targets.rows.find((r) => r.key === key)!.detail!.after![1].value as Record<string, string>)["Last target"];
    expect(target("t-close")).toBe("keep what it holds");
    expect(target("t-open-orders")).toBe("hold nothing");
    expect(target("t-qual")).toBe("SPY 1, keep other positions");
  });

  it("reads a listing without trials or books", () => {
    const empty: service.ForwardTrialListing = { trials: null, runs: null, decisions: null, books: null, kalshi_trials: null, kalshi_standings: null, programme: { rule: "", total: 0, stock: 0, kalshi: 0 } };
    expect(forwardTrialsPane(empty, now).rows).toEqual([]);
    expect(forwardTrialsPane(empty, now).empty).toMatch(/^No forward trial is admitted\./);
  });

  it("writes the opening time as a clock today and a date otherwise, with its time to sort by", () => {
    const wait = forwardTrialsPane(listing, now).rows.find((r) => r.key === "t-wait")!;
    expect(wait.cells[5].tone).toBe("dim");
    expect(wait.cells[5].text).toMatch(/^\d+ \w{3} \d\d:\d\d$/);
    expect(wait.cells[5].num).toBe(Math.floor(Date.parse(listing.trials![0].window_start) / 1000));
  });
});

describe("trialAdmissionsPane", () => {
  it("gives the terminal app's rows, with the runs in the service's order", () => {
    expect(rows(trialAdmissionsPane(listing, now), 0)).toEqual(expected.admissions);
  });

  it("has the terminal app's columns", () => {
    const pane = trialAdmissionsPane(listing, now);
    expect(pane.columns.map((c) => c.title)).toEqual(["Run", "Book", "Admitted", "Skipped", "Running", "Stocks"]);
    expect(pane.columns.filter((c) => c.optional).map((c) => c.id)).toEqual(["book"]);
  });

  it("opens a run to its facts and each decision", () => {
    const pane = trialAdmissionsPane(listing, now);
    const run = pane.rows[0].detail!;
    expect(run.title).toBe("Admission run ftr-2026-12-13-aaaaaaaaaaaa");
    expect(run.parts[0].value).toMatchObject({ Book: "trial-book", "Leads waiting": "3", "Trials running after": "2", "Book's stocks": "AAPL MSFT NVDA" });
    expect(run.parts[1]).toEqual({
      heading: "Decisions",
      value: [
        "admitted set-t-wait #2 on NVDA (score 2.500): highest-ranked waiting lead",
        "skipped set-other #1 on AMZN: no room for 1 more stock",
        "skipped set-third #3 on GOOG, META (score 0.062): book at 8 running trials",
      ],
    });
  });

  it("says when a run made no new decision", () => {
    const quiet = trialAdmissionsPane(listing, now).rows[1].detail!;
    expect(quiet.parts[1].value).toBe("No new decision: every lead's last recorded decision still stands.");
    expect(quiet.parts[0].value).toMatchObject({ "Book's stocks": "" });
  });

  it("says admission has not run when there are no runs", () => {
    const pane = trialAdmissionsPane({ ...listing, runs: null }, now);
    expect(pane.rows).toEqual([]);
    expect(pane.empty).toBe("Admission has not run. It runs once a weekday before the trial collector.");
  });
});

describe("text helpers", () => {
  it("rounds as Go's FormatFloat does", () => {
    expect(fixed(0.0625, 3)).toBe("0.062");
    expect(fixed(0.1875, 3)).toBe("0.188");
    expect(fixed(-0.0625, 3)).toBe("-0.062");
    expect(fixed(2.4375, 3)).toBe("2.438");
    expect(fixed(2.5, 0)).toBe("2");
    expect(fixed(3.5, 0)).toBe("4");
    expect(fixed(1.0005, 3)).toBe((1.0005).toFixed(3));
    expect(scoreText(undefined)).toBe("no score");
    expect(scoreText(-0.25)).toBe("-0.250");
  });

  it("drops the zeros a stored decimal ends with", () => {
    expect(trimDecimal("3.50")).toBe("3.5");
    expect(trimDecimal("10.0")).toBe("10");
    expect(trimDecimal("0.000")).toBe("0");
    expect(trimDecimal("100")).toBe("100");
  });

  it("writes dollars and cents, rounding half away from zero", () => {
    expect(usd("1000")).toBe("$1,000.00");
    expect(usd("1234567.891")).toBe("$1,234,567.89");
    expect(usd("0.005")).toBe("$0.01");
    expect(usd("-12.5")).toBe("-$12.50");
    expect(usd("-0.001")).toBe("-$0.00");
    expect(usd("")).toBe("-");
    expect(usd("n/a")).toBe("-");
  });

  it("lists holdings by stock", () => {
    expect(holdingsText({ MSFT: "1.0", AAPL: "3.50" })).toBe("3.5 AAPL, 1 MSFT");
    expect(holdingsText({})).toBe("nothing");
    expect(holdingsText(null)).toBe("nothing");
  });

  it("cleans text as the terminal app does", () => {
    expect(plainText("  Dip\tbuyer\n")).toBe("Dip buyer");
    expect(plainText("a\u0007b\u200bc")).toBe("abc");
  });

  it("writes a time to the minute", () => {
    expect(dateTime("2026-12-14T15:04:59Z")).toMatch(/^1[45] Dec 2026 \d\d:04$/);
  });

  it("describes a withdrawn promotion and a review", () => {
    const s: service.TrialStanding = { status: "passed", reason: "ok", at: "2026-12-14T15:00:00Z", programme_total: 1, promotion: "demoted", review: "cut", reviewed_at: "2026-12-14T16:00:00Z" };
    const facts = Object.fromEntries(trialStandingFacts(s));
    expect(facts.Promotion).toBe("demoted by a daily review");
    expect(facts["Last review"]).toMatch(/^cut, /);
    expect(facts).not.toHaveProperty("Forward t");
  });
});

describe("Kalshi trials in Forward trials", () => {
  it("opens a concluded Kalshi trial to its assessment and promotion", () => {
    const detail = forwardTrialsPane(listing, now).rows.find((r) => r.key === "kft-cccccccccccccccc")!.detail!;
    expect(detail.title).toBe("kalshi-bucket-arb-v1 on Kalshi");
    expect(detail.after!.map((p) => p.heading)).toEqual([undefined, "Assessment", undefined]);
    expect(detail.after![0].value).toMatchObject({ State: "qualified", Venue: "Kalshi", Series: "KXINX", Budget: "$1000.00", Sleeve: "trial-cccccccccccccccc" });
    expect(detail.after![1].value).toMatchObject({
      Result: "passed (passed)",
      Events: "0 settled with a fill, at least 60 needed; 1 unsettled",
      "Mean return": "4.2% of what was at risk, per event",
      "Event t": "2.500, needed 2.326 with 5 trials in the programme",
      Drawdown: "12.5%, at most 30.0%",
      "Net after fees": "$81.50, fees $12.34",
      "Cycled sessions": "124 of 126",
      "Brier (diagnostic)": "market 0.210 over 70 markets; forecast 0.180 against the market's 0.210 over 40 markets",
      Promotion: "promoted to promoted-cccccccccccccccc in the qualified share",
      "Last review": "hold: no_threshold_crossed, 2026-12-14",
    });
    expect(detail.after![2].value).toEqual({ note: expect.stringContaining("qualified share") });
  });

  it("writes microdollars as the terminal app does", () => {
    expect(kalshiDollars(1_000_000_000)).toBe("$1000.00");
    expect(kalshiDollars(-12_345)).toBe("-$0.012345");
    expect(kalshiDollars(0)).toBe("$0.00");
  });
});
