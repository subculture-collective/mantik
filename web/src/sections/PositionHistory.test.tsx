import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { PositionHistorySection, positionHistoryPane } from "./PositionHistory";
import history from "./testdata/position-history.json";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("opens each source with the same facts and row keys as the terminal", () => {
  const pane = positionHistoryPane(history, new Date(history.At));
  const expected = history.Positions.flatMap((p) => p.Records.map((r) => ({ p, r })));
  expect(pane.rows).toHaveLength(expected.length);
  pane.rows.forEach((row, i) => {
    const { p, r } = expected[i];
    expect(row.key).toBe(r.Key);
    expect(row.cells.slice(0, 4).map((c) => c.text)).toEqual([p.Opportunity, r.Kind, p.State, p.Market]);
    expect(row.detail?.parts).toEqual([
      { heading: r.Kind, facts: [["Time", r.At], ...r.Facts.map((f) => [f.Label, f.Value])] },
      { heading: "Plan and reviewed outcome", facts: p.Summary.map((f) => [f.Label, f.Value]) },
    ]);
  });
});

it.each([
  ["TEST/9", "Partial exit", ["Exit fill", "2 contracts", "stop_loss", "-$0.2005", "Current mark unavailable"]],
  ["missed/2", "Expired · missed entry", ["Capital decision", "No trade", "Deferred · entry expired"]],
] as const)("reads %s without account selection or private text", async (key, state, facts) => {
  const fetch = vi.fn(async () => Response.json(history));
  vi.stubGlobal("fetch", fetch);
  render(
    <QueryClientProvider client={new QueryClient()}>
      <PositionHistorySection everySeconds={15} setView={vi.fn()} view={{ book: "other", row: key }} />
    </QueryClientProvider>,
  );
  const section = await screen.findByRole("region", { name: new RegExp(state) });
  for (const value of facts) expect(within(section).getAllByText(value).length).toBeGreaterThan(0);
  if (key === "missed/2") expect(section.textContent).not.toMatch(/Realized net|loss/);
  expect(document.body.textContent).not.toMatch(/synthetic-token|unfinalized narrative|private-owner|private-comparison/);
  expect(fetch.mock.calls[0]).toContain("/v1/position-history");
});
