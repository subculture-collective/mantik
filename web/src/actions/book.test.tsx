// Portfolio › Paper book's keys against a faked mantik web: what the page
// asks, what it sends, and what it says when the book changed first.
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { forgetBook } from "@/lib/book";
import { makeRouter } from "@/router";
import input from "@/sections/testdata/portfolio-input.json";
import type { BookActions } from "./book";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const view = (id: string) => ({ ...input.views.ready, Config: { ...input.views.ready.Config, ID: id } });

const offers: BookActions = {
  book: "book-1",
  version: 7,
  actions: {
    pause_strategy: { title: "Pause a strategy", intro: "A paused strategy opens no new position. You can resume it.", strategies: ["spy-hold", "dip-buy"] },
    resume_strategy: { title: "Resume a strategy", intro: "The strategy may open new positions again.", strategies: ["old"] },
    retire_strategy: { title: "Retire a strategy", intro: "This is permanent. A retired strategy can never trade in this book again.", strategies: ["spy-hold"] },
    owner_clear_halt: { nothing: "The book is not halted." },
    deposit: { title: "Record a $500 deposit", intro: "For the deposit due on 4 Dec 2026." },
  },
};

const ask = {
  error: "A paused strategy opens no new position. You can resume it.",
  code: "confirm_required",
  title: "Pause a strategy dip-buy?",
  warning: "A paused strategy opens no new position. You can resume it.",
  terms: "Paper book book-1, after change 7. Nothing is recorded if the book changes first.",
  action_id: "web-pause-strategy-20261213t090000",
  pin: "confirm-abc",
};

/** serve fakes mantik web. jobs answers the POSTs to /api/jobs in turn; run is
 * what GET /api/jobs/7 answers. */
