import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { service } from "@/api/types.gen";
import { App } from "@/App";
import { forgetBook } from "@/lib/book";
import type { TableView } from "@/layout/search";
import { makeRouter } from "@/router";
import { BookSection, DepositsSection, FillsSection, HoldingsSection, OrdersSection } from "./Portfolio";
import input from "./testdata/portfolio-input.json";
import history from "./testdata/position-history.json";
import type { SectionProps } from "./types";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const records = (...ids: string[]) => ({ books: ids.map((ID) => ({ ID })) });
const views: Record<string, unknown> = {
  "evidence25-book-2": input.views.ready,
  "trial-book": { ...input.views.paused, Config: { ...input.views.paused.Config, ID: "trial-book" } },
};

/** serve answers the service's routes; a route that is missing fails the test. */
function serve(routes: Record<string, () => Response>) {
  // Both broker tables also read the book list. Default to no registered books.
  if (routes["/v1/broker-account"]) routes["/v1/trading-records"] ??= () => json(records());
  const fetch = vi.fn(async (path: string) => {
    const route = routes[path];
    if (!route) throw new Error(`unexpected request ${path}`);
    return route();
  });
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

const bookRoutes = (ids = ["evidence25-book-2", "trial-book"]) => ({
  "/v1/trading-records": () => json(records(...ids)),
  ...Object.fromEntries(ids.map((id) => [`/v1/capped-books/${id}/owner-view`, () => json(views[id])])),
});

function renderSection(View: (p: SectionProps) => React.ReactNode, view: TableView = {}, setView: SectionProps["setView"] = () => {}) {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <View everySeconds={15} view={view} setView={setView} />
    </QueryClientProvider>,
  );
}

