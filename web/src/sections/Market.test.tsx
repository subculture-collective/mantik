// Stocks › Market scan and All stocks, in the app: what they read, what a row
// does, and how a list of thousands behaves.
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { service } from "@/api/types.gen";
import { App } from "@/App";
import { makeRouter } from "@/router";
import { fakeLayout, rowHeight } from "@/table/fakeLayout";
import { closesPane } from "./Market";
import { allStocksPane } from "./market";
import closes from "./testdata/market-closes.json";
import scan from "./testdata/market-scan.json";
import manifest from "../sections.json";

// A spy on the pane builder, to count the rebuilds.
vi.mock("./market", async (original) => {
  const real = await original<typeof import("./market")>();
  return { ...real, allStocksPane: vi.fn(real.allStocksPane) };
});

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

function renderAt(url: string, client = new QueryClient()) {
  const router = makeRouter(createMemoryHistory({ initialEntries: [url] }));
  render(<App router={router} queryClient={client} />);
  return { router, client };
}

const press = (key: string) => fireEvent.keyDown(document.activeElement ?? document.body, { key });
const drawn = () => Array.from(document.querySelectorAll<HTMLElement>("tbody tr[data-key]"));
// A row's cells, without the last: each row's menu, for the keys w and t.
const cells = (tr: Element) => Array.from(tr.querySelectorAll("td")).slice(0, -1).map((td) => td.textContent);
const settle = () => act(async () => {});

/** manyCloses is n stocks with ids id-0 … and symbols S00000 … */
function manyCloses(n: number): service.MarketCloses {
  return {
    session: "2026-12-11",
    stocks: Array.from({ length: n }, (_, i) => ({ asset_id: `id-${i}`, symbol: `S${String(i).padStart(5, "0")}`, date: "2026-12-11", close: "10.00", volume: 1000 + i, previous_date: "2026-12-10", previous_close: "9.00" })),
  };
}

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
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("the sections' refresh intervals", () => {
  it("are the terminal app's: the scan every minute, the closes every ten", () => {
    const every = (section: string) => manifest.find((s) => s.tab === "stocks" && s.section === section)?.everySeconds;
    expect(every("scan")).toBe(60);
    expect(every("all")).toBe(600);
  });
});

describe("Stocks › Market scan", () => {
  it("reads /v1/market/scan and lists the rows, with the terminal app's columns and head line", async () => {
    const fetch = vi.fn(async () => json(scan));
    vi.stubGlobal("fetch", fetch);
    renderAt("/stocks/scan");
    expect(await screen.findAllByText("ACHR")).toHaveLength(1); // one row for a pick that is also a 52-week high
    expect(fetch).toHaveBeenCalledWith("/v1/market/scan", expect.anything());
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Stock", "Lists", "Move", "Gap", "Volume", "Close", "Why", "Actions"]); // the last is each row's menu, for the keys w and t
    expect(screen.getByText(/^Session 2026-12-11, scanned 12 Dec 2025: 13243 listed stocks/)).toBeTruthy();
    expect(screen.getByText("5 rows")).toBeTruthy();
    expect(cells(drawn()[0])).toEqual(["ACHR", "pick, 52w high", "+18.80%", "+8.00%", "3.5×", "8.91", "Up 18.80% on 3.5× its usual volume"]);
    expect(drawn()[0].querySelectorAll("td")[2].className).toContain("text-tone-good");
    expect(drawn()[1].querySelectorAll("td")[2].className).toContain("text-tone-dim");
  });

  it("says there is no scan yet when the service has none", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json({ error: "no market scan yet", code: "not_found" }, 404)));
    renderAt("/stocks/scan");
    expect(await screen.findByText(/^No market scan yet\./)).toBeTruthy();
  });

  it("opens the stock's page on a click or Enter", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(scan)));
    const { router } = renderAt("/stocks/scan");
    await screen.findAllByText("BRK.B");
    fireEvent.click(drawn()[2]); // BRK.B
    await waitFor(() => expect(router.state.location.pathname).toBe("/stocks/BRK.B"));
  });

  it("opens the stock's page when the cursor row is entered", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(scan)));
    const { router } = renderAt("/stocks/scan");
    await screen.findAllByText("BRK.B");
    press("j");
    press("j");
    press("Enter");
    await waitFor(() => expect(router.state.location.pathname).toBe("/stocks/QQQ"));
  });
});

