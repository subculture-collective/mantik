import type { TableView } from "@/layout/search";

/** SectionProps is what every section view receives from the page. */
export interface SectionProps {
  /** everySeconds is the section's refresh interval from sections.json. */
  everySeconds: number;
  view: TableView;
  /** setView changes the URL's view; push adds a history entry. */
  setView: (patch: Partial<TableView>, push?: boolean) => void;
}
