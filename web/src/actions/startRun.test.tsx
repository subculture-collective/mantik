// Runs › Start a run, and the investigate keys, in the whole app: the list,
// Enter, the form, the job it posts and the reload when it ends.
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import type { Job } from "@/jobs/api";
import { makeRouter } from "@/router";
import scan from "@/sections/testdata/market-scan.json";
import fixture from "@/sections/testdata/runs.json";
import { sectionActions } from "./registry";
import type { ActionContext, Form } from "./types";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const done = (id: number, title: string): Job => ({ id, title, command: `mantik ${title}`, state: "done", started: "2026-12-13T10:00:00Z", ended: "2026-12-13T10:00:02Z" });
const note = { investigations: [{ name: "n-1", at: "2026-12-12T14:30:00Z", symbol: "NVDA", stock: "NVIDIA", facts: 4, found: "It rose." }] };

let posted: string[] = [];
let reads: string[] = [];
let handler: (path: string, init?: RequestInit) => Response | undefined = () => undefined;

function renderAt(url: string) {
  const router = makeRouter(createMemoryHistory({ initialEntries: [url] }));
  render(<App router={router} queryClient={new QueryClient()} />);
  return router;
}

const press = (key: string) => fireEvent.keyDown(document.activeElement ?? document.body, { key });
const notice = () => screen.getByRole("status").textContent;

beforeEach(() => {
  posted = [];
  reads = [];
  handler = () => undefined;
  vi.spyOn(window, "scrollTo").mockImplementation(() => {});
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, init?: RequestInit) => {
      if (init?.method === "POST") posted.push(`${path} ${String(init.body)}`);
      else reads.push(path);
      const mine = handler(path, init);
      if (mine) return mine;
      if (path === "/api/jobs" && init?.method === "POST") return json(done(5, "Researching what is due"), 201);
      if (path === "/api/jobs") return json({ jobs: [] });
      if (path.startsWith("/api/jobs/")) return json({ ...done(5, "Researching what is due"), lines: ["a", "b"] });
      if (path === "/api/investigations") return json(note);
      if (path === "/v1/market/scan") return json(scan);
      return json({ error: "there is no such route", code: "not_found" }, 404);
    }),
  );
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Runs › Start a run", () => {
  it("lists the terminal app's runs and what each does", async () => {
    renderAt("/runs/start");
    await screen.findByText("Investigate a stock");
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent).slice(0, 2)).toEqual(["Run", "What it does"]);
    const rows = screen.getAllByRole("row").slice(1);
    expect(rows.map((r) => within(r).getAllByRole("cell").slice(0, 2).map((c) => c.textContent))).toEqual(fixture.map((r) => [r.title, r.about]));
  });

  it("starts the run under the cursor on Enter, and reads what it changed when it ends", async () => {
    renderAt("/runs/start?row=Research%20what%20is%20due");
    await screen.findByRole("region", { name: "Research what is due" });
    press("Enter");
    await waitFor(() => expect(posted).toEqual(['/api/jobs {"kind":"research"}']));
    await waitFor(() => expect(notice()).toBe("Researching what is due is done."));
    expect(reads).toContain("/api/jobs/5");
  });

  it("opens the investigation form for Investigate a stock", async () => {
    renderAt("/runs/start?row=Investigate%20a%20stock");
    await screen.findByRole("region", { name: "Investigate a stock" });
    press("Enter");
    const form = await screen.findByRole("dialog", { name: "Investigate a stock" });
    expect((within(form).getByLabelText("Stock") as HTMLInputElement).value).toBe("");
    expect(within(form).getByText(/40 model calls a day/)).toBeTruthy();
  });

  it("warns that there is no paper book instead of writing a brief", async () => {
    handler = (path, init) => (path === "/api/jobs" && init?.method === "POST" ? json({ error: "There is no paper book yet.", code: "no_book" }, 400) : undefined);
    renderAt("/runs/start?row=Write%20today's%20brief");
    await screen.findByRole("region", { name: "Write today's brief" });
    press("Enter");
    await waitFor(() => expect(notice()).toBe("There is no paper book yet."));
    expect(screen.getByRole("status").className).toContain("text-tone-warn");
    expect(posted).toEqual(['/api/jobs {"kind":"daily-brief"}']);
  });

  it("runs another section's key: Follow a Bluesky account opens Social › Accounts' form", async () => {
    renderAt("/runs/start?row=Follow%20a%20Bluesky%20account");
    await screen.findByRole("region", { name: "Follow a Bluesky account" });
    press("Enter");
    await screen.findByRole("dialog", { name: "Follow a Bluesky account" });
    expect(posted).toEqual([]);
  });
});

