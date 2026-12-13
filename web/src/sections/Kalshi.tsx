import type { ReactNode } from "react";
import type { kalshi, service } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { readService, ServiceError, useServiceRead } from "@/lib/api";
import { Facts } from "@/table/Facts";
import {
  calibrationPage,
  calibrationRoutes,
  kalshiBookPane,
  kalshiForecastsPane,
  kalshiMarketsPane,
  kalshiOpportunitiesPane,
  type CalibrationAnswer,
  type Unavailable,
} from "./kalshi";
import { ReadStatus } from "./ReadStatus";
import { TableSection } from "./TableSection";
import type { SectionProps } from "./types";

// As the terminal app's kalshiUnavailable does, a 404 means the service has
// no such route, which a pane says in words.
const missing =
  (what: string) =>
  (err: ServiceError): Unavailable | undefined =>
    err.status === 404 ? { unavailable: `The service has no Kalshi ${what} route.` } : undefined;

export function KalshiMarketsSection(props: SectionProps) {
  return <TableSection<service.KalshiMarkets | Unavailable> path="/v1/kalshi/markets?limit=5000" toPane={kalshiMarketsPane} recover={missing("markets")} {...props} />;
}

export function KalshiForecastsSection(props: SectionProps) {
  return <TableSection<service.KalshiForecasts | Unavailable> path="/v1/kalshi/forecasts?limit=2000" toPane={kalshiForecastsPane} recover={missing("forecasts")} {...props} />;
}

const noBook = (err: ServiceError): Unavailable | undefined =>
  err.status === 404
    ? { unavailable: "No Kalshi paper book is set up. Create one with mantik kalshi-book, then run the service with --kalshi-cycle --kalshi-cycle-book <book>." }
    : undefined;

export function KalshiBookSection(props: SectionProps) {
  return <TableSection<service.KalshiBookView | Unavailable> path="/v1/kalshi/book" toPane={kalshiBookPane} recover={noBook} {...props} />;
}

export function KalshiOpportunitiesSection(props: SectionProps) {
  return (
    <TableSection<service.KalshiOpportunities | Unavailable>
      path="/v1/kalshi/opportunities?limit=1000"
      toPane={kalshiOpportunitiesPane}
      recover={missing("opportunities")}
      {...props}
    />
  );
}

// --- Calibration -------------------------------------------------------------

/** readCalibration reads each model version's report. A 404 is a version
 * with no report; any other failure is the answer only when none was read. */
async function readCalibration(_path: string, signal?: AbortSignal): Promise<CalibrationAnswer> {
  let first: unknown;
  const reports = await Promise.all(
    calibrationRoutes.map(async (r) => {
      try {
        return await readService<kalshi.WeatherCalibration>(r.path, signal);
      } catch (err) {
        if (signal?.aborted) throw err;
        if (!(err instanceof ServiceError && err.status === 404)) first ??= err;
        return null;
      }
    }),
  );
  if (first !== undefined && reports.every((r) => r === null)) throw first;
  return reports;
}

/** CalibrationSection is the model's calibration reports as one page. */
export function KalshiCalibrationSection({ everySeconds }: SectionProps) {
  const query = useServiceRead<CalibrationAnswer>("/v1/kalshi/calibration", everySeconds, { read: readCalibration });
  const page = query.data === undefined ? undefined : calibrationPage(query.data);
  let body: ReactNode = <p className="text-tone-dim">Reading…</p>;
  if (page) {
    body = (
      <article aria-label="Weather model calibration" className="max-w-3xl space-y-4">
        <div>
          <h2 className="mb-1 font-semibold text-tone-title">{page.title}</h2>
          <p className="text-tone-dim">{page.note}</p>
        </div>
        {page.none && <p>{page.none}</p>}
        {page.reports.map((r) => (
          <section key={r.version} aria-label={r.version}>
            <h3 className="mb-1 font-semibold text-tone-title">{r.version}</h3>
            <Facts facts={r.facts.map(([label, text]) => ({ label, text }))} />
            {r.buckets.length > 0 && (
              <ul className="mt-2 whitespace-pre-wrap font-mono text-sm">
                {r.buckets.map((b) => (
                  <li key={b}>{b}</li>
                ))}
              </ul>
            )}
          </section>
        ))}
      </article>
    );
  } else if (query.error) {
    body = (
      <div className="space-y-2">
        <p className="text-tone-bad">{query.error.message}</p>
        <Button variant="outline" size="sm" onClick={() => void query.refetch()}>
          Try again
        </Button>
      </div>
    );
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex flex-wrap items-center gap-x-3 border-b px-3 py-1.5">
        <ReadStatus everySeconds={everySeconds} read={{ hasData: page !== undefined, dataUpdatedAt: query.dataUpdatedAt, error: query.error }} />
      </div>
      <div className="min-h-0 flex-1 overflow-auto p-3">{body}</div>
    </div>
  );
}
