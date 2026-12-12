import { useState } from "react";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { tableView, type TableView } from "@/layout/search";
import { DataTable, useDataTable } from "./DataTable";
import { matches, type Pane } from "./pane";

const pane: Pane = {
  columns: [
    { id: "name", title: "Name" },
    { id: "state", title: "State", width: 10 },
    { id: "last", title: "Last", width: 6, right: true },
  ],
  rows: [
    { key: "a", cells: [{ text: "Bravo" }, { text: "working", tone: "good" }, { text: "300", num: 300 }] },
    { key: "b", cells: [{ text: "alpha" }, { text: "stale", tone: "bad" }, { text: "100", num: 100 }] },
    { key: "c", cells: [{ text: "Charlie" }, { text: "off", tone: "dim" }, { text: "" }] },
    { key: "d", cells: [{ text: "Delta" }, { text: "working", tone: "good" }, { text: "200", num: 200 }] },
  ],
  empty: "Nothing.",
};

function Harness({ initial = {} }: { initial?: TableView }) {
  const [view, setView] = useState<TableView>(initial);
  const change = (patch: Partial<TableView>) => setView((v) => tableView({ ...v, ...patch }));
  const table = useDataTable(pane, view, change);
  return (
    <>
      <output data-testid="view">{JSON.stringify(view)}</output>
      <input aria-label="Filter rows" value={view.q ?? ""} onChange={(e) => change({ q: e.target.value || undefined })} />
      <DataTable table={table} pane={pane} opened={view.row} onOpen={(row) => change({ row })} />
    </>
  );
}

const keys = () =>
  screen
    .getAllByRole("row")
    .slice(1)
    .map((r) => r.getAttribute("data-key"));
const heading = (name: string) => screen.getByRole("button", { name: new RegExp(`^${name}`) });

describe("DataTable", () => {
  afterEach(cleanup);

  it("keeps the order the section gives until a column is sorted", () => {
    render(<Harness />);
    expect(keys()).toEqual(["a", "b", "c", "d"]);
  });

  it("sorts text as Go compares it, then largest first, then back to the given order", () => {
    render(<Harness />);
    fireEvent.click(heading("Name"));
    expect(keys()).toEqual(["a", "c", "d", "b"]); // capitals before lower case, as strings.Compare
    expect(screen.getByRole("columnheader", { name: /Name/ }).getAttribute("aria-sort")).toBe("ascending");
    expect(screen.getByTestId("view").textContent).toBe('{"sort":"name"}');
    fireEvent.click(heading("Name"));
    expect(keys()).toEqual(["b", "d", "c", "a"]);
    expect(screen.getByTestId("view").textContent).toBe('{"sort":"name","desc":true}');
    fireEvent.click(heading("Name"));
    expect(keys()).toEqual(["a", "b", "c", "d"]);
    expect(screen.getByTestId("view").textContent).toBe("{}");
  });

  it("sorts a column with numbers by number and puts rows without one last either way", () => {
    render(<Harness initial={{ sort: "last" }} />);
    expect(keys()).toEqual(["b", "d", "a", "c"]);
    fireEvent.click(heading("Last"));
    expect(keys()).toEqual(["a", "d", "b", "c"]);
  });

  it("ignores a sort on a column the section does not have", () => {
    render(<Harness initial={{ sort: "nope", desc: true }} />);
    expect(keys()).toEqual(["a", "b", "c", "d"]);
  });

  it("filters on every word, across the key and all cells", () => {
    render(<Harness />);
    fireEvent.change(screen.getByLabelText("Filter rows"), { target: { value: "WORK del" } });
    expect(keys()).toEqual(["d"]);
    fireEvent.change(screen.getByLabelText("Filter rows"), { target: { value: "working" } });
    expect(keys()).toEqual(["a", "d"]);
    fireEvent.change(screen.getByLabelText("Filter rows"), { target: { value: "working zzz" } });
    expect(screen.getAllByRole("row")).toHaveLength(1);
  });

  it("filters and sorts together", () => {
    render(<Harness initial={{ q: "working", sort: "last", desc: true }} />);
    expect(keys()).toEqual(["a", "d"]);
  });

  it("opens a row on a click or Enter and marks it", () => {
    render(<Harness />);
    const row = screen.getAllByRole("row")[2];
    fireEvent.click(row);
    expect(screen.getByTestId("view").textContent).toBe('{"row":"b"}');
    expect(row.getAttribute("data-state")).toBe("selected");
    fireEvent.keyDown(screen.getAllByRole("row")[4], { key: "Enter" });
    expect(screen.getByTestId("view").textContent).toBe('{"row":"d"}');
  });

  it("paints each cell in its tone", () => {
    render(<Harness />);
    expect(screen.getByText("stale").className).toContain("text-tone-bad");
    expect(screen.getByText("off").className).toContain("text-tone-dim");
  });
});

describe("matches", () => {
  it("matches the terminal app's filter", () => {
    expect(matches(pane.rows[0], "")).toBe(true);
    expect(matches(pane.rows[0], "  bravo   300 ")).toBe(true);
    expect(matches(pane.rows[0], "a working")).toBe(true); // the key counts
    expect(matches(pane.rows[0], "bravo stale")).toBe(false);
  });
});
