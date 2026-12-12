// The terminal app's tabs and sections, in its order (web/src/tabs.json), and
// the ones the web app has built (web/src/sections.json). TestWebTabsMatchTerminal
// and TestWebSectionsManifest in internal/cli check both against tuiTabs().
import sectionsJson from "@/sections.json";
import tabsJson from "@/tabs.json";

export interface SectionInfo {
  id: string;
  title: string;
}

export interface TabInfo {
  id: string;
  title: string;
  sections: SectionInfo[];
}

export interface BuiltSection {
  tab: string;
  section: string;
  /** everySeconds is the terminal app's refresh interval (tuiSection.every). */
  everySeconds: number;
  /** actions are the terminal app's action keys the web app has. */
  actions: string[];
}

export const tabs: TabInfo[] = tabsJson;
export const builtSections: BuiltSection[] = sectionsJson;

export function findSection(tab: string, section: string): { tab: TabInfo; section: SectionInfo } | undefined {
  const t = tabs.find((x) => x.id === tab);
  const s = t?.sections.find((x) => x.id === section);
  return t && s ? { tab: t, section: s } : undefined;
}

export function builtSection(tab: string, section: string): BuiltSection | undefined {
  return builtSections.find((b) => b.tab === tab && b.section === section);
}
