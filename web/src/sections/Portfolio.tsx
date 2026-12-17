// The Portfolio tab: Holdings and Orders read the paper account, and Paper
// book, Fills and Deposits read one paper book. The book is chosen in the URL
// (?book=<id>); without it the book last chosen, which Home also shows, else
// the first book the service lists, as in the terminal app (tuiEnv.trading).
import type { ReactNode } from "react";
import type { account, alpaca, storage } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { ServiceError, useServiceRead } from "@/lib/api";
import { shownBook } from "@/lib/book";
import { plainText } from "@/lib/money";
import { cn } from "@/lib/utils";
import { Facts } from "@/table/Facts";
import { PortfolioOverview } from "./PortfolioOverview";
import { ReadStatus } from "./ReadStatus";
import { ReadTable, TableSection } from "./TableSection";
import { bookPage, depositsPane, fillsPane, holdingsPane, ordersPane, type AccountRead, type BookPage } from "./portfolio";
import type { SectionProps } from "./types";

// --- the paper account -------------------------------------------------------

// GET /v1/broker-account answers with the account's status. As the terminal
// app's account() does, a 404 means the service has no paper account, and the
// service's own 502 says why the account could not be read.
type AccountAnswer = alpaca.PaperAccountStatus | { configured: false };

function recoverAccount(err: ServiceError): AccountAnswer | undefined {
  if (err.status === 404) return { configured: false };
  if (err.status === 502 && err.code !== "service_unreachable") throw new ServiceError(plainText(`Mantik HTTP 502: ${err.detail ?? ""}`));
  return undefined;
}

const accountOf = (a: AccountAnswer): AccountRead => ("configured" in a ? { configured: false } : { configured: true, status: a });
const holdings = (a: AccountAnswer, readAt: Date) => holdingsPane(accountOf(a), readAt);
const orders = (a: AccountAnswer, readAt: Date) => ordersPane(accountOf(a), readAt);

export function HoldingsSection(props: SectionProps) {
  return <BrokerTable toPane={holdings} {...props} />;
}

export function OrdersSection(props: SectionProps) {
  return <BrokerTable toPane={orders} {...props} />;
}

function BrokerTable({ toPane, ...props }: SectionProps & { toPane: typeof holdings }) {
  const query = useServiceRead<AccountAnswer>("/v1/broker-account", props.everySeconds, { recover: recoverAccount });
  const account = query.data && accountOf(query.data).status;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {account && (
        <p className="border-b px-3 py-1.5 text-sm">
          Holdings and Orders always show the configured Alpaca paper account.{" "}
          <BookBinding book={props.view.book} accountID={query.error ? undefined : account.account_id} />
        </p>
      )}
      <ReadTable query={query} toPane={toPane} {...props} />
    </div>
  );
}

// --- the paper book ----------------------------------------------------------

type BookList = Pick<storage.TradingRecords, "books">;

// A service without trading records has no book yet.
const recoverNoRecords = (err: ServiceError): BookList | undefined => (err.status === 404 ? { books: null } : undefined);

// A failed book lookup must never hide the broker's positions or orders.
function BookBinding({ book, accountID }: { book?: string; accountID?: string }) {
  const wanted = shownBook(book);
  const list = useServiceRead<BookList>("/v1/trading-records", 60, { recover: recoverNoRecords });
  if (list.error) return <span>Paper book details unavailable.</span>;
  if (!list.data) return null;
  const books = list.data.books ?? [];
  const selected = wanted ? books.find((b) => b.ID === wanted) : books[0];
  if (!selected) return <span>{wanted ? `Paper book ${plainText(wanted)} was not found.` : "No paper book is available."}</span>;
  const name = plainText(selected.ID);
  if (!accountID?.trim() || !selected.BrokerAccountID?.trim()) return <span>Cannot confirm which account {name} uses.</span>;
  if (accountID !== selected.BrokerAccountID) return <span className="text-tone-warn">{name} uses a different account.</span>;
  return <span>{name} uses this account.</span>;
}

type BookChoice =
  | { kind: "reading" }
  | { kind: "failed"; message: string; retry: () => void }
  | { kind: "none" }
  | { kind: "missing"; id: string; ids: string[] }
  | { kind: "ready"; id: string; ids: string[] };

/** useBookChoice picks the book to show: the one in the URL, else the one
 * last named (see shownBook), else the first the service lists. A named book
 * is read at once; the list is only needed to say when it is not there. */
function useBookChoice(inURL: string | undefined): BookChoice & { ids: string[] } {
  const wanted = shownBook(inURL);
  const list = useServiceRead<BookList>("/v1/trading-records", 60, { recover: recoverNoRecords });
  const ids = (list.data?.books ?? []).map((b) => b.ID);
  if (wanted !== undefined) {
    if (list.data !== undefined && !ids.includes(wanted)) return { kind: "missing", id: wanted, ids };
    return { kind: "ready", id: wanted, ids };
  }
  if (list.data === undefined) return list.error ? { kind: "failed", message: list.error.message, retry: () => void list.refetch(), ids } : { kind: "reading", ids };
  if (ids.length === 0) return { kind: "none", ids };
  return { kind: "ready", id: ids[0], ids };
}

