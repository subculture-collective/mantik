import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ForwardTrialsSection } from "./ForwardTrials";
import { DecisionsSection, IdeasSection, WindowsSection } from "./Trading";
import trials from "./testdata/forward-trials.json";
import rows from "./testdata/forward-trials-rows.json";
import expected from "./testdata/trading.json";
import input from "./testdata/trading-input.json";

const ok = (body: unknown) => new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } });
const status = (code: number, body: unknown = {}) => new Response(JSON.stringify(body), { status: code });

function renderSection(Section: typeof DecisionsSection, row?: string) {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Section everySeconds={60} view={{ row }} setView={() => {}} />
    </QueryClientProvider>,
  );
}

// A fact's text, by its label, inside an opened row.
const fact = (detail: HTMLElement, label: string) => within(detail).getByText(label).nextElementSibling?.textContent;

describe("Trading sections", () => {
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("Windows reads /v1/trading-records and lists each window", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(input.now));
    vi.stubGlobal("fetch", vi.fn(async () => ok(input.records)));
    renderSection(WindowsSection);
    expect(await screen.findByText("rehearsal-window-3")).toBeTruthy();
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe("/v1/trading-records");
    expect(screen.getByText("6 rows")).toBeTruthy();
    expect(screen.getByText("closing its holdings")).toBeTruthy();
  });

  it("Windows asks the service whether an opened window may buy now, above its dates", async () => {
    const answer = expected.eligibility.find((c) => c.eligibility.declaration_id === "holding")!.eligibility;
    vi.stubGlobal("fetch", vi.fn(async (path: string) => ok(path === "/v1/trading-records" ? input.records : answer)));
    renderSection(WindowsSection, "window-open");
    const detail = await screen.findByRole("region", { name: "window-open" });
    await within(detail).findByText("May buy now");
    expect(vi.mocked(fetch).mock.calls.map((c) => c[0])).toContain("/v1/forward-declarations/window-open/eligibility");
    expect([fact(detail, "May buy now"), fact(detail, "Results are open"), fact(detail, "Must sell now")]).toEqual(["no", "yes", "no"]);
    const labels = within(detail).getAllByText(/^(May buy now|opens)$/).map((e) => e.textContent);
    expect(labels).toEqual(["May buy now", "opens"]);
  });

  it("Windows still shows the window when the service cannot say", async () => {
    vi.stubGlobal("fetch", vi.fn(async (path: string) => (path === "/v1/trading-records" ? ok(input.records) : status(500, { error: "the test refuses" }))));
    renderSection(WindowsSection, "window-open");
    const detail = await screen.findByRole("region", { name: "window-open" });
    expect(await within(detail).findByText("The Mantik service said: the test refuses")).toBeTruthy();
    expect(fact(detail, "paper book")).toBe("book-1");
  });

  it("Forward trials reads an opened trial's next cycle from its window", async () => {
    const answer = rows.next.find((c) => c.promotion === "" && c.eligibility.declaration_id === "exit-due")!.eligibility;
    vi.stubGlobal("fetch", vi.fn(async (path: string) => ok(path === "/v1/forward-trials" ? trials : answer)));
    renderSection(ForwardTrialsSection, "t-run");
    const detail = await screen.findByRole("region", { name: "Dip buyer on AAPL, MSFT" });
    await within(detail).findByText("Plan");
    expect(vi.mocked(fetch).mock.calls.map((c) => c[0])).toContain("/v1/forward-declarations/decl-t-run/eligibility");
    expect(fact(detail, "Plan")).toBe("sells everything it holds");
    expect(within(detail).getByRole("heading", { name: /next cycle/i })).toBeTruthy();
  });

  it("Ideas reads mantik web's /api/ideas", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(input.ideas)));
    renderSection(IdeasSection);
    expect(await screen.findByText("not-yet")).toBeTruthy();
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe("/api/ideas");
  });

  it("Decisions joins the three lists and skips one the service does not offer", async () => {
    const answers = input.decisions.all;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (path: string) => {
        if (path === "/v1/paper-outcomes") return status(404);
        return ok(path === "/v1/paper-decisions" ? answers[0] : answers[2]);
      }),
    );
    renderSection(DecisionsSection);
    expect(await screen.findByText("dec-1")).toBeTruthy();
    expect(screen.getByText("attr-1")).toBeTruthy();
    expect(screen.queryByText("out-1")).toBeNull();
    expect(vi.mocked(fetch).mock.calls.map((c) => c[0]).sort()).toEqual(["/v1/paper-attribution", "/v1/paper-decisions", "/v1/paper-outcomes"]);
  });

  it("Decisions shows a failed list as an error, not as a shorter table", async () => {
    vi.stubGlobal("fetch", vi.fn(async (path: string) => (path === "/v1/paper-outcomes" ? status(502, { error: "cannot reach the Mantik service", code: "service_unreachable" }) : ok({}))));
    renderSection(DecisionsSection);
    expect(await screen.findByText("The Mantik service cannot be reached.")).toBeTruthy();
    await waitFor(() => expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy());
  });
});
