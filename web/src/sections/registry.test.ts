import { describe, expect, it } from "vitest";
import { builtSections, tabs } from "@/layout/tabs";
import { sectionViews } from "./registry";

describe("sections.json", () => {
  it("lists exactly the sections the web app has built", () => {
    expect(builtSections.map((s) => `${s.tab}/${s.section}`).sort()).toEqual(Object.keys(sectionViews).sort());
  });

  it("names only sections that tabs.json has", () => {
    for (const s of builtSections) {
      expect(tabs.find((t) => t.id === s.tab)?.sections.some((x) => x.id === s.section)).toBe(true);
    }
  });
});
