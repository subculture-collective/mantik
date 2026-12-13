// Kalshi › Markets, Forecasts, Calibration, Book and Opportunities, copied
// from internal/cli/tui_kalshi.go. TestWebKalshiFixture writes the service's
// answers to testdata/kalshi.json and Go's rows, heads and empty texts to
// testdata/kalshi-rows.json, and kalshi.test.ts expects the same here.
// Kalshi paper money is its own: nothing here is added to the portfolio or
// compared with SPY, and a rehearsal sleeve earns no credit.
import type { kalshi, service } from "@/api/types.gen";
import { fixed, percent, plainText, plural } from "@/lib/money";
import { compareText, timeCell, type Cell, type Detail, type Pane, type Part, type Row } from "@/table/pane";
import { jsonTime } from "@/lib/fields";
import { dateTime } from "./trading-words";
import { longTime } from "@/lib/time";

/** kalshiNote ends every Kalshi head: what these numbers are not. */
export const kalshiNote = "Paper money in a separate book. It is not in the portfolio totals or the SPY comparison, and nothing here reaches Kalshi.";

/** kalshiMoney writes microdollars as dollars, with at least two decimals. */
export function kalshiMoney(micros: number): string {
  const sign = micros < 0 ? "-" : "";
  const m = BigInt(Math.abs(micros));
  let s = `${m / 1000000n}.${(m % 1000000n).toString().padStart(6, "0")}`.replace(/0+$/, "");
  const decimals = s.length - s.indexOf(".") - 1;
  if (decimals < 2) s += "0".repeat(2 - decimals);
  return `${sign}$${s}`;
}

/** Unavailable is a service that has no such route: a 404 in the terminal
 * app is a pane with its own empty text. */
export interface Unavailable {
  unavailable: string;
}

/** unavailablePane is the terminal app's one-column "Record" pane. */
export function unavailablePane(text: string): Pane {
  return { columns: [{ id: "record", title: "Record" }], rows: [], empty: text };
}

const text = (s: string): Cell => ({ text: plainText(s) });
const tone = (s: string, t: Cell["tone"]): Cell => ({ text: s, tone: t });
const num = (s: string, v: number): Cell => ({ text: s, num: v });

/** goTime is a time as Go's Format("2 Jan 2006 15:04") writes it. */
const stamp = (iso: string) => dateTime(iso);

/** kalshiTimeCell is the terminal app's kalshiTimeCell: a time string the
 * service sent as it got it, kept as text when it is not one. */
function kalshiTimeCell(s: string, now: Date): Cell {
  return jsonTime(s) ? timeCell(s, now) : text(s);
}

// --- Markets -----------------------------------------------------------------

export function kalshiMarketsPane(r: service.KalshiMarkets | Unavailable, now: Date): Pane {
  if ("unavailable" in r) return unavailablePane(r.unavailable);
  const markets = r.markets ?? [];
  let head = `${plural(r.total, "market")} collected, each as last seen.`;
  if (r.total > markets.length) head += ` The first ${markets.length} are listed, newest first.`;
  const rows: Row[] = markets.map((m) => ({
    key: m.ticker,
    cells: [text(m.ticker), text(m.status), kalshiTimeCell(m.close_time, now), text(m.event_ticker), text(m.title)],
    detail: {
      title: plainText(m.title),
      parts: [
        {
          facts: [
            ["Market", m.ticker],
            ["Series", m.series_ticker],
            ["Event", m.event_ticker],
            ["Status", m.status],
            ["Closes", m.close_time],
            ["Expires", m.expiration_time],
            ["Resolves from", m.resolution_source ?? ""],
            ["Last seen", stamp(m.observed_at)],
            ["Record", m.sha256],
          ],
        },
      ],
    },
  }));
  return {
    columns: [
      { id: "market", title: "Market" },
      { id: "status", title: "Status", width: 9 },
      { id: "closes", title: "Closes", width: 13 },
      { id: "event", title: "Event", width: 24, optional: true },
      { id: "title", title: "Title", optional: true },
    ],
    rows,
    empty: "No Kalshi market is collected. Run the service with --kalshi-collect.",
    headLines: [[{ text: head, tone: "dim" }]],
  };
}

