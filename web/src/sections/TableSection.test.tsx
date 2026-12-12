import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { TableView } from "@/layout/search";
import { HealthSection } from "./Health";
import { ReadStatus } from "./ReadStatus";
import operations from "./testdata/operations.json";

const ok = (body: unknown) => new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } });
const unreachable = () => new Response(JSON.stringify({ error: "cannot reach the Mantik service", code: "service_unreachable" }), { status: 502 });

function renderHealth(view: TableView = {}) {
  const client = new QueryClient();
  render(
    <QueryClientProvider client={client}>
      <HealthSection everySeconds={15} view={view} setView={() => {}} />
    </QueryClientProvider>,
  );
  return client;
}

const status = () => document.querySelector("[data-read]") as HTMLElement;

describe("a table section's states", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("says it is reading before the first answer", () => {
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    renderHealth();
    expect(status().dataset.read).toBe("loading");
    expect(screen.getAllByText("Reading…")).toHaveLength(2);
  });

  it("reads /v1/operations and says when", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(operations)));
    renderHealth();
    expect(await screen.findByText("Daily stock prices")).toBeTruthy();
    expect(vi.mocked(fetch).mock.calls[0][0]).toBe("/v1/operations");
    expect(status().dataset.read).toBe("fresh");
    expect(status().textContent).toMatch(/^Read at \d\d:\d\d:\d\d, just now\.$/);
    expect(screen.getByText("11 rows")).toBeTruthy();
  });

  it("keeps the last data on screen when a later read fails, and says it failed", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(ok(operations)).mockResolvedValue(unreachable()));
    const client = renderHealth();
    await screen.findByText("Daily stock prices");
    await client.refetchQueries();
    await waitFor(() => expect(status().dataset.read).toBe("failed"));
    expect(status().textContent).toMatch(/^Not updated: The Mantik service cannot be reached\. Showing what was read at \d\d:\d\d:\d\d\.$/);
    expect(screen.getByText("Daily stock prices")).toBeTruthy();
    expect(status().className).toContain("text-tone-bad");
  });

  it("shows a failed first read with a way to try again", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(unreachable()).mockResolvedValue(ok(operations)));
    renderHealth();
    expect(await screen.findByText("The Mantik service cannot be reached.")).toBeTruthy();
    expect(status().textContent).toBe("Not read: The Mantik service cannot be reached.");
    screen.getByRole("button", { name: "Try again" }).click();
    expect(await screen.findByText("Daily stock prices")).toBeTruthy();
    await waitFor(() => expect(status().dataset.read).toBe("fresh"));
  });

  it("says when there is nothing to show", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok({ ...operations, readiness: { ...operations.readiness, capabilities: {} }, book_workers: [] })));
    renderHealth();
    expect(await screen.findByText("The service reports no parts.")).toBeTruthy();
  });

  it("says when the filter matches nothing", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(operations)));
    renderHealth({ q: "zzz" });
    expect(await screen.findByText("No row matches “zzz”.")).toBeTruthy();
    expect(screen.getByText("0 of 11")).toBeTruthy();
  });

  it("says when an opened row is no longer there", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => ok(operations)));
    renderHealth({ row: "gone" });
    expect(await screen.findByText("This section has no row “gone” now.")).toBeTruthy();
  });
});

describe("ReadStatus", () => {
  afterEach(cleanup);

  it("marks data older than twice the interval out of date", () => {
    render(<ReadStatus everySeconds={15} read={{ hasData: true, dataUpdatedAt: Date.now() - 45_000, error: null }} />);
    expect(status().dataset.read).toBe("stale");
    expect(status().textContent).toMatch(/^Out of date: read at .+, 45s ago\.$/);
    expect(status().className).toContain("text-tone-warn");
  });
});
