import { describe, expect, it } from "vitest";
import { readState, readText } from "./status";

const now = new Date(2026, 11, 12, 15, 0, 30).getTime();
const at = (secondsAgo: number) => now - secondsAgo * 1000;

describe("readState", () => {
  it("is loading before the first answer", () => {
    expect(readState({ hasData: false, dataUpdatedAt: 0, error: null }, now, 15)).toEqual({ kind: "loading" });
  });

  it("is fresh while the data is younger than twice the interval", () => {
    const s = readState({ hasData: true, dataUpdatedAt: at(29), error: null }, now, 15);
    expect(s).toEqual({ kind: "fresh", readAt: at(29) });
    expect(readText(s, now)).toBe("Read at 15:00:01, 29s ago.");
  });

  it("is stale when the data is older than twice the interval", () => {
    const s = readState({ hasData: true, dataUpdatedAt: at(180), error: null }, now, 15);
    expect(s.kind).toBe("stale");
    expect(readText(s, now)).toBe("Out of date: read at 14:57:30, 3m ago.");
  });

  it("keeps the last data when a read fails, and says so", () => {
    const s = readState({ hasData: true, dataUpdatedAt: at(20), error: new Error("The Mantik service cannot be reached.") }, now, 15);
    expect(s).toEqual({ kind: "failed", message: "The Mantik service cannot be reached.", readAt: at(20) });
    expect(readText(s, now)).toBe("Not updated: The Mantik service cannot be reached. Showing what was read at 15:00:10.");
  });

  it("says a first read failed", () => {
    const s = readState({ hasData: false, dataUpdatedAt: 0, error: new Error("mantik web cannot be reached.") }, now, 15);
    expect(readText(s, now)).toBe("Not read: mantik web cannot be reached.");
  });
});