function serve(jobs: (() => Response)[], run?: unknown, books = ["book-1", "book-2"]) {
  const fetch = vi.fn(async (path: string, init?: RequestInit) => {
    if (path === "/api/jobs" && init?.method === "POST") {
      const next = jobs.shift();
      if (!next) throw new Error("an unexpected run");
      return next();
    }
    if (path === "/api/jobs/7") return json(run);
    if (path === "/v1/trading-records") return json({ books: books.map((ID) => ({ ID })) });
    if (path === "/api/book-actions?book=book-1") return json(offers);
    const m = /^\/v1\/capped-books\/([^/]+)\/owner-view$/.exec(path);
    if (m) return json(view(m[1]));
    throw new Error(`unexpected request ${path}`);
  });
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

/** posts are the bodies sent to /api/jobs, in order. */
const posts = () =>
  vi
    .mocked(fetch)
    .mock.calls.filter(([path, init]) => path === "/api/jobs" && init?.method === "POST")
    .map(([, init]) => JSON.parse(String(init?.body)) as unknown);
const reads = (path: string) => vi.mocked(fetch).mock.calls.filter(([p, init]) => p === path && init?.method !== "POST").length;

function renderAt(url: string) {
  const router = makeRouter(createMemoryHistory({ initialEntries: [url] }));
  render(<App router={router} queryClient={new QueryClient()} />);
  return router;
}

const press = (key: string) => fireEvent.keyDown(document.activeElement ?? document.body, { key });
const notice = () => screen.getByRole("status").textContent;

/** pause presses p, picks dip-buy and says yes to the confirmation. */
async function pause() {
  await screen.findByRole("heading", { name: "Paper book book-1" });
  press("p");
  const form = await screen.findByRole("dialog", { name: "Pause a strategy" });
  expect(within(form).getByText("A paused strategy opens no new position. You can resume it.")).toBeTruthy();
  const list = within(form).getByLabelText("Strategy") as HTMLSelectElement;
  expect([...list.options].map((o) => o.value)).toEqual(["spy-hold", "dip-buy"]);
  fireEvent.change(list, { target: { value: "dip-buy" } });
  fireEvent.click(within(form).getByRole("button", { name: "Go" }));
  const box = await screen.findByRole("alertdialog", { name: "Pause a strategy dip-buy?" });
  expect(within(box).getByText(ask.warning)).toBeTruthy();
  expect(within(box).getByText(ask.terms)).toBeTruthy();
  fireEvent.click(within(box).getByRole("button", { name: "Yes" }));
}

describe("Portfolio › Paper book's keys", () => {
  beforeEach(() => {
    vi.spyOn(window, "scrollTo").mockImplementation(() => {});
    vi.stubGlobal(
      "ResizeObserver",
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    );
  });
  afterEach(() => {
    cleanup();
    forgetBook();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("sends only the owner's choice and the version, then the pin on yes, and says when mantik web finds the book changed", async () => {
    serve([
      () => json(ask, 409),
      () => json({ error: "Paper book book-1 changed after you saw it: it is now after change 8, not 7. Nothing was recorded.", code: "book_changed" }, 409),
    ]);
    renderAt("/portfolio/book?book=book-1");
    await pause();
    await waitFor(() => expect(notice()).toBe("Paper book book-1 changed after you saw it: it is now after change 8, not 7. Nothing was recorded."));
    const sent = { kind: "book", book: "book-1", version: 7, action: "pause_strategy", strategy: "dip-buy" };
    expect(posts()).toEqual([sent, { ...sent, action_id: ask.action_id, pin: ask.pin, confirmed: true }]);
  });

  it("says the service's refusal of a stale version when the run ends, and reads the book again", async () => {
    const refusal =
      "mantik: owner service refused the action (HTTP 409): the book changed since that version, or this action ID already holds different terms; nothing was recorded. Read the book and confirm a new action";
    serve(
      [() => json(ask, 409), () => json({ id: 7, title: "Pause a strategy dip-buy", command: "mantik book", state: "running", started: "2026-12-13T09:00:00Z" }, 201)],
      { id: 7, title: "Pause a strategy dip-buy", command: "mantik book", state: "failed", started: "2026-12-13T09:00:00Z", ended: "2026-12-13T09:00:01Z", error: "exit status 1", lines: ["OWNER ACTION", refusal] },
    );
    renderAt("/portfolio/book?book=book-1");
    await pause();
    const before = reads("/v1/capped-books/book-1/owner-view");
    await waitFor(() => expect(notice()).toMatch(/^Pause a strategy dip-buy failed: owner service refused the action \(HTTP 409\): the book changed since that version, .*nothing was recorded\./));
    await waitFor(() => expect(reads("/v1/capped-books/book-1/owner-view")).toBeGreaterThan(before));
  });

  it("says when an action has nothing to act on, and sends nothing", async () => {
    serve([]);
    renderAt("/portfolio/book?book=book-1");
    await screen.findByRole("heading", { name: "Paper book book-1" });
    press("c");
    await waitFor(() => expect(notice()).toBe("The book is not halted."));
    expect(posts()).toEqual([]);
  });

  it("asks for a deposit's time and receipt, and keeps the form open with the server's reason", async () => {
    serve([() => json({ error: "write the time like 2026-12-11T15:04:05Z", code: "bad_terms" }, 400)]);
    renderAt("/portfolio/book?book=book-1");
    await screen.findByRole("heading", { name: "Paper book book-1" });
    press("d");
    const form = await screen.findByRole("dialog", { name: "Record a $500 deposit" });
    expect(within(form).getByText("For the deposit due on 4 Dec 2026.")).toBeTruthy();
    expect((within(form).getByLabelText("Received at") as HTMLInputElement).value).toMatch(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/);
    fireEvent.change(within(form).getByLabelText("Received at"), { target: { value: "yesterday" } });
    fireEvent.change(within(form).getByLabelText("Receipt"), { target: { value: "bank 1" } });
    fireEvent.click(within(form).getByRole("button", { name: "Go" }));
    expect(await within(form).findByRole("alert")).toHaveProperty("textContent", "Write the time like 2026-12-11T15:04:05Z.");
    expect(posts()).toEqual([{ kind: "book", book: "book-1", version: 7, action: "deposit", received_at: "yesterday", receipt: "bank 1" }]);
  });

  it("acts on the book last chosen when the URL names none, the book the page shows", async () => {
    serve([]);
    const router = renderAt("/portfolio/book?book=book-2");
    await screen.findByRole("heading", { name: "Paper book book-2" });
    await router.navigate({ to: "/$tab/$section", params: { tab: "portfolio", section: "book" } });
    expect(router.state.location.search).toEqual({});
    await screen.findByRole("heading", { name: "Paper book book-2" });
    press("p");
    await waitFor(() => expect(vi.mocked(fetch).mock.calls.map(([path]) => path)).toContain("/api/book-actions?book=book-2"));
    expect(reads("/api/book-actions?book=book-1")).toBe(0);
    press("n");
    await waitFor(() => expect(router.state.location.search).toEqual({ book: "book-1" }));
  });

  it("moves to the next book on n, and says when there is only one", async () => {
    serve([]);
    const router = renderAt("/portfolio/book?book=book-1");
    await screen.findByRole("heading", { name: "Paper book book-1" });
    press("n");
    await screen.findByRole("heading", { name: "Paper book book-2" });
    expect(router.state.location.search).toEqual({ book: "book-2" });
    press("n");
    await screen.findByRole("heading", { name: "Paper book book-1" });

    cleanup();
    serve([], undefined, ["book-1"]);
    renderAt("/portfolio/book");
    await screen.findByRole("heading", { name: "Paper book book-1" });
    press("n");
    await waitFor(() => expect(notice()).toBe("There is only one paper book."));
  });
});