describe("the key i", () => {
  const scrollIntoView = Element.prototype.scrollIntoView;
  beforeAll(() => {
    Element.prototype.scrollIntoView = () => {}; // cmdk keeps the chosen item in sight; jsdom does not scroll
  });
  afterAll(() => {
    Element.prototype.scrollIntoView = scrollIntoView;
  });

  async function fill(form: HTMLElement, values: Record<string, string>) {
    for (const [label, value] of Object.entries(values)) fireEvent.change(within(form).getByLabelText(label), { target: { value } });
    fireEvent.submit(within(form).getByLabelText("Stock").closest("form")!);
  }

  it("works from any section: it asks for the stock, an optional question and the writer", async () => {
    renderAt("/runs/jobs");
    await screen.findByText("Nothing has been started from the web app yet.");
    press("i");
    const form = await screen.findByRole("dialog", { name: "Investigate a stock" });
    const writer = within(form).getByLabelText("Written up by") as HTMLSelectElement;
    expect([...writer.options].map((o) => o.value)).toEqual(["claude", "codex", "nobody"]);
    expect(writer.value).toBe("claude");
    await fill(form, { Stock: "nvda", "Question (optional)": "why did it fall?", "Written up by": "nobody" });
    await waitFor(() => expect(posted).toEqual(['/api/jobs {"kind":"investigate","symbol":"NVDA","question":"why did it fall?","writer":"none"}']));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("keeps the form open and says why when the stock is not one symbol", async () => {
    renderAt("/runs/jobs");
    await screen.findByText("Nothing has been started from the web app yet.");
    press("i");
    const form = await screen.findByRole("dialog", { name: "Investigate a stock" });
    await fill(form, { Stock: "AAPL MSFT" });
    expect((await within(form).findByRole("alert")).textContent).toBe("Type one stock symbol, for example AAPL.");
    expect(posted).toEqual([]);
  });

  it("shows the server's refusal in the form", async () => {
    handler = (path, init) => (path === "/api/jobs" && init?.method === "POST" ? json({ error: "the question is too long", code: "bad_question" }, 400) : undefined);
    renderAt("/runs/jobs");
    await screen.findByText("Nothing has been started from the web app yet.");
    press("i");
    const form = await screen.findByRole("dialog", { name: "Investigate a stock" });
    await fill(form, { Stock: "AAPL" });
    expect((await within(form).findByRole("alert")).textContent).toBe("The question is too long.");
  });

  it("asks a market scan row's own question about its stock", async () => {
    renderAt("/stocks/scan?row=a-1");
    await screen.findByRole("region", { name: /ACHR/ });
    press("i");
    const form = await screen.findByRole("dialog", { name: "Investigate a stock" });
    expect((within(form).getByLabelText("Stock") as HTMLInputElement).value).toBe("ACHR");
    expect((within(form).getByLabelText("Question (optional)") as HTMLInputElement).value).toBe("Up 18.80% on 3.5× its usual volume What explains that?");
  });

  it("is in the palette as the run to start, wherever the app is", async () => {
    const router = renderAt("/runs/jobs");
    await screen.findByText("Nothing has been started from the web app yet.");
    press(":");
    const palette = await screen.findByRole("dialog", { name: "What do you want to do?" });
    fireEvent.change(within(palette).getByRole("combobox"), { target: { value: "Investigate a stock" } });
    const option = within(palette).getAllByRole("option")[0];
    expect(option.textContent).toContain("start");
    fireEvent.click(option);
    await screen.findByRole("dialog", { name: "Investigate a stock" });
    expect(router.state.location.pathname).toBe("/runs/jobs");
  });
});

describe("Research › Notes n", () => {
  it("starts a new investigation and reads the notes again when it ends", async () => {
    renderAt("/research/notes");
    await screen.findByText("NVDA");
    expect(reads.filter((p) => p === "/api/investigations")).toHaveLength(1);
    press("n");
    const form = await screen.findByRole("dialog", { name: "Investigate a stock" });
    fireEvent.change(within(form).getByLabelText("Stock"), { target: { value: "NVDA" } });
    fireEvent.submit(within(form).getByLabelText("Stock").closest("form")!);
    await waitFor(() => expect(posted).toEqual(['/api/jobs {"kind":"investigate","symbol":"NVDA","writer":"claude"}']));
    await waitFor(() => expect(reads.filter((p) => p === "/api/investigations").length).toBeGreaterThan(1));
  });

  it("is the first of the terminal app's two keys here", () => {
    expect(sectionActions["research/notes"].map((a) => [a.key, a.label])).toEqual([
      ["n", "new investigation"],
      ["o", "open the stock"],
    ]);
  });
});

describe("investigate on Social › Posts", () => {
  const run = (row: { detail?: { stocks?: string[] } } | undefined) => {
    const ctx = { row, say: vi.fn(), form: vi.fn(), go: vi.fn(), ask: vi.fn(), openRecords: vi.fn(), startJob: vi.fn() } as unknown as ActionContext;
    void sectionActions["social/posts"][0].run(ctx);
    return vi.mocked(ctx.form).mock.calls[0][0] as Form;
  };

  it("is the terminal app's key and label", () => {
    expect(sectionActions["social/posts"].map((a) => [a.key, a.label, a.needsRow])).toEqual([
      ["i", "investigate its stock", false],
      ["o", "open its stock", true],
    ]);
  });

  it("asks about the post's first stock, or none", () => {
    expect(run({ detail: { stocks: ["NVDA", "AAPL"] } }).fields[0].value).toBe("NVDA");
    expect(run({ detail: { stocks: [] } }).fields[0].value).toBe("");
    expect(run(undefined).fields[0].value).toBe("");
  });
});