// --- Forecasts ---------------------------------------------------------------

export function kalshiForecastsPane(r: service.KalshiForecasts | Unavailable, now: Date): Pane {
  if ("unavailable" in r) return unavailablePane(r.unavailable);
  const forecasts = r.forecasts ?? [];
  const settled = forecasts.filter((f) => f.settled).length;
  const head = `${plural(r.total, "forecast")} stored, ${settled} settled of the ${forecasts.length} listed. The Brier score is the squared gap between the chance and what happened: 0 is perfect, 0.25 is a coin flip. A forecast earns no credit until the calibration holds up.`;
  const rows: Row[] = forecasts.map((f) => {
    let outcome = tone("pending", "dim");
    let brier = num("—", 0);
    if (f.settled && f.yes !== undefined) {
      outcome = f.yes ? tone("yes", "good") : tone("no", "none");
      if (f.brier !== undefined) brier = num(fixed(f.brier, 3), f.brier);
    }
    const facts: [string, string][] = [
      ["Market", f.market_ticker],
      ["Model", f.model_version],
      ["Chance yes", percent(f.probability * 100)],
      ["Forecast for", stamp(f.as_of)],
      ["Market closes", stamp(f.close_time)],
      ["Stored", stamp(f.recorded_at)],
      ["Record", f.id],
    ];
    if (f.settled && f.yes !== undefined) {
      facts.push(["Outcome", f.yes ? "yes" : "no"]);
      if (f.brier !== undefined) facts.push(["Brier score", fixed(f.brier, 4)]);
    } else {
      facts.push(["Outcome", "not settled yet"]);
    }
    return {
      key: f.id,
      cells: [timeCell(f.recorded_at, now), text(f.market_ticker), num(percent(f.probability * 100), f.probability), outcome, brier, text(f.model_version)],
      detail: { title: plainText(f.market_ticker), parts: [{ facts }] },
    };
  });
  return {
    columns: [
      { id: "forecast", title: "Forecast", width: 13 },
      { id: "market", title: "Market" },
      { id: "chance", title: "Chance yes", width: 10, right: true },
      { id: "outcome", title: "Outcome", width: 9 },
      { id: "brier", title: "Brier", width: 7, right: true },
      { id: "model", title: "Model", width: 26, optional: true },
    ],
    rows,
    empty: "No Kalshi forecast is stored. Run the service with --kalshi-weather.",
    headLines: [[{ text: head, tone: "dim" }]],
  };
}

// --- Calibration -------------------------------------------------------------

/** weatherModelVersions are the reports the terminal app reads, in its
 * order, with the route of each. Versions are never pooled. */
export const calibrationRoutes = [
  { version: "daily-high-normal-v1", path: "/v1/kalshi/calibration" },
  { version: "daily-high-normal-v2", path: "/v1/kalshi/calibration/daily-high-normal-v2" },
];

/** CalibrationAnswer is each version's report, null where the service has
 * none. */
export type CalibrationAnswer = (kalshi.WeatherCalibration | null)[];

export interface CalibrationPage {
  title: string;
  note: string;
  reports: { version: string; facts: [string, string][]; buckets: string[] }[];
  /** none is said when the service has no calibration route. */
  none?: string;
}

const pad3 = (s: string) => s.padStart(3, " ");

