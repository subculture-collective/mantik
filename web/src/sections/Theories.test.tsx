import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { makeRouter } from "@/router";
import input from "./testdata/theories.json";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

/** serve answers each path from a table; a path it does not list is a 404. */
function serve(answers: Record<string, unknown>) {
  return vi.fn(async (url: string) => (url in answers ? json(answers[url]) : json({ error: "not here" }, 404)));
}

const paths = () => vi.mocked(fetch).mock.calls.map((c) => c[0]);

function open(path: string) {
  const router = makeRouter(createMemoryHistory({ initialEntries: [path] }));
  render(<App router={router} queryClient={new QueryClient()} />);
  return router;
}

const answers = {
  "/v1/theories": { sets: input.sets },
  "/v1/theory-checks": { checks: input.checks },
  "/v1/theory-records": { records: input.records },
  "/v1/theory-outcomes": input.outcomes,
  "/v1/theories/20261212T041445Z-LEE": input.full["20261212T041445Z-LEE"],
};

describe("Research › Theories and Theory outcomes", () => {
  beforeEach(() => vi.spyOn(window, "scrollTo").mockImplementation(() => {}));
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("Theories reads the sets, the checks and the records, and shows the Stage column", async () => {
    vi.stubGlobal("fetch", serve(answers));
    open("/research/theories");
    expect(await screen.findByText("lead_rule (daily)")).toBeTruthy();
    expect(paths()).toEqual(["/v1/theories", "/v1/theory-checks", "/v1/theory-records"]);
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Proposed", "From", "Status", "Stage", "Theory", "Trades", "Why"]);
    const lead = screen.getByText("lead_rule (daily)").closest("tr")!;
    expect(within(lead).getByText("lead 0.97").className).toContain("text-tone-good");
    const dropped = screen.getByText("dropped: it never traded");
    expect(dropped.className).toContain("text-tone-dim");
    expect(within(screen.getByText("no_verdict (weekly)").closest("tr")!).getByText("no verdict: every check failed").className).toContain("text-tone-bad");
    expect(screen.getByText("18 rows")).toBeTruthy();
    expect(screen.getByText(/A lead passed a filter and nothing more\./)).toBeTruthy();
  });

  it("Theories still shows the sets, every kept one waiting, when the checks and records cannot be read", async () => {
    vi.stubGlobal("fetch", serve({ "/v1/theories": answers["/v1/theories"] }));
    open("/research/theories");
    expect(await screen.findByText("lead_rule (daily)")).toBeTruthy();
    expect(within(screen.getByText("lead_rule (daily)").closest("tr")!).getByText("waiting")).toBeTruthy();
    expect(screen.queryByText(/not here/)).toBeNull();
  });

  it("Theories fails when the sets cannot be read", async () => {
    vi.stubGlobal("fetch", serve({}));
    open("/research/theories");
    expect(await screen.findByText("The Mantik service said: not here")).toBeTruthy();
  });

  it("Theories opens a theory to its reason, spec, evidence, history check and record, in that order", async () => {
    vi.stubGlobal("fetch", serve(answers));
    open("/research/theories?row=20261212T041445Z-LEE%202");
    const detail = await screen.findByRole("region", { name: "Theory 2 from LEE: lead_rule" });
    await within(detail).findByText("EVIDENCE CITED");
    await within(detail).findByText("HISTORY CHECK");
    expect(paths()).toContain("/v1/theories/20261212T041445Z-LEE");
    expect(paths()).toContain("/v1/theory-checks/20261212T041445Z-LEE/2");
    expect(within(detail).getByText("Insiders bought $200,000 of LEE.", { exact: false })).toBeTruthy();
    const headings = within(detail)
      .getAllByRole("heading")
      .map((h) => h.textContent);
    expect(headings).toEqual(["Theory 2 from LEE: lead_rule", "SPEC", "EVIDENCE CITED", "HISTORY CHECK", "RUNS", "BASE RUN BY YEAR", "SCORES", "RECORD"]);
    expect(within(detail).getByText("Deflated Sharpe 0.970, from 1 theory checked and a spread of 0.500")).toBeTruthy();
    // The terminal app's words: a lead is a filter on history and nothing more.
    expect(within(detail).getByText(/^A lead passed a filter on history and nothing more\./)).toBeTruthy();
    expect(within(detail).getByText("Proposed by").nextElementSibling?.textContent).toBe("claude (claude-sonnet-5-5)");
    expect(within(detail).getByRole("link", { name: "LEE" }).getAttribute("href")).toBe("/stocks/LEE");
  });

  it("Theories still shows the history check and record when the evidence cannot be read", async () => {
    const rest = Object.fromEntries(Object.entries(answers).filter(([path]) => !path.startsWith("/v1/theories/")));
    vi.stubGlobal("fetch", serve(rest)); // the set itself answers 404
    open("/research/theories?row=20261212T041445Z-LEE%202");
    const detail = await screen.findByRole("region", { name: "Theory 2 from LEE: lead_rule" });
    await within(detail).findByRole("button", { name: "Try again" });
    expect(await within(detail).findByText("HISTORY CHECK")).toBeTruthy();
    expect(within(detail).getByText("RECORD")).toBeTruthy();
  });

  it("Theories opens a kept theory to the check the service answers, even one missing from the list", async () => {
    // Theory 1 has no check in the list, as when its latest is older than
    // the newest 100, so its column says waiting.
    const older = { ...input.checks[0], number: 1, reason: "an older check" };
    vi.stubGlobal("fetch", serve({ ...answers, "/v1/theory-checks/20261212T041445Z-LEE/1": older }));
    open("/research/theories?row=20261212T041445Z-LEE%201");
    const detail = await screen.findByRole("region", { name: "Theory 1 from LEE: waiting_rule" });
    expect(await within(detail).findByText("an older check")).toBeTruthy();
    expect(paths()).toContain("/v1/theory-checks/20261212T041445Z-LEE/1");
    expect(within(detail).getByText("Outcome").nextElementSibling?.textContent).toBe("lead, score 0.971");
    expect(within(detail).queryByText(/^Waiting\./)).toBeNull();
    expect(within(screen.getByText(/^waiting_rule \(/).closest("tr")!).getByText("waiting")).toBeTruthy();
  });

  it("Theories shows the list's check when the service has none for the theory", async () => {
    vi.stubGlobal("fetch", serve(answers)); // the single check answers 404
    open("/research/theories?row=20261212T041445Z-LEE%201");
    const detail = await screen.findByRole("region", { name: "Theory 1 from LEE: waiting_rule" });
    expect(await within(detail).findByText(/^Waiting\. The service checks one kept theory at a time/)).toBeTruthy();
    expect(within(detail).queryByRole("button", { name: "Try again" })).toBeNull();
  });

  it("Theories says why a kept theory's check cannot be read, and still shows its evidence and record", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url === "/v1/theory-checks/20261212T041445Z-LEE/2") return json({ error: "the store is down" }, 500);
        return url in answers ? json(answers[url as keyof typeof answers]) : json({ error: "not here" }, 404);
      }),
    );
    open("/research/theories?row=20261212T041445Z-LEE%202");
    const detail = await screen.findByRole("region", { name: "Theory 2 from LEE: lead_rule" });
    expect(await within(detail).findByText("The Mantik service said: the store is down")).toBeTruthy();
    expect(within(detail).getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(within(detail).queryByText("HISTORY CHECK")).toBeNull();
    expect(await within(detail).findByText("EVIDENCE CITED")).toBeTruthy();
    expect(within(detail).getByText("RECORD")).toBeTruthy();
  });

  it("Theories says a trial that passed is forward evidence on paper, not proof", async () => {
    vi.stubGlobal("fetch", serve({ ...answers, "/v1/theories/20261210T150000Z-LEE": input.full["20261211T150000Z-JOF"] }));
    open("/research/theories?row=20261210T150000Z-LEE%206");
    const detail = await screen.findByRole("region", { name: "Theory 6 from LEE: trial_passed" });
    expect(within(detail).getByText(/^A pass is forward evidence on paper, not proof that the rule makes money\./)).toBeTruthy();
    expect(within(detail).getByText("Forward trial").nextElementSibling?.textContent).toBe("ftr-1/1 on trial-book, window 2026-12-15 to 2027-06-20, outcome by 2027-07-04");
  });

  it("Theory outcomes shows one row for all kept theories, then one per kind, signal and cadence", async () => {
    vi.stubGlobal("fetch", serve(answers));
    open("/research/theory-outcomes");
    expect(await screen.findByText("expression")).toBeTruthy();
    expect(paths()).toEqual(["/v1/theory-outcomes"]);
    expect(screen.getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("cell").slice(0, 3).map((c) => c.textContent).join(" "))).toEqual([
      "all kept 14",
      "kind expression 12",
      "kind trend 2",
      "signal return 9",
      "cadence daily 5",
      "cadence weekly 9",
    ]);
    expect(screen.getByText(/a pass is forward evidence on paper, not proof that a rule makes money/)).toBeTruthy();
  });

  it("Theory outcomes opens a row to its counts", async () => {
    vi.stubGlobal("fetch", serve(answers));
    open("/research/theory-outcomes?row=kind%2Ftrend");
    const detail = await screen.findByRole("region", { name: "kind: trend" });
    expect(within(detail).getByText("Trial passed").nextElementSibling?.textContent).toBe("2");
    await waitFor(() => expect(within(detail).getByText(/^Waiting: for or in the history check\./)).toBeTruthy());
  });

  it("Theory outcomes says there is nothing to count when no theory was kept", async () => {
    vi.stubGlobal("fetch", serve({ "/v1/theory-outcomes": input.empty_outcomes }));
    open("/research/theory-outcomes");
    expect(await screen.findByText("No theory has been kept yet, so there is nothing to count.")).toBeTruthy();
  });
});

