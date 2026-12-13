import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { overview } from "@/api/types.gen";
import { App } from "@/App";
import { forgetBook } from "@/lib/book";
import { makeRouter } from "@/router";
import fixture from "./testdata/home.json";

const cases = fixture.cases as unknown as { name: string; overview: overview.Overview }[];
const overviewOf = (name: string) => cases.find((c) => c.name === name)!.overview;

const ok = (body: unknown) => new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } });
const unreachable = () => new Response(JSON.stringify({ error: "cannot reach the Mantik service", code: "service_unreachable" }), { status: 502 });

function renderHome(url = "/") {
  const router = makeRouter(createMemoryHistory({ initialEntries: [url] }));
  const client = new QueryClient();
  render(<App router={router} queryClient={client} />);
  return { router, client };
}

const status = () => document.querySelector("[data-read]") as HTMLElement;
const card = (name: string) => within(screen.getByRole("region", { name }));

describe("Home", () => {
  beforeEach(() => {
    vi.spyOn(window, "scrollTo").mockImplementation(() => {}); // jsdom has no scrolling; the router resets it on navigation
  });
  afterEach(() => {
    cleanup();
    forgetBook();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("is the start page, reads /api/home and says when", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(overviewOf("open"))));
    const { router } = renderHome();
    await screen.findByRole("region", { name: "Alpaca paper account" });
    expect(router.state.location.href).toBe("/home/home");
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe("/api/home");
    expect(status().textContent).toMatch(/^Read at \d\d:\d\d:\d\d, just now\.$/);
  });

  it("reads the paper book its URL names", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(overviewOf("open"))));
    renderHome("/home/home?book=trial-book");
    await screen.findByRole("region", { name: "Alpaca paper account" });
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe("/api/home?book=trial-book");
  });

  it("shows the book last chosen in Portfolio, as the terminal app's Home follows its n key", async () => {
    const view = overviewOf("open").book!.view;
    const book = (id: string) => ({ ...view, Config: { ...view.Config, ID: id } });
    vi.stubGlobal(
      "fetch",
      vi.fn(async (path: string) => {
        if (path === "/v1/trading-records") return ok({ books: [{ ID: "book-1" }, { ID: "trial-book" }] });
        const m = /^\/v1\/capped-books\/([^/]+)\/owner-view$/.exec(path);
        if (m) return ok(book(m[1]));
        return ok(overviewOf("open"));
      }),
    );
    const { router } = renderHome("/portfolio/book?book=trial-book");
    await screen.findByRole("article", { name: "Paper book trial-book" });
    await router.navigate({ to: "/$tab/$section", params: { tab: "home", section: "home" } });
    await screen.findByRole("region", { name: "Alpaca paper account" });
    const homeReads = vi.mocked(fetch).mock.calls.map(([path]) => path).filter((path) => String(path).startsWith("/api/home"));
    expect(homeReads).toEqual(["/api/home?book=trial-book"]);
  });

  it("says it is reading before the first answer", async () => {
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    renderHome();
    await waitFor(() => expect(screen.getAllByText("Reading…")).toHaveLength(2));
    expect(status().dataset.read).toBe("loading");
  });

  it("shows every card the terminal app shows, with its words", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(overviewOf("open"))));
    renderHome();
    await screen.findByRole("region", { name: "Alpaca paper account" });
    expect(screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"))).toEqual([
      "Needs your attention",
      "Alpaca paper account",
      "Markets",
      "Paper book evidence25-book-2",
      "Trading windows",
      "Latest posts",
      "Largest moves",
      "Live data",
      "Background services",
      "Investigations",
    ]);
    const account = card("Alpaca paper account");
    expect(account.getByText("Last move").nextElementSibling?.textContent).toBe("+$412.35 (+0.41%)");
    expect(account.getByText("Last move").nextElementSibling?.className).toContain("text-tone-good");
    expect(card("Markets").getByText("and 2 more in")).toBeTruthy();
    expect(card("Trading windows").getByText("Safety").nextElementSibling?.textContent).toBe("quote stale");
    expect(card("Latest posts").getByText("Following 3 accounts")).toBeTruthy();
    expect(card("Live data").getByText("13.2K stocks with daily prices, to 2026-12-11")).toBeTruthy();
    expect(card("Background services").getByText("supervisor.service")).toBeTruthy();
  });

  it("says which session the market is in on the top line", async () => {
    for (const [name, session] of [["open", "market open"], ["closed", "market closed"], ["overnight", "overnight trading"]] as const) {
      vi.stubGlobal("fetch", vi.fn(async () => ok(overviewOf(name))));
      renderHome();
      await screen.findByLabelText("Account and market");
      expect(screen.getByLabelText("Account and market").textContent).toContain(session);
      cleanup();
    }
  });

  it("links each attention item to the section it names, and each stock to its page", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(overviewOf("open"))));
    renderHome();
    const attention = within(await screen.findByRole("region", { name: "Needs your attention" }));
    expect(attention.getByRole("link", { name: "System, Services" }).getAttribute("href")).toBe("/system/services");
    expect(attention.getByRole("link", { name: "System, Health" }).getAttribute("href")).toBe("/system/health");
    expect(attention.getAllByRole("listitem")).toHaveLength(3); // the disk item names no section
    expect(attention.getAllByRole("link")).toHaveLength(2);
    expect(card("Markets").getByRole("link", { name: "SPY" }).getAttribute("href")).toBe("/stocks/SPY");
    expect(card("Paper book evidence25-book-2").getByRole("link", { name: "QQQ" }).getAttribute("href")).toBe("/stocks/QQQ");
    expect(card("Investigations").getByRole("link", { name: "ACHR" }).getAttribute("href")).toBe("/stocks/ACHR");
    expect(card("Markets").getByRole("link", { name: "Stocks" }).getAttribute("href")).toBe("/stocks/stocks");
  });

  it("says when nothing needs attention", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(overviewOf("closed"))));
    renderHome();
    expect(await screen.findByText("✓ Nothing needs your attention.")).toBeTruthy();
    expect(screen.queryByRole("region", { name: "Needs your attention" })).toBeNull();
  });

  it("says which part could not be read and still shows the rest", async () => {
    const o = overviewOf("open");
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        ok({
          ...o,
          attention: [{ tone: "bad", text: "Cannot read the paper book. The Mantik service said: no such book." }, ...(o.attention ?? [])],
          failed: [{ parts: ["the paper book"], reason: "The Mantik service said: no such book." }],
          book: undefined,
        }),
      ),
    );
    renderHome();
    const attention = within(await screen.findByRole("region", { name: "Needs your attention" }));
    expect(attention.getByText(/Cannot read the paper book\. The Mantik service said: no such book\./).closest("li")?.className).toContain("text-tone-bad");
    expect(screen.queryByRole("region", { name: /^Paper book/ })).toBeNull();
    expect(card("Alpaca paper account").getByText("Equity")).toBeTruthy();
    expect(card("Markets").getByText("SPY")).toBeTruthy();
    expect(card("Background services").getByText("supervisor.service")).toBeTruthy();
  });

  it("says the account could not be read, and still names the session", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(overviewOf("unreadable"))));
    renderHome();
    expect(await screen.findByText("Alpaca refused the request.")).toBeTruthy();
    expect(screen.getByLabelText("Account and market").textContent).toMatch(/^market (open|closed|overnight trading)|^(pre-market|after hours)/);
    expect(screen.getByText(/Cannot read the paper account/)).toBeTruthy();
  });

  it("says the service has no paper account", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(overviewOf("no account"))));
    renderHome();
    expect(await screen.findByText("The service was started without an Alpaca paper account.")).toBeTruthy();
    expect(card("Investigations").getByText("None yet. Press i to investigate a stock.")).toBeTruthy();
  });

  it("keeps the last overview on screen when a later read fails, and says it failed", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(ok(overviewOf("open"))).mockResolvedValue(unreachable()));
    const { client } = renderHome();
    await screen.findByRole("region", { name: "Alpaca paper account" });
    await client.refetchQueries();
    await waitFor(() => expect(status().dataset.read).toBe("failed"));
    expect(status().textContent).toMatch(/^Not updated: The Mantik service cannot be reached\. Showing what was read at /);
    expect(screen.getByRole("region", { name: "Markets" })).toBeTruthy();
  });

  it("shows a failed first read with a way to try again", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(unreachable()).mockResolvedValue(ok(overviewOf("open"))));
    renderHome();
    expect(await screen.findByText("The Mantik service cannot be reached.")).toBeTruthy();
    screen.getByRole("button", { name: "Try again" }).click();
    expect(await screen.findByRole("region", { name: "Markets" })).toBeTruthy();
  });
});
