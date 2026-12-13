// Home: what needs attention, the account, the paper book, trading windows,
// markets, posts and background services. The words come from home.ts, which
// copies the terminal app's Home; this file lays them out as cards.
import { useMemo, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import type { overview } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { useServiceRead } from "@/lib/api";
import { shownBook } from "@/lib/book";
import { stockLink } from "@/lib/stock";
import { cn } from "@/lib/utils";
import { homeModel, placeLink, topLine, type HomeFact, type HomeModel, type HomeQuote, type Tone } from "./home";
import { ReadStatus } from "./ReadStatus";
import type { SectionProps } from "./types";

/** homePath is mantik web's own route for the overview (internal/web/home.go),
 * with the paper book to show; without one it shows the first. */
const homePath = (book: string | undefined) => (book ? `/api/home?book=${encodeURIComponent(book)}` : "/api/home");

const toneClass: Record<Tone, string> = { good: "text-tone-good", warn: "text-tone-warn", bad: "text-tone-bad", dim: "text-tone-dim", "": "" };
const tone = (t: Tone | string | undefined) => toneClass[(t ?? "") as Tone] ?? "";

export function HomeSection({ everySeconds, view }: SectionProps) {
  // The book Portfolio shows, as the terminal app's Home shows the book its
  // Portfolio's n key picked.
  const query = useServiceRead<overview.Overview>(homePath(shownBook(view.book)), everySeconds);
  const readAt = query.dataUpdatedAt;
  const shown = useMemo(() => {
    if (query.data === undefined) return undefined;
    const now = new Date(readAt);
    const model = homeModel(query.data, now);
    return { overview: query.data, model, top: topLine(model, query.data, now) };
  }, [query.data, readAt]);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b px-3 py-1.5">
        {shown && (
          <p aria-label="Account and market" className="font-semibold tabular-nums">
            {shown.top.join(" · ")}
          </p>
        )}
        <ReadStatus className="sm:ml-auto" everySeconds={everySeconds} read={{ hasData: shown !== undefined, dataUpdatedAt: readAt, error: query.error }} />
      </div>
      <div className="min-h-0 flex-1 overflow-auto p-3">
        {shown ? (
          <>
            <Attention items={shown.overview.attention ?? []} />
            <div className="columns-1 gap-8 md:columns-2 2xl:columns-3">
              <Cards model={shown.model} />
            </div>
          </>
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
    </div>
  );
}

function Attention({ items }: { items: overview.Item[] }) {
  if (items.length === 0) return <p className="mb-4 text-tone-good">✓ Nothing needs your attention.</p>;
  return (
    <section aria-label="Needs your attention" className="mb-4">
      <h2 className="font-semibold text-tone-title">Needs your attention</h2>
      <ul>
        {items.map((item, i) => {
          const link = placeLink(item.where);
          const where = item.where && (item.where.section ? `${item.where.tab}, ${item.where.section}` : item.where.tab);
          return (
            <li key={i} className={cn("flex gap-2", tone(item.tone))}>
              <span aria-hidden>•</span>
              <span>
                {item.text}
                {where && (
                  <>
                    {" See "}
                    {link ? (
                      <Link to="/$tab/$section" params={{ tab: link.tab, section: link.section }} className="underline underline-offset-2">
                        {where}
                      </Link>
                    ) : (
                      where
                    )}
                    .
                  </>
                )}
              </span>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

function Card({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="mb-4 break-inside-avoid">
      <h2 className="font-semibold text-tone-title">{title}</h2>
      {children}
    </section>
  );
}

function Facts({ facts, children }: { facts: HomeFact[]; children?: (f: HomeFact) => ReactNode }) {
  return (
    <dl className="grid grid-cols-[max-content_1fr] gap-x-3">
      {facts.map((f) => (
        <div key={f.label} className="contents">
          <dt className="text-tone-dim">{f.label}</dt>
          <dd className={cn("min-w-0 break-words", tone(f.tone))}>{children?.(f) ?? f.text}</dd>
        </div>
      ))}
    </dl>
  );
}

function Quotes({ quotes }: { quotes: HomeQuote[] }) {
  return (
    <ul className="max-w-sm">
      {quotes.map((q, i) => (
        <li key={`${q.symbol}${i}`} className="flex gap-3 tabular-nums">
          <Link {...stockLink(q.symbol)} className="w-16 underline-offset-2 hover:underline">
            {q.symbol}
          </Link>
          <span className="flex-1 text-right">{q.price}</span>
          <span className={cn("w-20 text-right", tone(q.tone))}>{q.move}</span>
        </li>
      ))}
    </ul>
  );
}

function Dim({ children }: { children: ReactNode }) {
  return <p className="text-tone-dim">{children}</p>;
}

function Cards({ model: m }: { model: HomeModel }) {
  // The terminal app's cards, in its order; a card with nothing to say is left out.
  return (
    <>
      <Card title={m.account.title}>
        {m.account.note ? <p className={tone(m.account.note_tone)}>{m.account.note}</p> : <Facts facts={m.account.facts} />}
      </Card>
      {m.markets.quotes.length > 0 && (
        <Card title="Markets">
          <Quotes quotes={m.markets.quotes} />
          {m.markets.more && (
            <Dim>
              {m.markets.more.replace(/ Stocks$/, " ")}
              <Link to="/$tab/$section" params={{ tab: "stocks", section: "stocks" }} className="underline underline-offset-2">
                Stocks
              </Link>
            </Dim>
          )}
        </Card>
      )}
      {m.book && (
        <Card title={m.book.title}>
          <Facts facts={[...m.book.facts, { label: "State", text: m.book.state, tone: m.book.state_tone }]}>
            {(f) =>
              f.label === "Holds" && m.book!.holds.length > 0
                ? m.book!.holds.map((h, i) => (
                    <span key={h.symbol}>
                      {i > 0 && ", "}
                      <Link {...stockLink(h.symbol)} className="underline underline-offset-2">
                        {h.symbol}
                      </Link>{" "}
                      {h.shares}
                    </span>
                  ))
                : undefined
            }
          </Facts>
        </Card>
      )}
      <Windows model={m} />
      {m.posts && (
        <Card title="Latest posts">
          <Dim>{m.posts.following}</Dim>
          <ul>
            {m.posts.latest.map((p, i) => (
              <li key={i}>{p}</li>
            ))}
          </ul>
        </Card>
      )}
      {m.movers.length > 0 && (
        <Card title="Largest moves">
          <Quotes quotes={m.movers} />
        </Card>
      )}
      {m.data && (m.data.feeds.length > 0 || m.data.lines.length > 0) && (
        <Card title="Live data">
          <Facts facts={m.data.feeds} />
          {m.data.lines.map((l, i) => (
            <Dim key={i}>{l}</Dim>
          ))}
        </Card>
      )}
      {m.services.length > 0 && (
        <Card title="Background services">
          <Facts facts={m.services} />
        </Card>
      )}
      <Card title="Investigations">
        {m.notes.length === 0 ? (
          <Dim>None yet. Press i to investigate a stock.</Dim>
        ) : (
          <ul>
            {m.notes.map((n, i) => (
              <li key={i}>
                {n.at}{" "}
                <Link {...stockLink(n.symbol)} className="underline underline-offset-2">
                  {n.symbol}
                </Link>{" "}
                {n.text}
              </li>
            ))}
          </ul>
        )}
      </Card>
    </>
  );
}

function Windows({ model: { windows: w } }: { model: HomeModel }) {
  if (w.windows.length === 0 && !w.next_run && !w.safety && !w.last_run) return null;
  return (
    <Card title="Trading windows">
      {w.windows.map((x) => (
        <div key={x.head} className="mb-1">
          <p>
            {x.head} <span className={tone(x.tone)}>{x.state}</span>
          </p>
          <Facts facts={x.facts} />
        </div>
      ))}
      {w.next_run && <Facts facts={[{ label: "Next run", text: w.next_run }]} />}
      {w.safety && <Facts facts={[{ label: "Safety", text: w.safety, tone: w.safety_tone }]} />}
      {w.last_run && <Facts facts={[{ label: "Last run", text: w.last_run }]} />}
    </Card>
  );
}
