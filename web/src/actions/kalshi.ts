// Kalshi › Book's keys, as the terminal app's kalshiBookActions
// (internal/cli/tui_kalshi.go): p pauses the paper book and u resumes it,
// after a confirmation. mantik web asks the service, which saves the change
// at the book's version (POST /api/kalshi-book/{action}).
import { changeKalshiBook } from "@/jobs/api";
import { ServiceError } from "@/lib/api";
import type { Action, Confirmation } from "./types";

const words: Record<"pause" | "resume", { confirm: Confirmation; done: string }> = {
  pause: {
    confirm: {
      title: "Pause the Kalshi book?",
      warning: "A paused book refuses new orders and maker quotes. Cancels, expiry and settlement still apply. Paper money only.",
    },
    done: "The Kalshi book is paused.",
  },
  resume: {
    confirm: { title: "Resume the Kalshi book?", warning: "The cycle may place intents again at its next run. Paper money only." },
    done: "The Kalshi book is running.",
  },
};

const change =
  (action: "pause" | "resume"): Action["run"] =>
  async ({ say, reload }) => {
    try {
      await changeKalshiBook(action);
      say(words[action].done, "good");
    } catch (e) {
      if (e instanceof ServiceError && e.status === 409) say(`Nothing to do: ${e.message}`);
      else say(`The Kalshi book was not changed: ${e instanceof Error ? e.message : String(e)}`, "bad");
    }
    reload?.();
  };

export const kalshiBookActions: Action[] = [
  { key: "p", label: "pause the book", needsRow: false, confirm: () => words.pause.confirm, run: change("pause") },
  { key: "u", label: "resume the book", needsRow: false, confirm: () => words.resume.confirm, run: change("resume") },
];
