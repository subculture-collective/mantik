// The sections the web app has built, by "tab/section". sections.json must
// list exactly these (registry.test.ts), and the Go parity test compares
// sections.json with the terminal app.
import type { ComponentType } from "react";
import { HealthSection } from "./Health";
import { BookSection, DepositsSection, FillsSection, HoldingsSection, OrdersSection } from "./Portfolio";
import type { SectionProps } from "./types";

export const sectionViews: Record<string, ComponentType<SectionProps>> = {
  "portfolio/account": HoldingsSection,
  "portfolio/orders": OrdersSection,
  "portfolio/book": BookSection,
  "portfolio/fills": FillsSection,
  "portfolio/deposits": DepositsSection,
  "system/health": HealthSection,
};