function ownerView(id: string) {
  return `/v1/capped-books/${encodeURIComponent(id)}/owner-view`;
}

function Notice({ choice }: { choice: BookChoice }): ReactNode {
  switch (choice.kind) {
    case "reading":
      return <p className="p-3 text-tone-dim">Reading…</p>;
    case "failed":
      return (
        <div className="space-y-2 p-3">
          <p className="text-tone-bad">{choice.message}</p>
          <Button variant="outline" size="sm" onClick={choice.retry}>
            Try again
          </Button>
        </div>
      );
    case "none":
      return <p className="p-3 text-tone-bad">there is no paper book yet</p>;
    case "missing":
      return (
        <p className="p-3 text-tone-bad">
          The service has no paper book “{choice.id}”.{choice.ids.length > 0 ? ` It has: ${choice.ids.join(", ")}.` : ""}
        </p>
      );
    case "ready":
      return null;
  }
}

function BookTable({ toPane, ...props }: SectionProps & { toPane: typeof fillsPane }) {
  const choice = useBookChoice(props.view.book);
  if (choice.kind !== "ready") return <Notice choice={choice} />;
  return <TableSection key={choice.id} path={ownerView(choice.id)} toPane={toPane} {...props} />;
}

export function FillsSection(props: SectionProps) {
  return <BookTable toPane={fillsPane} {...props} />;
}

export function DepositsSection(props: SectionProps) {
  return <BookTable toPane={depositsPane} {...props} />;
}

/** BookSection is the Paper book page: the book's state, facts and strategies,
 * with a choice between the service's books (the terminal app's n key). */
export function BookSection({ everySeconds, view, setView }: SectionProps) {
  const choice = useBookChoice(view.book);
  const pick = (id: string) => setView({ book: id, row: undefined }, true);
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PortfolioOverview everySeconds={everySeconds} pick={pick} />
      {choice.ids.length > 1 && <BookPicker ids={choice.ids} current={choice.kind === "ready" ? choice.id : undefined} onPick={pick} />}
      {choice.kind === "ready" ? <BookPageView key={choice.id} id={choice.id} everySeconds={everySeconds} /> : <Notice choice={choice} />}
    </div>
  );
}

function BookPicker({ ids, current, onPick }: { ids: string[]; current?: string; onPick: (id: string) => void }) {
  return (
    <div role="group" aria-label="Paper book" className="flex flex-wrap items-center gap-1 border-b px-3 py-1.5">
      <span className="mr-1 text-tone-dim">Book</span>
      {ids.map((id) => (
        <Button key={id} variant={id === current ? "secondary" : "ghost"} size="sm" aria-pressed={id === current} onClick={() => onPick(id)}>
          {id}
        </Button>
      ))}
    </div>
  );
}

function BookPageView({ id, everySeconds }: { id: string; everySeconds: number }) {
  const query = useServiceRead<account.OwnerBookView>(ownerView(id), everySeconds);
  const page = query.data === undefined ? undefined : bookPage(query.data, new Date(query.dataUpdatedAt));
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-3 border-b px-3 py-1.5">
        <ReadStatus everySeconds={everySeconds} read={{ hasData: page !== undefined, dataUpdatedAt: query.dataUpdatedAt, error: query.error }} />
      </div>
      <div className="min-h-0 flex-1 overflow-auto p-3">
        {page ? (
          <PageView page={page} />
        ) : query.error ? (
          <div className="space-y-2">
            <p className="text-tone-bad">{query.error.message}</p>
            <Button variant="outline" size="sm" onClick={() => void query.refetch()}>
              Try again
            </Button>
          </div>
        ) : (
          <p className="text-tone-dim">Reading…</p>
        )}
      </div>
    </>
  );
}

function PageView({ page }: { page: BookPage }) {
  return (
    <article aria-label={`Paper book ${page.id}`} className="max-w-3xl space-y-4">
      <div>
        <h2 className="mb-1 font-semibold text-tone-title [overflow-wrap:anywhere]">Paper book {page.id}</h2>
        <Facts facts={[{ label: "State", text: page.state, tone: page.tone }, ...page.facts.map(([label, text]) => ({ label, text }))]} />
      </div>
      {page.sections.map((s) => (
        <section key={s.heading} aria-label={s.heading}>
          <h3 className="mb-1 font-semibold text-tone-title">{s.heading}</h3>
          {s.note && <p className="text-tone-dim">{s.note}</p>}
          {(s.groups ?? []).map((g, i) => (
            <Facts key={i} facts={g.map(([label, text]) => ({ label, text }))} className={cn(s.spaced && i > 0 && "mt-3")} />
          ))}
        </section>
      ))}
    </article>
  );
}
