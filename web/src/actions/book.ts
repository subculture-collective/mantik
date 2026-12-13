// Portfolio › Paper book's keys, as the terminal app's bookActions
// (internal/cli/tui_actions.go): pause, resume or retire a strategy, clear a
// halt, move to the next book and record a deposit.
//
// mantik web builds each action's terms, its words and the mantik book run in
// Go (internal/bookaction, which the terminal app uses too). The page reads
// what each action can act on from GET /api/book-actions and sends only what
// the owner chose with the book's version it was given. The server answers
// with the terms to confirm (startJob's 409), and runs them on yes only if the
// book has not changed.
import { ServiceError, readService } from "@/lib/api";
import { shownBook } from "@/lib/book";
import type { BookChoice } from "@/jobs/api";
import type { Action, ActionContext } from "./types";

/** BookOffer is web.BookOffer: what one action can act on now. */
export interface BookOffer {
  title?: string;
  intro?: string;
  strategies?: string[];
  nothing?: string;
  error?: string;
}

/** BookActions is web.BookActions, GET /api/book-actions?book=<id>. */
export interface BookActions {
  book: string;
  version: number;
  actions: Record<string, BookOffer | undefined>;
}

/** books lists the service's paper books, as Portfolio's book picker does. */
async function books(): Promise<string[]> {
  try {
    const list = await readService<{ books: { ID: string }[] | null }>("/v1/trading-records");
    return (list.books ?? []).map((b) => b.ID);
  } catch (e) {
    if (e instanceof ServiceError && e.status === 404) return []; // no trading records yet
    throw e;
  }
}

/** ownerView is the book's path; reading it again reloads Paper book, Fills
 * and Deposits. */
const ownerView = (book: string) => `/v1/capped-books/${encodeURIComponent(book)}/owner-view`;

/** utcNow is the time as the terminal app's deposit form starts with it. */
const utcNow = () => new Date().toISOString().replace(/\.\d+Z$/, "Z");

async function bookAction(ctx: ActionContext, action: string) {
  const book = shownBook(ctx.view?.book) ?? (await books())[0];
  if (!book) {
    ctx.say("there is no paper book yet", "warn");
    return;
  }
  const read = await readService<BookActions>(`/api/book-actions?book=${encodeURIComponent(book)}`);
  const offer = read.actions[action] ?? {};
  if (offer.error) {
    ctx.say(offer.error, "bad");
    return;
  }
  if (offer.nothing) {
    ctx.say(offer.nothing);
    return;
  }
  const send = async (choice: BookChoice) => {
    await ctx.startJob({ kind: "book", book: read.book, version: read.version, action, ...choice }, { reload: [[ownerView(read.book)]] });
  };
  switch (action) {
    case "owner_clear_halt":
      await send({});
      return;
    case "deposit":
      ctx.form({
        title: offer.title ?? "",
        intro: offer.intro,
        fields: [
          { label: "Received at", hint: "When the money arrived, in UTC.", value: utcNow() },
          { label: "Receipt", hint: "A reference without anything secret. It is kept forever." },
        ],
        submit: ([received_at, receipt]) => send({ received_at, receipt }),
      });
      return;
    default:
      ctx.form({
        title: offer.title ?? "",
        intro: offer.intro,
        fields: [{ label: "Strategy", options: offer.strategies ?? [] }],
        submit: ([strategy]) => send({ strategy }),
      });
  }
}

const act =
  (action: string) =>
  (ctx: ActionContext): Promise<void> =>
    bookAction(ctx, action);

export const bookActions: Action[] = [
  { key: "p", label: "pause a strategy", needsRow: false, run: act("pause_strategy") },
  { key: "u", label: "resume", needsRow: false, run: act("resume_strategy") },
  { key: "x", label: "retire", needsRow: false, run: act("retire_strategy") },
  { key: "c", label: "clear a halt", needsRow: false, run: act("owner_clear_halt") },
  {
    key: "n",
    label: "next book",
    needsRow: false,
    run: async ({ view, say, go }) => {
      const ids = await books();
      if (ids.length < 2) {
        say("There is only one paper book.");
        return;
      }
      const at = ids.indexOf(shownBook(view?.book) ?? ids[0]);
      go({ tab: "portfolio", section: "book", search: { book: ids[(at + 1) % ids.length] } });
    },
  },
  { key: "d", label: "record a deposit", needsRow: false, run: act("deposit") },
];