describe("Portfolio sections", () => {
  afterEach(() => {
    cleanup();
    forgetBook();
    vi.unstubAllGlobals();
  });

  describe("Main portfolio overview", () => {
    const at = "2026-12-17T12:00:00Z";
    const stocks: service.OverviewVenue = {
      Limit: "$100.00", Settled: "$100.00", Locked: "$0.00", Unsettled: "$0.00", BookCash: "$79.85", Ceiling: "$69.85",
      Pending: "$20.15", Deployed: "$0.00", Deficit: "$0.00", Margin: "Cash only", BuyingPower: "Broker value unavailable",
      Commitments: [{ Strategy: "signal", Symbol: "TEST", Pending: "$20.15", Deployed: "$0.00", OpenRisk: "$4.00" }],
    };
    const paired: service.PortfolioOverview = {
      At: at, Policy: "main-v1", StockBook: "main-stocks", Authorized: "$100.00", Reserve: "$10.00", Committed: "$20.15",
      Uncommitted: "$69.85", Deficit: "$0.00", Spendable: "Unavailable until shared reservations are reconciled.",
      Stocks: stocks,
      Kalshi: { ...stocks, Pending: "$0.00", BookCash: "$75.00", Locked: "$25.00", Commitments: null, Margin: "No borrowing", BuyingPower: "Not applicable" },
      Strategies: [{ Strategy: "signal", Pending: "$20.15", Deployed: "$0.00", OpenRisk: "$4.00" }],
      AllocationProblem: "",
      Allocation: { At: at, Idle: "$66.85", Decisions: [
        { Opportunity: "new", Strategy: "signal", Venue: "alpaca_paper", Symbol: "TEST", Side: "buy", Status: "reduced", Cost: "$3.00", Risk: "$1.00", Reasons: ["strategy"] },
        { Opportunity: "old", Strategy: "signal", Venue: "alpaca_paper", Symbol: "TEST", Side: "buy", Status: "deferred", Cost: "$0.00", Risk: "$0.00", Reasons: ["entry_expired"] },
      ] },
    };
    const managed = {
      Mode: "Capped broker balance", Framework: "Cash account", AsOf: "2026-12-17T11:59:45Z",
      BrokerEquity: "$28,123.45", BrokerCash: "$22,000.00", BuyingPower: "$21,500.00",
      ManagedEquity: "$975.123456", Settled: "$425.10", Unsettled: "$85.40", Pending: "$25.30",
      NextSettlement: "2026-12-18", SettlementSource: "Paper ledger",
      Allocated: "$975.00", AvailableCash: "$399.80", Deployed: "$25.30", OpenRisk: "$7.10", StockRisk: true,
      RemainingRisk: "$42.10", DailyLoss: "$2.90", Drawdown: "2.49%", TradeRisk: "$4.25",
      StockLimit: "$575.00", KalshiLimit: "$400.00", Reason: "Entry refused because the broker snapshot is stale.",
    };

    it("separates broker balances from managed cash and risk, including the service's refusal", async () => {
      const fetch = serve({ ...bookRoutes(), "/v1/portfolio-overview": () => json({ ...paired, Managed: managed }) });
      renderSection(BookSection, { book: "trial-book" });
      fireEvent.click(screen.getByText("Main portfolio overview"));
      const capital = within(await screen.findByRole("region", { name: "Managed capital" }));
      const value = (label: string) => capital.getByText(label).nextElementSibling?.textContent;
      expect(screen.getByText("Risk available for new entries")).toBeTruthy();
      expect(screen.queryByText("Spendable capacity")).toBeNull();
      expect(value("Capital mode")).toBe(managed.Mode);
      expect(value("Account framework")).toBe(managed.Framework);
      expect(value("As of")).toBe(managed.AsOf);
      expect(value("Entry eligibility")).toBe(managed.Reason);
      expect(value("Broker equity")).toBe(managed.BrokerEquity);
      expect(value("Broker cash")).toBe(managed.BrokerCash);
      expect(value("Buying power")).toBe(managed.BuyingPower);
      expect(value("Managed equity")).toBe(managed.ManagedEquity);
      expect(value("Allocated across venues")).toBe(managed.Allocated);
      expect(value("Available venue cash")).toBe(managed.AvailableCash);
      expect(value("Open capital")).toBe(managed.Deployed);
      expect(value("Settled cash")).toBe(managed.Settled);
      expect(value("Unsettled cash")).toBe(managed.Unsettled);
      expect(value("Pending")).toBe(managed.Pending);
      expect(value("Next settlement")).toBe(managed.NextSettlement);
      expect(value("Settlement source")).toBe(managed.SettlementSource);
      expect(value("Remaining risk")).toBe(managed.RemainingRisk);
      expect(value("Open stressed risk")).toBe(managed.OpenRisk);
      expect(value("Daily loss")).toBe(managed.DailyLoss);
      expect(value("Drawdown")).toBe(managed.Drawdown);
      expect(value("Risk per trade")).toBe(managed.TradeRisk);
      expect(value("Stock limit")).toBe(managed.StockLimit);
      expect(value("Kalshi limit")).toBe(managed.KalshiLimit);
      expect(screen.getByText(/Unavailable until shared/)).toBeTruthy();
      expect(screen.getByText(/reduced.*strategy/)).toBeTruthy();
      expect(fetch.mock.calls.flat()).not.toContain("/v1/broker-account");
    });

    it("does not infer eligibility or substitute broker funds for missing values", async () => {
      const partial = { ...managed, ManagedEquity: "", Allocated: "", Reason: "  ", RemainingRisk: "$0.00", NextSettlement: undefined };
      serve({ ...bookRoutes(), "/v1/portfolio-overview": () => json({ ...paired, Managed: partial }) });
      renderSection(BookSection);
      fireEvent.click(screen.getByText("Main portfolio overview"));
      const capital = within(await screen.findByRole("region", { name: "Managed capital" }));
      for (const label of ["Managed equity", "Allocated across venues", "Entry eligibility", "Next settlement"]) {
        expect(capital.getByText(label).nextElementSibling?.textContent).toBe("Unavailable");
      }
      expect(capital.getByText("Remaining risk").nextElementSibling?.textContent).toBe("$0.00");
    });

    it("removes managed figures on stale reads and handles older responses without Managed", async () => {
      const client = new QueryClient();
      const path = "/v1/portfolio-overview";
      const snapshot = { ...paired, Managed: managed };
      serve({ ...bookRoutes(), [path]: () => json(snapshot) });
      render(<QueryClientProvider client={client}><BookSection everySeconds={15} view={{}} setView={() => {}} /></QueryClientProvider>);
      fireEvent.click(screen.getByText("Main portfolio overview"));
      await screen.findByText(managed.ManagedEquity);
      client.setQueryData([path], snapshot, { updatedAt: Date.now() - 60_000 });
      expect((await screen.findByRole("alert")).textContent).toContain("stale");
      expect(screen.queryByText(managed.ManagedEquity)).toBeNull();
      client.setQueryData([path], { ...paired, Managed: undefined });
      await screen.findByText("Authorized");
      expect(screen.queryByText(managed.BrokerCash)).toBeNull();
      expect(screen.getByText("Managed capital unavailable.")).toBeTruthy();
    });

    it("opens the bound portfolio independently of the selected book and drills into its stock book", async () => {
      const fetch = serve({ ...bookRoutes(), "/v1/portfolio-overview": () => json(paired) });
      const pick = vi.fn();
      renderSection(BookSection, { book: "trial-book" }, pick);
      await screen.findByRole("article", { name: "Paper book trial-book" });
      expect(fetch.mock.calls.flat()).not.toContain("/v1/portfolio-overview");
      fireEvent.click(screen.getByText("Main portfolio overview"));
      const panel = within(await screen.findByRole("dialog"));
      expect(await panel.findByText("Authorized")).toBeTruthy();
      expect(panel.getByText("Managed capital unavailable.")).toBeTruthy();
      expect(panel.getByText(/Unavailable until shared/)).toBeTruthy();
      expect(panel.getByText(/reduced.*strategy/)).toBeTruthy();
      expect(panel.getByText(/deferred.*entry expired/)).toBeTruthy();
      expect(panel.getByText(/signal · .* pending/)).toBeTruthy();
      expect(panel.getByText("Broker value unavailable")).toBeTruthy();
      expect(panel.getByText("Cash only")).toBeTruthy();
      expect(within(panel.getByRole("region", { name: "Kalshi simulation" })).getByText("$25.00")).toBeTruthy();
      fireEvent.click(panel.getByText("Commitments (1)"));
      expect(panel.getByText(/signal TEST · .* pending/)).toBeTruthy();
      fireEvent.click(panel.getByText("Open paper book main-stocks"));
      expect(pick).toHaveBeenCalledWith({ book: "main-stocks", row: undefined }, true);
      expect(fetch.mock.calls.flat()).not.toContain("/v1/broker-account");
    });

    it("drops earlier decisions after a policy change and hides totals when Kalshi goes offline", async () => {
      const client = new QueryClient();
      let response = () => json(paired);
      const path = "/v1/portfolio-overview";
      serve({ ...bookRoutes(), [path]: () => response() });
      render(<QueryClientProvider client={client}><BookSection everySeconds={15} view={{}} setView={() => {}} /></QueryClientProvider>);
      fireEvent.click(screen.getByText("Main portfolio overview"));
      await screen.findByText(/entry expired/);
      response = () => json({ ...paired, Policy: "main-v2", Strategies: null, Allocation: null, AllocationProblem: "Stale plan.",
        Stocks: { ...stocks, Commitments: [{ Strategy: "", Symbol: "", Pending: "$20.15", Deployed: "$0.00" }] } });
      await client.invalidateQueries({ queryKey: [path] });
      await screen.findByText(/main-v2/);
      expect(screen.getByText("Stale plan.")).toBeTruthy();
      expect(screen.queryByText(/entry expired/)).toBeNull();
      response = () => json({ error: "The bound Kalshi simulation is unavailable." }, 503);
      await client.invalidateQueries({ queryKey: [path] });
      expect((await screen.findByRole("alert")).textContent).toContain("Kalshi simulation is unavailable");
      expect(screen.queryByText("Authorized")).toBeNull();
    });
  });

  describe("Holdings and Orders", () => {
    it("compares the default book with the broker without displaying the account ID", async () => {
      serve({
        "/v1/broker-account": () => json(input.account.status),
        "/v1/trading-records": () => json({ books: [{ ID: "primary", BrokerAccountID: input.account.status.account_id }] }),
      });
      renderSection(HoldingsSection);
      expect(await screen.findByText(/primary uses this account/)).toBeTruthy();
      expect(document.body.textContent).not.toContain(input.account.status.account_id);
    });

    it.each([
      ["other", "other uses a different account."],
      ["unknown", "Cannot confirm which account unknown uses."],
      ["absent", "Paper book absent was not found."],
    ])("explains the selected book %s while retaining broker orders", async (book, message) => {
      serve({
        "/v1/broker-account": () => json(input.account.status),
        "/v1/trading-records": () => json({ books: [{ ID: "other", BrokerAccountID: "second-private-id" }, { ID: "unknown", BrokerAccountID: "" }] }),
      });
      renderSection(OrdersSection, { book });
      expect(await screen.findByText(message)).toBeTruthy();
      expect(screen.getByText("several")).toBeTruthy();
      expect(document.body.textContent).not.toContain("second-private-id");
    });

    it("keeps broker holdings visible if book metadata fails", async () => {
      serve({
        "/v1/broker-account": () => json(input.account.status),
        "/v1/trading-records": () => json({}, 503),
      });
      renderSection(HoldingsSection, { book: "trial-book" });
      expect(await screen.findByText("Paper book details unavailable.")).toBeTruthy();
      expect(screen.getByText("BTC/USD")).toBeTruthy();
    });

    it("Holdings reads the paper account and shows its facts above the positions", async () => {
      const fetch = serve({ "/v1/broker-account": () => json(input.account.status) });
      renderSection(HoldingsSection);
      expect(await screen.findByText("BTC/USD")).toBeTruthy();
      expect(fetch.mock.calls[0][0]).toBe("/v1/broker-account");
      const facts = screen.getByText("Buying power").closest("dl") as HTMLElement;
      expect(within(facts).getByText("$184,000.20")).toBeTruthy();
      expect(within(facts).getByText("-$65.50 (-0.07%)").className).toContain("text-tone-bad");
      expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Stock", "Shares", "Price", "Worth", "Gain or loss", "Share"]);
      expect(screen.getByText("4 rows")).toBeTruthy();
    });

    it("Holdings says when the account holds nothing", async () => {
      serve({ "/v1/broker-account": () => json({ ...input.accountClosed.status }) });
      renderSection(HoldingsSection);
      expect(await screen.findByText("The account holds nothing.")).toBeTruthy();
      expect(screen.getByText("trading blocked", { exact: false })).toBeTruthy();
    });

    it("Holdings and Orders say so when the service has no paper account", async () => {
      serve({ "/v1/broker-account": () => json({}, 404) });
      renderSection(HoldingsSection);
      expect(await screen.findByText("The service was started without an Alpaca paper account.")).toBeTruthy();
      cleanup();
      renderSection(OrdersSection);
      expect(await screen.findByText("The service was started without an Alpaca paper account.")).toBeTruthy();
    });

    it("Orders lists the recent orders with the terminal app's columns", async () => {
      serve({ "/v1/broker-account": () => json(input.account.status) });
      renderSection(OrdersSection);
      expect(await screen.findByText("several")).toBeTruthy();
      expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Sent", "Order", "Stock", "Shares", "Filled", "At", "Status"]);
      expect(screen.getByText("partially filled").className).not.toMatch(/text-tone-(good|bad|warn|dim)/);
      expect(screen.getByText("filled").className).toContain("text-tone-good");
      expect(screen.getByText("rejected").className).toContain("text-tone-bad");
    });

    it("says why the account could not be read, as the terminal app does", async () => {
      serve({ "/v1/broker-account": () => json({ error: "alpaca refused the key" }, 502) });
      renderSection(HoldingsSection);
      expect(await screen.findByText("Mantik HTTP 502: alpaca refused the key")).toBeTruthy();
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    });

    it("does not mistake an unreachable service for a failed account", async () => {
      serve({ "/v1/broker-account": () => json({ error: "cannot reach the Mantik service", code: "service_unreachable" }, 502) });
      renderSection(HoldingsSection);
      expect(await screen.findByText("The Mantik service cannot be reached.")).toBeTruthy();
    });
  });

  describe("the paper book", () => {
    it("shows the first book, its strategies with their state and the book's version", async () => {
      const fetch = serve(bookRoutes());
      renderSection(BookSection);
      const page = await screen.findByRole("article", { name: "Paper book evidence25-book-2" });
      expect(fetch.mock.calls.map((c) => c[0])).toEqual(["/v1/trading-records", "/v1/capped-books/evidence25-book-2/owner-view"]);
      expect(within(page).getByText("ready").className).toContain("text-tone-good");
      expect(within(page).getByText("1.2K")).toBeTruthy(); // changes recorded
      const strategies = within(page).getByRole("region", { name: "Strategies" });
      expect(within(strategies).getAllByText("Status").map((label) => label.nextElementSibling?.textContent)).toEqual(["active", "paused", "retired"]);
      expect(within(strategies).getByText("$1,200.00 allocated within cap")).toBeTruthy();
      expect(within(page).getByRole("region", { name: "Safety brakes" })).toBeTruthy();
    });

    it("shows the book in the URL without waiting for the list, and a book that is not halted or paused as ready", async () => {
      const fetch = serve(bookRoutes());
      renderSection(BookSection, { book: "trial-book" });
      expect(await screen.findByRole("article", { name: "Paper book trial-book" })).toBeTruthy();
      expect(fetch.mock.calls.map((c) => c[0])).toContain("/v1/capped-books/trial-book/owner-view");
      expect(fetch.mock.calls.map((c) => c[0])).not.toContain("/v1/capped-books/evidence25-book-2/owner-view");
    });

    it("lets the reader switch between books, keeping the choice in the URL", async () => {
      serve(bookRoutes());
      const setView = vi.fn();
      renderSection(BookSection, { row: "x" }, setView);
      const picker = await screen.findByRole("group", { name: "Paper book" });
      expect(within(picker).getByRole("button", { name: "evidence25-book-2" }).getAttribute("aria-pressed")).toBe("true");
      within(picker).getByRole("button", { name: "trial-book" }).click();
      expect(setView).toHaveBeenCalledWith({ book: "trial-book", row: undefined }, true);
    });

    it("offers no choice when there is only one book", async () => {
      serve(bookRoutes(["evidence25-book-2"]));
      renderSection(BookSection);
      await screen.findByRole("article", { name: "Paper book evidence25-book-2" });
      expect(screen.queryByRole("group", { name: "Paper book" })).toBeNull();
    });

    it("says there is no paper book yet, as the terminal app does", async () => {
      serve({ "/v1/trading-records": () => json(records()) });
      renderSection(BookSection);
      expect(await screen.findByText("there is no paper book yet")).toBeTruthy();
      cleanup();
      serve({ "/v1/trading-records": () => json({}, 404) });
      renderSection(FillsSection);
      expect(await screen.findByText("there is no paper book yet")).toBeTruthy();
    });

    it("says when the book in the URL is not one the service has, and still offers the others", async () => {
      serve(bookRoutes());
      renderSection(BookSection, { book: "gone" });
      expect(await screen.findByText(/The service has no paper book “gone”\. It has: evidence25-book-2, trial-book\./)).toBeTruthy();
      expect(screen.getByRole("button", { name: "trial-book" })).toBeTruthy();
    });

    it("says when the list of books cannot be read, and tries again", async () => {
      const answers = [() => json({ error: "no" }, 500), () => json(records("evidence25-book-2"))];
      serve({ "/v1/trading-records": () => answers.shift()!(), "/v1/capped-books/evidence25-book-2/owner-view": () => json(views["evidence25-book-2"]) });
      renderSection(BookSection);
      expect(await screen.findByText("The Mantik service said: no")).toBeTruthy();
      screen.getByRole("button", { name: "Try again" }).click();
      expect(await screen.findByRole("article", { name: "Paper book evidence25-book-2" })).toBeTruthy();
    });

    it("Fills lists the book's fills, newest first", async () => {
      const fetch = serve(bookRoutes());
      renderSection(FillsSection);
      expect(await screen.findByText("QQQ")).toBeTruthy();
      expect(fetch.mock.calls.map((c) => c[0])).toContain("/v1/capped-books/evidence25-book-2/owner-view");
      expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["When", "Order", "Stock", "Shares", "Price", "Total", "Fee", "Strategy"]);
      const rows = screen.getAllByRole("row").slice(1);
      expect(rows.map((r) => r.getAttribute("data-key"))).toEqual(["fill-3", "fill-2", "fill-1"]);
    });

    it("Fills and Deposits follow the book in the URL", async () => {
      const fetch = serve(bookRoutes());
      renderSection(DepositsSection, { book: "evidence25-book-2" });
      expect(await screen.findByText("deposit-2")).toBeTruthy();
      expect(screen.getByText("bank receipt 123")).toBeTruthy();
      expect(screen.getByText("the book's own schedule")).toBeTruthy();
      cleanup();
      fetch.mockClear();
      renderSection(DepositsSection, { book: "trial-book" });
      expect(await screen.findByText("The paper book has received no deposits.")).toBeTruthy();
      expect(fetch.mock.calls.map((c) => c[0])).toContain("/v1/capped-books/trial-book/owner-view");
    });

    it("says when the book has traded nothing", async () => {
      serve(bookRoutes());
      renderSection(FillsSection, { book: "trial-book" });
      expect(await screen.findByText("The paper book has traded nothing yet.")).toBeTruthy();
    });
  });
});

