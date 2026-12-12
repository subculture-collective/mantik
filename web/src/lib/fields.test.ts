import { describe, expect, it } from "vitest";
import { fieldName, recordFields, scalarText } from "./fields";

describe("fieldName", () => {
  it("reads Go and JSON names as words", () => {
    expect(fieldName("window_start")).toBe("window start");
    expect(fieldName("WindowStart")).toBe("window start");
    expect(fieldName("LastSuccessAt")).toBe("last success at");
    expect(fieldName("HTTPServer")).toBe("http server");
    expect(fieldName("evidence-refs.0")).toBe("evidence refs 0");
  });
});

describe("scalarText", () => {
  it("writes single values as the terminal app does", () => {
    expect(scalarText(null)).toBe("—");
    expect(scalarText("")).toBe("—");
    expect(scalarText(true)).toBe("yes");
    expect(scalarText(false)).toBe("no");
    expect(scalarText(60000)).toBe("60000");
    expect(scalarText([])).toBe("none");
    expect(scalarText({})).toBe("none");
    expect(scalarText(["a", "b"])).toBe("a, b");
    expect(scalarText("0001-01-01T00:00:00Z")).toBe("—");
    expect(scalarText("a".repeat(40))).toBe("aaaaaaaaaaaa…");
    expect(scalarText("2026-12-12T20:44:00.123456789Z")).toMatch(/^\d{1,2} Dec 2026 \d\d:\d\d:00$/);
    expect(scalarText({ a: 1 })).toBeUndefined();
    expect(scalarText([{ a: 1 }])).toBeUndefined();
  });
});

describe("recordFields", () => {
  it("lays out nested records, lists of records and records kept as text", () => {
    const { lines, truncated } = recordFields({
      ready: false,
      evidence_refs: null,
      worker: { WorkerID: "service", FailureCount: 2 },
      runs: [{ id: "r1" }, { id: "r2" }],
      original: '{"kept":"as text"}',
    });
    expect(truncated).toBe(false);
    expect(lines).toEqual([
      { depth: 0, name: "ready", text: "no" },
      { depth: 0, name: "evidence refs", text: "—" },
      { depth: 0, name: "worker" },
      { depth: 1, name: "worker id", text: "service" },
      { depth: 1, name: "failure count", text: "2" },
      { depth: 0, name: "runs" },
      { depth: 1, name: "1 of 2" },
      { depth: 2, name: "id", text: "r1" },
      { depth: 1, name: "2 of 2" },
      { depth: 2, name: "id", text: "r2" },
      { depth: 0, name: "original" },
      { depth: 1, name: "kept", text: "as text" },
    ]);
  });

  it("stops a record that is too long", () => {
    const big = Object.fromEntries(Array.from({ length: 5000 }, (_, i) => [`f${i}`, i]));
    const { lines, truncated } = recordFields(big);
    expect(truncated).toBe(true);
    expect(lines).toHaveLength(4000);
  });
});
