import { describe, expect, it } from "vitest";
import phases from "./testdata/market-phases.json";
import { phaseAt } from "./market";

describe("phaseAt", () => {
  it("gives Go's phase for every instant in the fixture", () => {
    const wrong = phases.filter((p) => phaseAt(new Date(p.at)) !== p.phase).map((p) => `${p.at}: Go ${p.phase}, web ${phaseAt(new Date(p.at))}`);
    expect(wrong).toEqual([]);
    expect(phases.length).toBeGreaterThan(200);
  });
});
