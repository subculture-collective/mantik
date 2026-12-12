import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { makeRouter } from "./router";
import operations from "./sections/testdata/operations.json";
import tabs from "./tabs.json";

function renderAt(url: string) {
  const router = makeRouter(createMemoryHistory({ initialEntries: [url] }));
  render(<App router={router} queryClient={new QueryClient()} />);
  return router;
}

const href = (router: ReturnType<typeof makeRouter>) => router.state.location.href;

describe("routes", () => {
  beforeEach(() => {
    vi.spyOn(window, "scrollTo").mockImplementation(() => {}); // jsdom has no scrolling; the router resets it on navigation
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(operations), { headers: { "Content-Type": "application/json" } })));
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("opens Home first, as the terminal app does", async () => {
    const router = renderAt("/");
    expect(await screen.findByText("Home › Overview is not in the web app yet.")).toBeTruthy();
    expect(href(router)).toBe("/home/home");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("opens a tab on its first section", async () => {
    const router = renderAt("/system");
    await screen.findByRole("columnheader", { name: /Part/ });
    expect(href(router)).toBe("/system/health");
  });

  it("has every tab and section of the terminal app, in its order", async () => {
    renderAt("/system/problems");
    const tabBar = await screen.findByRole("navigation", { name: "Tabs" });
    expect(within(tabBar).getAllByRole("link").map((a) => a.textContent)).toEqual(tabs.map((t) => t.title));
    expect(within(tabBar).getByRole("link", { name: "System" }).getAttribute("aria-current")).toBe("page");
    const sections = screen.getByRole("navigation", { name: "System sections" });
    expect(within(sections).getAllByRole("link").map((a) => a.textContent)).toEqual(["Health", "Problems", "Services", "Data", "Activity"]);
    expect(screen.getByText("System › Problems is not in the web app yet.")).toBeTruthy();
  });

  it("refuses a tab or section the terminal app does not have", async () => {
    renderAt("/nope");
    expect(await screen.findByText("The web app has no such page.")).toBeTruthy();
    cleanup();
    renderAt("/system/nope");
    expect(await screen.findByText("The web app has no such page.")).toBeTruthy();
  });

  it("keeps the filter, sort and opened row in the URL and restores them on a reload", async () => {
    const url = "/system/health?q=working&sort=last&desc=1&row=market_scan";
    let router = renderAt(url);
    expect(await screen.findByRole("heading", { name: "Market scan" })).toBeTruthy();
    expect((screen.getByLabelText("Filter rows") as HTMLInputElement).value).toBe("working");
    expect(screen.getByRole("columnheader", { name: /Last worked/ }).getAttribute("aria-sort")).toBe("descending");

    fireEvent.click(screen.getByRole("button", { name: /^State/ }));
    await waitFor(() => expect(href(router)).toBe("/system/health?q=working&sort=state&row=market_scan"));
    fireEvent.change(screen.getByLabelText("Filter rows"), { target: { value: "evidence25 work" } });
    await waitFor(() => expect(href(router)).toBe("/system/health?q=evidence25+work&sort=state&row=market_scan"));
    const row = await screen.findByText("Action delivery, evidence25-book-2");
    fireEvent.click(row);
    await waitFor(() => expect(href(router)).toBe("/system/health?q=evidence25+work&sort=state&row=book%3Aevidence25-book-2%2Faction_delivery"));
    const saved = href(router);

    // A reload, or the link opened on another device.
    cleanup();
    router = renderAt(saved);
    expect(await screen.findByRole("heading", { name: "Action delivery, evidence25-book-2" })).toBeTruthy();
    expect((screen.getByLabelText("Filter rows") as HTMLInputElement).value).toBe("evidence25 work");
    expect(screen.getByRole("columnheader", { name: /State/ }).getAttribute("aria-sort")).toBe("ascending");
    expect(href(router)).toBe(saved);
  });

  it("closes an opened row with Back", async () => {
    const router = renderAt("/system/health");
    fireEvent.click(await screen.findByText("Market scan"));
    await screen.findByRole("heading", { name: "Market scan" });
    expect(href(router)).toBe("/system/health?row=market_scan");
    router.history.back();
    await waitFor(() => expect(href(router)).toBe("/system/health"));
    expect(screen.queryByRole("heading", { name: "Market scan" })).toBeNull();
  });
});
