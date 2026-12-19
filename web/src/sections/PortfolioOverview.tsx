import { useState } from "react";
import type { service } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { useServiceRead } from "@/lib/api";
import { readState } from "@/lib/status";
import { useNow } from "@/lib/useNow";
import { Facts } from "@/table/Facts";
import type { Fact } from "@/table/pane";

type Props = { everySeconds: number; pick: (book: string) => void };

export function PortfolioOverview({ everySeconds, pick }: Props) {
  const [open, setOpen] = useState(false);
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <Button aria-haspopup="dialog" aria-expanded={open} className="m-2 self-start" size="sm" variant="outline" onClick={() => setOpen(true)}>
        Main portfolio overview
      </Button>
      <DialogContent className="max-h-[90dvh] overflow-y-auto text-sm [overflow-wrap:anywhere] sm:max-w-3xl">
        <DialogTitle>Main paper portfolio</DialogTitle>
        <DialogDescription>
          Alpaca paper stocks and simulated Kalshi contracts settle separately. This view excludes rehearsal and qualification results.
          Holdings and Orders still read the configured Alpaca paper account.
        </DialogDescription>
        <OverviewRead everySeconds={everySeconds} pick={(book) => { setOpen(false); pick(book); }} />
      </DialogContent>
    </Dialog>
  );
}

function OverviewRead({ everySeconds, pick }: Props) {
  const query = useServiceRead<service.PortfolioOverview>("/v1/portfolio-overview", everySeconds);
  const { data, dataUpdatedAt, error } = query;
  const state = readState({ hasData: !!data, dataUpdatedAt, error }, useNow(), everySeconds);
  // React Query retains the previous result after a failed refresh.
  if (state.kind !== "fresh" || !data || !query.isFetchedAfterMount) {
    if (state.kind === "failed" || state.kind === "stale") {
      return (
        <div role="alert" className="space-y-2">
          <p className="text-tone-warn">{state.kind === "failed" ? state.message : "The last read is stale."} Capital unavailable.</p>
          <Button variant="outline" size="sm" onClick={() => void query.refetch()}>Try again</Button>
        </div>
      );
    }
    return <p>Reading both books…</p>;
  }
  return (
    <>
      {data.Managed ? <ManagedCapital capital={data.Managed} /> : <p className="text-tone-dim">Managed capital unavailable.</p>}
      <section>
        <h3 className="font-semibold">Policy {data.Policy} · {data.At}</h3>
        <Facts facts={[
          { label: "Authorized", text: data.Authorized },
          { label: "Protected reserve", text: data.Reserve },
          { label: "Committed", text: data.Committed },
          { label: "Uncommitted", text: data.Uncommitted },
          deficit(data.Deficit),
          { label: data.Managed?.StockRisk ? "Risk available for new entries" : "Spendable capacity", text: data.Spendable, tone: "warn" },
        ]} />
        <p className="mt-2 text-tone-dim">Uncommitted budget excludes the reserve, pending orders and open cost. Each ceiling also depends on unlocked settled cash and the venue limit. The ceilings overlap. Never add them.</p>
      </section>
      <div className="grid gap-4 border-y py-3 sm:grid-cols-2">
        <div>
          <Venue title="Alpaca paper stocks" venue={data.Stocks} />
          {data.StockBook && <Button className="mt-2 max-w-full whitespace-normal" variant="outline" size="sm" onClick={() => pick(data.StockBook)}>Open paper book {data.StockBook}</Button>}
        </div>
        <div>
          <Venue title="Kalshi simulation" venue={data.Kalshi} />
          <p className="mt-2 text-tone-dim">Cash outside the promoted sleeve stays locked. A pause also locks the sleeve’s free cash.</p>
        </div>
      </div>
      <section>
        <h3 className="font-semibold">Strategy commitments</h3>
        {data.Allocation ? (
          <>
            {data.Strategies?.map((s) => <p key={s.Strategy}>{s.Strategy} · {s.Pending} pending · {s.Deployed} deployed · {s.OpenRisk} open risk</p>) ?? <p>No open commitments.</p>}
            <h3 className="mt-3 font-semibold">Offline allocation · {data.Allocation.At}</h3>
            <p>These proposals reserve nothing. The plan leaves {data.Allocation.Idle} unallocated.</p>
            <ol className="mt-2 space-y-2">
              {data.Allocation.Decisions?.map((d) => (
                <li key={d.Opportunity}>
                  <strong>{d.Strategy} · {d.Symbol} {d.Side}</strong> · {d.Venue === "alpaca_paper" ? "Alpaca paper" : d.Venue === "kalshi_sim" ? "Kalshi simulation" : "Unknown venue"}
                  <p>{d.Opportunity} · {d.Status} · {d.Cost} capital · {d.Risk} risk · {d.Reasons?.map(explain).join(", ")}</p>
                </li>
              ))}
            </ol>
          </>
        ) : <p className="text-tone-warn">{data.AllocationProblem}</p>}
      </section>
    </>
  );
}