describe("Stocks › All stocks", () => {
  it("reads /v1/market/closes and lists every stock, an older session dim", async () => {
    const fetch = vi.fn(async () => json(closes));
    vi.stubGlobal("fetch", fetch);
    renderAt("/stocks/all");
    expect(await screen.findByText("SPY")).toBeTruthy();
    expect(fetch).toHaveBeenCalledWith("/v1/market/closes", expect.anything());
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Stock", "Close", "Move", "Volume", "Session", "Actions"]);
    expect(screen.getByText(/Closes are as traded, not adjusted for splits, so a split shows as a move\./)).toBeTruthy();
    expect(screen.getByText("6 rows")).toBeTruthy();
    const old = drawn().find((r) => r.dataset.key === "s-2");
    expect(cells(old!)).toEqual(["OLD", "0.5000", "-9.09%", "900", "2026-12-04"]);
    expect(old!.querySelectorAll("td")[4].className).toContain("text-tone-dim");
    expect(drawn()[0].querySelectorAll("td")[4].className).not.toContain("text-tone-dim");
  });

  it("says when no price is stored", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json({ session: "", stocks: null })));
    renderAt("/stocks/all");
    expect(await screen.findByText("No stored daily prices yet. The market scan stores them after each session's close.")).toBeTruthy();
  });

  it("opens the stock's page on a click", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(closes)));
    const { router } = renderAt("/stocks/all");
    await screen.findByText("SPY");
    fireEvent.click(drawn()[3]);
    await waitFor(() => expect(router.state.location.pathname).toBe("/stocks/FLAT"));
  });

  it("builds the pane once for an answer, so a refetch of the same data does not rebuild it", async () => {
    const answer = manyCloses(50);
    expect(closesPane(answer)).toBe(closesPane(answer));
    expect(closesPane(manyCloses(50))).not.toBe(closesPane(answer));

    // The query keeps its old object when a refetch finds the same JSON.
    vi.stubGlobal("fetch", vi.fn(async () => json(answer)));
    const { client } = renderAt("/stocks/all");
    await screen.findByText("S00000");
    vi.mocked(allStocksPane).mockClear();
    vi.mocked(fetch).mockClear();
    await act(() => client.refetchQueries());
    await settle();
    expect(vi.mocked(fetch)).toHaveBeenCalledTimes(1);
    expect(allStocksPane).not.toHaveBeenCalled();
    // A different answer does build a new pane.
    vi.stubGlobal("fetch", vi.fn(async () => json(manyCloses(51))));
    await act(() => client.refetchQueries());
    expect(await screen.findByText("S00050")).toBeTruthy();
    expect(allStocksPane).toHaveBeenCalledTimes(1);
  });
});

describe("a list of thousands", () => {
  let restore: () => void;
  beforeEach(() => {
    restore = fakeLayout();
  });
  afterEach(() => restore());

  it("draws only the rows in view, and filters by symbol", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(manyCloses(13_200))));
    renderAt("/stocks/all");
    await screen.findByText("S00000");
    expect(screen.getByText("13200 rows")).toBeTruthy();
    expect(drawn().length).toBeLessThan(40);
    const start = performance.now();
    fireEvent.change(screen.getByLabelText("Filter rows"), { target: { value: "s0123" } });
    await waitFor(() => expect(screen.getByText("10 of 13200")).toBeTruthy()); // S01230 … S01239
    expect(performance.now() - start).toBeLessThan(2000);
  });

  it("scrolls the cursor row into view and focuses it with the movement keys", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(manyCloses(5000))));
    renderAt("/stocks/all");
    await screen.findByText("S00000");
    const list = document.querySelector("table")!.parentElement!;
    press("j");
    expect(document.activeElement).toBe(drawn()[0]);
    press("G");
    await settle();
    expect(drawn().map((r) => r.dataset.key)).toContain("id-4999");
    expect((document.activeElement as HTMLElement).dataset.key).toBe("id-4999");
    expect(list.scrollTop).toBeGreaterThan(4900 * rowHeight);
    press("Home");
    await settle();
    expect((document.activeElement as HTMLElement).dataset.key).toBe("id-0");
    expect(list.scrollTop).toBe(0);
    press("PageDown");
    await settle();
    expect((document.activeElement as HTMLElement).dataset.key).toBe("id-10");
    for (let i = 0; i < 12; i++) press("j"); // a step at a time carries the view down with it
    await settle();
    const at = document.activeElement as HTMLElement;
    expect(at.dataset.key).toBe("id-22");
    expect(drawn()).toContain(at);
    expect(list.scrollTop).toBeGreaterThan(0);
  });

  it("opens the stock's page from a row that was scrolled to", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => json(manyCloses(5000))));
    const { router } = renderAt("/stocks/all");
    await screen.findByText("S00000");
    press("G");
    await settle();
    press("Enter");
    await waitFor(() => expect(router.state.location.pathname).toBe("/stocks/S04999"));
  });
});