describe("Portfolio in the app", () => {
  beforeEach(() => {
    vi.spyOn(window, "scrollTo").mockImplementation(() => {});
  });
  afterEach(() => {
    cleanup();
    forgetBook();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  function renderAt(url: string) {
    const router = makeRouter(createMemoryHistory({ initialEntries: [url] }));
    render(<App router={router} queryClient={new QueryClient()} />);
    return router;
  }

  it("uses the named book on a direct Orders link even when it is not the first book", async () => {
    serve({
      "/v1/broker-account": () => json(input.account.status),
      "/v1/trading-records": () => json({ books: [
        { ID: "first", BrokerAccountID: "another" },
        { ID: "second", BrokerAccountID: input.account.status.account_id },
      ] }),
    });
    renderAt("/portfolio/orders?book=second");
    expect(await screen.findByText("second uses this account.")).toBeTruthy();
    expect(screen.getByText(/configured Alpaca paper account/)).toBeTruthy();
  });

  it("keeps the broker account fixed after switching books and following the Holdings link", async () => {
    serve({
      ...bookRoutes(),
      "/v1/broker-account": () => json(input.account.status),
      "/v1/trading-records": () => json({ books: [
        { ID: "evidence25-book-2", BrokerAccountID: input.account.status.account_id },
        { ID: "trial-book", BrokerAccountID: "another" },
      ] }),
    });
    renderAt("/portfolio/book");
    const picker = await screen.findByRole("group", { name: "Paper book" });
    within(picker).getByRole("button", { name: "trial-book" }).click();
    await screen.findByRole("article", { name: "Paper book trial-book" });
    const sections = screen.getByRole("navigation", { name: "Portfolio sections" });
    within(sections).getByRole("link", { name: "Holdings" }).click();
    expect(await screen.findByText("trial-book uses a different account.")).toBeTruthy();
    expect(screen.getByText("BTC/USD")).toBeTruthy();
  });

  it("opens a holding to its position and a link to the stock's page", async () => {
    serve({ "/v1/broker-account": () => json(input.account.status) });
    const router = renderAt("/portfolio/account?row=SPY");
    const opened = await screen.findByRole("region", { name: "SPY" });
    const link = within(opened).getByRole("link", { name: "Open SPY" });
    expect(link.getAttribute("href")).toBe("/stocks/SPY");
    expect(within(opened).getByText("current price")).toBeTruthy();
    expect(router.state.location.href).toBe("/portfolio/account?row=SPY");
  });

  it("links an order to its stock, and an order for several stocks to none", async () => {
    serve({ "/v1/broker-account": () => json(input.account.status) });
    renderAt("/portfolio/orders");
    const rows = await screen.findAllByRole("row");
    const key = (text: string) => rows.find((r) => r.textContent?.includes(text))!;
    expect(key("several").getAttribute("data-key")).toMatch(/^\d+ 1$/);
    key("AAPL").click();
    expect(await screen.findByRole("link", { name: "Open AAPL" })).toBeTruthy();
    key("several").click();
    await screen.findByRole("region", { name: "Order" });
    expect(screen.queryByRole("link", { name: /^Open / })).toBeNull();
  });

  it("opens an individual main portfolio fill with a trial book selected", async () => {
    const fetch = serve({ "/v1/position-history": () => json(history) });
    const router = renderAt("/portfolio/position-history?book=trial-book");
    (await screen.findByText("Exit fill")).click();
    const detail = await screen.findByRole("region", { name: /TEST.*Partial exit/ });
    expect(within(detail).getByText("-$0.2005")).toBeTruthy();
    expect(router.state.location.search).toMatchObject({ book: "trial-book", row: "TEST/9" });
    expect(fetch.mock.calls.flat()).toContain("/v1/position-history");
  });

  it("carries the chosen book to the other Portfolio sections, and only there", async () => {
    serve(bookRoutes());
    const router = renderAt("/portfolio/book");
    const picker = await screen.findByRole("group", { name: "Paper book" });
    within(picker).getByRole("button", { name: "trial-book" }).click();
    await waitFor(() => expect(router.state.location.href).toBe("/portfolio/book?book=trial-book"));
    await screen.findByRole("article", { name: "Paper book trial-book" });
    const sections = screen.getByRole("navigation", { name: "Portfolio sections" });
    expect(within(sections).getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual([
      "/portfolio/account?book=trial-book",
      "/portfolio/orders?book=trial-book",
      "/portfolio/book?book=trial-book",
      "/portfolio/fills?book=trial-book",
      "/portfolio/deposits?book=trial-book",
      "/portfolio/position-history?book=trial-book",
    ]);
    within(sections).getByRole("link", { name: "Fills" }).click();
    expect(await screen.findByText("The paper book has traded nothing yet.")).toBeTruthy();
    expect(router.state.location.href).toBe("/portfolio/fills?book=trial-book");
  });
});
