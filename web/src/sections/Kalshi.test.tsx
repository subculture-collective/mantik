// The Kalshi tab against a faked mantik web: what each section reads, what it
// says when the service has no such route, and the book's p and u keys.
import { QueryClient } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createMemoryHistory } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "@/App";
import { makeRouter } from "@/router";
import input from "./testdata/kalshi.json";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

/** serve fakes mantik web: the Kalshi reads, and the book changes. */
function serve(overrides: Record<string, () => Response> = {}) {
  let paused = input.book.paused;
  const routes: Record<string, () => Response> = {
    "/v1/kalshi/markets?limit=5000": () => json(input.markets),
    "/v1/kalshi/forecasts?limit=2000": () => json(input.forecasts),
    "/v1/kalshi/calibration": () => json(input.calibration[0]),
    "/v1/kalshi/calibration/daily-high-normal-v2": () => json({ error: "no" }, 404),
    "/v1/kalshi/book": () => json({ ...input.book, paused }),
    "/v1/kalshi/opportunities?limit=1000": () => json(input.opportunities),
    ...overrides,
  };
  const fetch = vi.fn(async (path: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      const action = /^\/api\/kalshi-book\/(pause|resume)$/.exec(path)?.[1];
      if (!action) throw new Error(`unexpected post ${path}`);
      if (paused === (action === "pause")) return json({ error: "The Mantik service said: the book is already in that state", code: "conflict" }, 409);
      paused = action === "pause";
      return json({ ...input.book, paused });
    }
    const route = routes[path];
    if (!route) throw new Error(`unexpected request ${path}`);
    return route();
  });
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

function renderAt(url: string) {
  const router = makeRouter(createMemoryHistory({ initialEntries: [url] }));
  render(<App router={router} queryClient={new QueryClient()} />);
}

const press = (key: string) => fireEvent.keyDown(document.activeElement ?? document.body, { key });
const posts = () =>
  vi
    .mocked(fetch)
    .mock.calls.filter(([, init]) => init?.method === "POST")
    .map(([path, init]) => [path, JSON.parse(String(init?.body))] as const);

describe("Kalshi tab", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("lists the five sections the terminal app has, in its order", async () => {
    serve();
    renderAt("/kalshi/markets");
    await screen.findByText("KXHIGHNY-26DEC14-T40");
    const bar = screen.getByRole("navigation", { name: /sections/i });
    expect(within(bar).getAllByRole("link").map((l) => l.textContent)).toEqual(["Markets", "Forecasts", "Calibration", "Book", "Opportunities"]);
  });

  it("Markets reads the first 5000 and opens a market", async () => {
    serve();
    renderAt("/kalshi/markets?row=KXHIGHNY-26DEC14-T40");
    const detail = await screen.findByRole("region", { name: "NYC high above 40" });
    expect(within(detail).getByText("NWS Central Park")).toBeTruthy();
    expect(screen.getByText(/3 markets collected, each as last seen\. The first 2 are listed/)).toBeTruthy();
  });

  it("Markets says the service has no route when it answers 404", async () => {
    serve({ "/v1/kalshi/markets?limit=5000": () => json({}, 404) });
    renderAt("/kalshi/markets");
    expect(await screen.findByText("The service has no Kalshi markets route.")).toBeTruthy();
  });

  it("Forecasts shows pending and settled outcomes", async () => {
    serve();
    renderAt("/kalshi/forecasts");
    await screen.findByText("KXOLD-1");
    expect(screen.getAllByText("pending").length).toBe(1);
    expect(screen.getAllByText("yes").length).toBeGreaterThan(0);
  });

  it("Calibration shows each version's report and never pools them", async () => {
    serve();
    renderAt("/kalshi/calibration");
    const page = await screen.findByRole("article", { name: "Weather model calibration" });
    expect(within(page).getByText("daily-high-normal-v1")).toBeTruthy();
    expect(within(page).getByText(/Versions are never pooled/)).toBeTruthy();
    expect(within(page).queryByText("daily-high-normal-v2")).toBeNull();
  });

  it("Calibration says so when the service has no calibration route", async () => {
    serve({ "/v1/kalshi/calibration": () => json({}, 404) });
    renderAt("/kalshi/calibration");
    expect(await screen.findByText("The service has no calibration route.")).toBeTruthy();
  });

  it("Book shows the paused book apart from the portfolio, and a rehearsal sleeve's missing credit", async () => {
    serve();
    renderAt("/kalshi/book?row=rehearsal-weather");
    expect(await screen.findByText("paused: no new orders or quotes")).toBeTruthy();
    expect(screen.getByText(/It is not in the portfolio totals or the SPY comparison/)).toBeTruthy();
    const detail = await screen.findByRole("region", { name: "Sleeve rehearsal-weather" });
    expect(within(detail).getByText("none: a rehearsal sleeve earns no credit")).toBeTruthy();
    expect(within(detail).getByText(/KXA\s+1 contract/)).toBeTruthy();
  });

  it("Book says no book is set up when the service answers 404", async () => {
    serve({ "/v1/kalshi/book": () => json({}, 404) });
    renderAt("/kalshi/book");
    expect(await screen.findByText(/No Kalshi paper book is set up\./)).toBeTruthy();
  });

  it("Opportunities lists the log and opens a set", async () => {
    serve();
    renderAt("/kalshi/opportunities?row=op1");
    const detail = await screen.findByRole("region", { name: "KXEV-1" });
    expect(within(detail).getByText("Edge after fees")).toBeTruthy();
    expect(screen.getAllByText("taken").length).toBeGreaterThan(0);
  });

  it("u resumes the paused book only after a yes, then the page reads it again", async () => {
    serve();
    renderAt("/kalshi/book");
    await screen.findByText("paused: no new orders or quotes");
    press("u");
    const box = await screen.findByRole("alertdialog", { name: "Resume the Kalshi book?" });
    expect(within(box).getByText("The cycle may place intents again at its next run. Paper money only.")).toBeTruthy();
    fireEvent.click(within(box).getByRole("button", { name: "No" }));
    expect(posts()).toEqual([]);
    expect(screen.getByRole("status").textContent).toContain("Nothing was changed");

    press("u");
    fireEvent.click(within(await screen.findByRole("alertdialog", { name: "Resume the Kalshi book?" })).getByRole("button", { name: "Yes" }));
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("The Kalshi book is running."));
    expect(posts()).toEqual([["/api/kalshi-book/resume", { confirmed: true }]]);
    expect(await screen.findByText("running")).toBeTruthy();
  });

  it("p on a book that is already paused says there is nothing to do", async () => {
    serve();
    renderAt("/kalshi/book");
    await screen.findByText("paused: no new orders or quotes");
    press("p");
    fireEvent.click(within(await screen.findByRole("alertdialog", { name: "Pause the Kalshi book?" })).getByRole("button", { name: "Yes" }));
    await waitFor(() => expect(screen.getByRole("status").textContent).toBe("Nothing to do: The Mantik service said: the book is already in that state"));
  });
});