/** calibrationPage is kalshiCalibrationLines without the wrapping. */
export function calibrationPage(reports: CalibrationAnswer): CalibrationPage {
  const page: CalibrationPage = {
    title: "Weather model calibration",
    note: `Each report scores a model version on its earliest stored forecast per market, once Kalshi settled it. Versions are never pooled. ${kalshiNote}`,
    reports: [],
  };
  for (const r of reports) {
    if (!r) continue;
    const brier = r.BrierScore === null ? "no settled forecast yet" : fixed(r.BrierScore, 4);
    const buckets: string[] = [];
    for (const b of r.Buckets ?? []) {
      if (b.Count === 0) continue;
      let line = `${pad3(fixed(b.Lower * 100, 0))}% to ${pad3(fixed(b.Upper * 100, 0))}%  ${plural(b.Count, "forecast")}`;
      if (b.MeanProbability !== null && b.ObservedFrequency !== null) {
        line += `, said ${percent(b.MeanProbability * 100)}, came true ${percent(b.ObservedFrequency * 100)}`;
      }
      buckets.push(line);
    }
    page.reports.push({
      version: r.ModelVersion,
      facts: [
        ["Forecasts", String(r.Predictions)],
        ["Settled", String(r.Settled)],
        ["Pending", String(r.Pending)],
        ["Brier score", brier],
        ["As of", stamp(r.AsOf)],
      ],
      buckets,
    });
  }
  if (page.reports.length === 0) page.none = "The service has no calibration route.";
  return page;
}

// --- Book --------------------------------------------------------------------

const kalshiRecipe = (identity: string | undefined) => (!identity ? "none" : [...identity].length > 12 ? [...identity].slice(0, 11).join("") + "…" : identity);

/** dayTime is Go's Format("2 Jan 15:04"). */
const dayTime = (iso: string) => longTime(new Date(iso)).replace(/ \d{4}/, "").slice(0, -3);

const lines = (heading: string, items: string[]): Part => ({ heading, lines: items.map((t) => ({ kind: "text" as const, text: t })) });

/** kalshiSleeveDetail is kalshiSleeveLines: the sleeve's facts, positions,
 * intents, fills and settlements. */
export function kalshiSleeveDetail(s: service.KalshiSleeveView): Detail {
  const positions = s.positions ?? {};
  const keys = Object.keys(positions).sort(compareText);
  const intents = s.intents ?? [];
  const fills = s.fills ?? [];
  const settlements = s.settlements ?? [];
  return {
    title: `Sleeve ${plainText(s.id)}`,
    parts: [
      {
        facts: [
          ["Label", s.label],
          ["Credit", s.credit],
          ["Recipe", s.recipe ?? ""],
          ["Capital", kalshiMoney(s.capital_micros)],
          ["Cash", kalshiMoney(s.cash_micros)],
          ["Reserved by intents", kalshiMoney(s.reserved_micros)],
          ["Fees paid", kalshiMoney(s.fees_micros)],
          ["Paid out at settlement", kalshiMoney(s.payout_micros)],
        ],
      },
      lines("Positions", keys.length === 0 ? ["Nothing held."] : keys.map((k) => `${k}  ${plural(positions[k], "contract")}`)),
      lines(
        "Intents",
        intents.length === 0
          ? ["None resting."]
          : intents.map(
              (q) =>
                `${q.action} ${plural(q.contracts, "contract")} ${q.side} limit at $${q.limit} on ${q.market_ticker}, ${q.post_only ? "maker quote" : "taker"}, until ${dayTime(q.expires_at)} (${q.active ? "resting" : "ended"})`,
            ),
      ),
      lines(
        "Fills",
        fills.length === 0
          ? ["None."]
          : fills.map((f) => `${dayTime(f.at)}  ${f.action} ${plural(f.contracts, "contract")} ${f.side} on ${f.market_ticker} at ${kalshiMoney(f.price_micros)}, fee ${kalshiMoney(f.fee_micros)}`),
      ),
      lines("Settlements", settlements.length === 0 ? ["None."] : settlements.map((x) => `${dayTime(x.settled_at)}  ${x.market_ticker} settled ${x.yes ? "yes" : "no"}`)),
    ],
  };
}