function ManagedCapital({ capital: m }: { capital: service.ManagedOverview }) {
  const fact = (label: string, value: string): Fact => ({ label, text: value?.trim() || "Unavailable" });
  return (
    <section aria-label="Managed capital" className="space-y-2 border-b pb-3">
      <h3 className="font-semibold">Managed capital</h3>
      <Facts facts={[{ ...fact("Entry eligibility", m.Reason), tone: "warn" }]} />
      <div className="grid gap-3 tabular-nums sm:grid-cols-2">
        <div>
          <h4 className="font-medium">Capital policy</h4>
          <Facts facts={[
            fact("Capital mode", m.Mode),
            fact("Account framework", m.Framework),
            fact("As of", m.AsOf),
          ]} />
        </div>
        <div>
          <h4 className="font-medium">Broker account</h4>
          <Facts facts={[
            fact("Broker equity", m.BrokerEquity),
            fact("Broker cash", m.BrokerCash),
            fact("Buying power", m.BuyingPower),
          ]} />
        </div>
        <div>
          <h4 className="font-medium">Managed funds</h4>
          <Facts facts={[
            fact("Managed equity", m.ManagedEquity),
            fact("Allocated across venues", m.Allocated),
            fact("Available venue cash", m.AvailableCash),
            fact("Open capital", m.Deployed),
            fact("Settled cash", m.Settled),
            fact("Unsettled cash", m.Unsettled),
            fact("Pending", m.Pending),
            fact("Next settlement", m.NextSettlement),
            fact("Settlement source", m.SettlementSource),
          ]} />
        </div>
        <div>
          <h4 className="font-medium">Risk and limits</h4>
          <Facts facts={[
            fact("Open stressed risk", m.OpenRisk),
            fact("Remaining risk", m.RemainingRisk),
            fact("Risk per trade", m.TradeRisk),
            fact("Daily loss", m.DailyLoss),
            fact("Drawdown", m.Drawdown),
            fact("Stock limit", m.StockLimit),
            fact("Kalshi limit", m.KalshiLimit),
          ]} />
        </div>
      </div>
      <p className="text-tone-dim">{m.StockRisk ? "Stock risk measures the retained protective-loss estimate including fees." : "This policy charges stocks at their full entry cost because it has no retained protective-loss estimate."} Kalshi risk is its full maximum loss. Capital, venue cash and risk limits each restrict new entries.</p>
    </section>
  );
}

function explain(reason: string) {
  switch (reason) {
    case "strategy": return "strategy limit";
    case "instrument": return "instrument limit";
    case "portfolio_after_reserve": return "shared budget after reserve";
    case "venue_cash": return "settled venue cash";
    case "trade_risk": return "risk per trade";
    case "remaining_risk": return "remaining portfolio risk";
    case "invalid_stock_risk": return "missing or invalid protective-loss evidence";
    case "risk_incubation_pool": return "experimental-book allowance";
    case "shared_depth": return "remaining contracts or shares at the quoted price";
    case "request_met": return "full request fits the limits";
    default: return reason.startsWith("group/") ? `correlation limit for ${reason.slice(6)}` : reason.replaceAll("_", " ");
  }
}

function deficit(text: string): Fact {
  return { label: "Deficit", text, tone: text === "$0.00" ? "none" : "bad" };
}

function Venue({ title, venue: v }: { title: string; venue: service.OverviewVenue }) {
  return (
    <section aria-label={title}>
      <h3 className="font-semibold">{title}</h3>
      <Facts facts={[
        { label: "Venue limit", text: v.Limit },
        { label: "Pending", text: v.Pending },
        { label: "Open cost", text: v.Deployed },
        deficit(v.Deficit),
        { label: "Settled cash", text: v.Settled },
        { label: "Unsettled", text: v.Unsettled },
        { label: "Locked", text: v.Locked },
        { label: "Unlocked in book", text: v.BookCash },
        { label: "Book ceiling", text: v.Ceiling },
        { label: "Buying power", text: v.BuyingPower },
        { label: "Margin", text: v.Margin },
      ]} />
      {v.Commitments && <details className="mt-2">
        <summary className="cursor-pointer">Commitments ({v.Commitments.length})</summary>
        {v.Commitments.map((c, i) => <p key={i}>{c.Strategy || "Unattributed"} {c.Symbol} · {c.Pending} pending · {c.Deployed} deployed · {c.OpenRisk} open risk</p>)}
      </details>}
    </section>
  );
}
