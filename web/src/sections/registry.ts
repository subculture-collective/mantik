// The sections the web app has built, by "tab/section". sections.json must
// list exactly these (registry.test.ts), and the Go parity test compares
// sections.json with the terminal app.
import type { ComponentType } from "react";
import { ActivitySection } from "./Activity";
import { BriefsSection } from "./Briefs";
import { CollectorSection } from "./Collector";
import { DataSection } from "./Data";
import { ForwardTrialsSection, TrialAdmissionsSection } from "./ForwardTrials";
import { HealthSection } from "./Health";
import { HomeSection } from "./Home";
import { InvestigationsSection } from "./Investigations";
import { KalshiBookSection, KalshiCalibrationSection, KalshiForecastsSection, KalshiMarketsSection, KalshiOpportunitiesSection } from "./Kalshi";
import { LimitsSection } from "./Limits";
import { AllStocksSection, ScanSection } from "./Market";
import { BookSection, DepositsSection, FillsSection, HoldingsSection, OrdersSection } from "./Portfolio";
import { PositionHistorySection } from "./PositionHistory";
import { ProblemsSection } from "./Problems";
import { OpenedSection, RecordListsSection } from "./Records";
import { CasesSection, MethodsSection, NewsCasesSection, QuestionsSection, TrialsSection } from "./ResearchRecords";
import { CommandsSection, OutputSection, StartSection } from "./Runs";
import { ServicesSection } from "./Services";
import { StocksSection } from "./Stocks";
import { AccountsSection, InsiderSection, PostsSection, ResearchStartedSection } from "./Social";
import { TheoriesSection, TheoryOutcomesSection } from "./Theories";
import { DecisionsSection, GatesSection, IdeasSection, WindowsSection } from "./Trading";
import type { SectionProps } from "./types";

export const sectionViews: Record<string, ComponentType<SectionProps>> = {
  "home/home": HomeSection,
  "stocks/stocks": StocksSection,
  "stocks/scan": ScanSection,
  "stocks/all": AllStocksSection,
  "portfolio/account": HoldingsSection,
  "portfolio/orders": OrdersSection,
  "portfolio/book": BookSection,
  "portfolio/fills": FillsSection,
  "portfolio/deposits": DepositsSection,
  "portfolio/position-history": PositionHistorySection,
  "social/accounts": AccountsSection,
  "social/posts": PostsSection,
  "social/research": ResearchStartedSection,
  "social/insider": InsiderSection,
  "social/limits": LimitsSection,
  "trading/windows": WindowsSection,
  "trading/forward-trials": ForwardTrialsSection,
  "trading/trial-admissions": TrialAdmissionsSection,
  "trading/collector": CollectorSection,
  "trading/strategies": GatesSection,
  "trading/ideas": IdeasSection,
  "trading/decisions": DecisionsSection,
  "research/notes": InvestigationsSection,
  "research/theories": TheoriesSection,
  "research/theory-outcomes": TheoryOutcomesSection,
  "research/briefs": BriefsSection,
  "research/cases": CasesSection,
  "research/news": NewsCasesSection,
  "research/questions": QuestionsSection,
  "research/trials": TrialsSection,
  "research/methods": MethodsSection,
  "system/health": HealthSection,
  "system/problems": ProblemsSection,
  "system/services": ServicesSection,
  "system/data": DataSection,
  "system/activity": ActivitySection,
  "runs/start": StartSection,
  "runs/jobs": OutputSection,
  "runs/commands": CommandsSection,
  "records/lists": RecordListsSection,
  "records/list": OpenedSection,
  "kalshi/markets": KalshiMarketsSection,
  "kalshi/forecasts": KalshiForecastsSection,
  "kalshi/calibration": KalshiCalibrationSection,
  "kalshi/book": KalshiBookSection,
  "kalshi/opportunities": KalshiOpportunitiesSection,
};