export function kalshiBookPane(v: service.KalshiBookView | Unavailable): Pane {
  if ("unavailable" in v) return unavailablePane(v.unavailable);
  const state = v.paused ? "paused: no new orders or quotes" : "running";
  const fact = (label: string, value: string) => [{ text: `${label}  `, tone: "dim" as const }, { text: value }];
  const rows: Row[] = (v.sleeves ?? []).map((s) => {
    const n = (list: unknown[] | null | undefined) => num(String(list?.length ?? 0), list?.length ?? 0);
    const held = Object.keys(s.positions ?? {}).length;
    return {
      key: s.id,
      cells: [
        text(s.id),
        tone(s.label, s.earns_credit ? "good" : "warn"),
        text(kalshiMoney(s.capital_micros)),
        text(kalshiMoney(s.cash_micros)),
        num(String(held), held),
        n(s.intents),
        n(s.fills),
        n(s.settlements),
        text(kalshiRecipe(s.recipe)),
      ],
      detail: kalshiSleeveDetail(s),
    };
  });
  return {
    columns: [
      { id: "sleeve", title: "Sleeve" },
      { id: "label", title: "Label", width: 10 },
      { id: "capital", title: "Capital", width: 11, right: true },
      { id: "cash", title: "Cash", width: 11, right: true },
      { id: "held", title: "Held", width: 5, right: true },
      { id: "intents", title: "Intents", width: 8, right: true },
      { id: "fills", title: "Fills", width: 6, right: true },
      { id: "settled", title: "Settled", width: 8, right: true },
      { id: "recipe", title: "Recipe", width: 14, optional: true },
    ],
    rows,
    empty: "The book has no sleeve. Open one with mantik kalshi-book --action add-rehearsal.",
    headLines: [
      [{ text: `Kalshi paper book ${plainText(v.book_id)}  `, tone: "none" }, { text: state, tone: v.paused ? "warn" : "good" }],
      fact("Paper balance", kalshiMoney(v.initial_micros)),
      fact("Not given to a sleeve", kalshiMoney(v.unallocated_micros)),
      fact("Changes recorded", String(v.version)),
      [{ text: `${kalshiNote} p pauses the book, u resumes it.`, tone: "dim" }],
    ],
  };
}

// --- Opportunities -----------------------------------------------------------

export function kalshiOpportunitiesPane(r: service.KalshiOpportunities | Unavailable, now: Date): Pane {
  if ("unavailable" in r) return unavailablePane(r.unavailable);
  const rows: Row[] = (r.opportunities ?? []).map((o) => {
    const parts: Part[] = [
      {
        facts: [
          ["Event", o.event_ticker],
          ["Side", o.side],
          ["Recipe", o.recipe_label],
          ["Seen", longTime(new Date(o.as_of))],
          ["Markets in the set", String(o.markets)],
          ["Sets offered", String(o.sets)],
          ["Sets taken", String(o.taken_sets)],
          ["Cost", kalshiMoney(o.cost_micros)],
          ["Fees", kalshiMoney(o.fee_micros)],
          ["Payout", kalshiMoney(o.payout_micros)],
          ["Edge after fees", kalshiMoney(o.edge_micros)],
          ["Margin asked", kalshiMoney(o.margin_micros)],
          ["Reason", o.reason],
        ],
      },
    ];
    if (o.legs !== null && o.legs !== undefined) parts.push({ heading: "Legs", value: o.legs });
    return {
      key: o.id,
      cells: [timeCell(o.as_of, now), text(o.event_ticker), text(o.side), num(String(o.sets), o.sets), num(String(o.taken_sets), o.taken_sets), num(kalshiMoney(o.edge_micros), o.edge_micros), o.reason === "taken" ? tone("taken", "good") : tone(o.reason, "dim")],
      detail: { title: plainText(o.event_ticker), parts },
    };
  });
  return {
    columns: [
      { id: "seen", title: "Seen", width: 13 },
      { id: "event", title: "Event" },
      { id: "side", title: "Side", width: 5 },
      { id: "sets", title: "Sets", width: 5, right: true },
      { id: "taken", title: "Taken", width: 6, right: true },
      { id: "edge", title: "Edge", width: 10, right: true },
      { id: "why", title: "Why", width: 16 },
    ],
    rows,
    empty: "No arbitrage opportunity is logged. The bucket recipe logs each set seen below its payout after fees.",
    headLines: [[{ text: `Mutually exclusive events whose whole set was seen below its payout after fees, and whether the recipe bought any. ${kalshiNote}`, tone: "dim" }]],
  };
}
