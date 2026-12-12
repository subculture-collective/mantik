import { cleanup, render, screen } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { makeRouter } from "./router";

function renderHome() {
  render(<App router={makeRouter(createMemoryHistory({ initialEntries: ["/home/home"] }))} queryClient={new QueryClient()} />);
}

describe("App", () => {
  beforeEach(() => {
    vi.spyOn(window, "scrollTo").mockImplementation(() => {}); // jsdom has no scrolling; the router resets it on navigation
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("names the product", async () => {
    renderHome();
    expect((await screen.findByRole("heading", { level: 1 })).textContent).toBe("Mantik");
  });

  it("posts the sign-out form to the server", async () => {
    renderHome();
    const button = await screen.findByRole("button", { name: "Sign out" });
    const form = button.closest("form");
    expect(form?.method).toBe("post");
    expect(form?.getAttribute("action")).toBe("/sign-out");
  });

  it("starts no network request on a section it has not built", async () => {
    const fetch = vi.fn(() => Promise.reject(new Error("unexpected fetch")));
    vi.stubGlobal("fetch", fetch);
    renderHome();
    await screen.findByText("Home › Overview is not in the web app yet.");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("switches between the system theme, light and dark", async () => {
    renderHome();
    const toggle = await screen.findByRole("button", { name: /^Theme: as the system/ });
    toggle.click();
    expect(await screen.findByRole("button", { name: /^Theme: light/ })).toBeTruthy();
    expect(document.documentElement.dataset.theme).toBe("light");
    screen.getByRole("button", { name: /^Theme: light/ }).click();
    expect(await screen.findByRole("button", { name: /^Theme: dark/ })).toBeTruthy();
    expect(document.documentElement.dataset.theme).toBe("dark");
    screen.getByRole("button", { name: /^Theme: dark/ }).click();
    expect(await screen.findByRole("button", { name: /^Theme: as the system/ })).toBeTruthy();
  });
});
