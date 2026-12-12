import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { App } from "./App";

describe("App", () => {
  afterEach(cleanup);

  it("names the product", () => {
    render(<App />);
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("Mantik");
  });

  it("posts the sign-out form to the server", () => {
    render(<App />);
    const button = screen.getByRole("button", { name: "Sign out" });
    const form = button.closest("form");
    expect(form?.method).toBe("post");
    expect(form?.getAttribute("action")).toBe("/sign-out");
  });

  it("starts no network request", () => {
    const calls: unknown[] = [];
    const original = globalThis.fetch;
    globalThis.fetch = ((...args: unknown[]) => {
      calls.push(args);
      return Promise.reject(new Error("unexpected fetch"));
    }) as typeof fetch;
    try {
      render(<App />);
    } finally {
      globalThis.fetch = original;
    }
    expect(calls).toEqual([]);
  });
});
