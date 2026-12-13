// mantik web's job routes (internal/web/jobs.go): start a run on the host,
// read its output, stop it. The server builds what it runs from the request
// and refuses anything outside its allow-list, so these types are the whole
// of what the app can ask for.
import type { service } from "@/api/types.gen";
import { browser, readService, ServiceError } from "@/lib/api";
import type { Tone } from "@/table/pane";

/** JobRequest is web.JobRequest: a kind of run and its fields. */
export type JobRequest = (
  | {
      kind: "mantik";
      /** command is one of GET /api/commands. */
      command: string;
      /** arguments are as typed; the server splits them as the terminal app does. */
      arguments?: string;
      /** settings is a file of NAME=value lines the run gets in its
       * environment. Its values are never sent back. */
      settings?: string;
    }
  | { kind: "systemctl"; verb: "start" | "restart" | "stop"; unit: string }
  | { kind: "journalctl"; unit: string }
  | ({
      kind: "book";
      /** book is the paper book's ID. */
      book: string;
      /** version is the book's version the owner decided on, from GET
       * /api/book-actions. */
      version: number;
      /** action is pause_strategy, resume_strategy, retire_strategy,
       * owner_clear_halt or deposit. The server builds its terms. */
      action: string;
    } & BookChoice)
  // The three runs of Runs › Start a run that the server builds itself, from
  // its own service address and private directory (internal/web/runs.go).
  | { kind: "investigate"; symbol: string; question?: string; writer?: "claude" | "codex" | "none" }
  | { kind: "research" }
  | { kind: "daily-brief" }
  /** recheck is mantik recover --operation recheck of one recorded problem; the
   * server names the service and the request identity. */
  | { kind: "recheck"; exception: string }
) & {
  /** title names the run in Runs › Output; without one the server names it. */
  title?: string;
};

/** BookChoice is what the owner chose for a book action: the strategy a
 * pause, resume or retire changes, or a deposit's time and receipt as typed. */
export interface BookChoice {
  strategy?: string;
  received_at?: string;
  receipt?: string;
}

/** Job is web.JobView: one run, as GET /api/jobs lists them, newest first. */
export interface Job {
  id: number;
  title: string;
  /** command is the command as a reader would type it. */
  command: string;
  state: "running" | "done" | "failed";
  started: string;
  ended?: string;
  /** error says why it failed; "stopped" for a run that was stopped. */
  error?: string;
}

/** JobOutput is web.JobOutput, GET /api/jobs/{id}: the run and its output so
 * far as plain lines. */
export interface JobOutput extends Job {
  lines: string[];
}

/** Resend is what a confirmed book action sends back: the action ID and
 * confirmation pin of the terms the owner was shown. */
export interface Resend {
  action_id: string;
  pin: string;
}

/** NeedsYes is the 409 answer to a run that waits for the owner's yes: the
 * terminal app's question and warning, from internal/commands. A book action
 * adds its exact terms and what the confirmed request sends back. */
export class NeedsYes extends ServiceError {
  constructor(
    readonly title: string,
    readonly warning: string,
    readonly terms?: string,
    readonly resend?: Resend,
  ) {
    super(warning, 409, "confirm_required", warning);
  }
}

type Failure = { error?: string; code?: string; title?: string; warning?: string; terms?: string; action_id?: string; pin?: string } | undefined;

async function send<T>(path: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch(path, {
      method: "POST",
      headers: { Accept: "application/json", "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ServiceError("mantik web cannot be reached.");
  }
  if (res.ok) return (await res.json()) as T;
  const answer = (await res.json().catch(() => undefined)) as Failure;
  if (res.status === 409 && answer?.code === "confirm_required") {
    const resend = answer.action_id && answer.pin ? { action_id: answer.action_id, pin: answer.pin } : undefined;
    throw new NeedsYes(answer.title ?? "Run it?", answer.warning ?? "", answer.terms, resend);
  }
  if (res.status === 401 && answer?.code === "sign_in_required") {
    browser.signIn();
    throw new ServiceError("The session has ended. Sign in again.");
  }
  // A refusal says why in the server's words, such as "a quote is not closed".
  throw new ServiceError(answer?.error ?? `mantik web failed with HTTP status ${res.status}.`, res.status, answer?.code, answer?.error);
}

/** postJob asks mantik web to start a run. It throws NeedsYes when the run
 * waits for a yes (send it again with confirmed), and a ServiceError with the
 * server's reason when it is refused. */
export function postJob(request: JobRequest & { confirmed?: boolean } & Partial<Resend>): Promise<Job> {
  return send<Job>("/api/jobs", request);
}

/** changeKalshiBook pauses or resumes the Kalshi paper book through mantik
 * web's POST /api/kalshi-book/{action} (internal/web/kalshibook.go). The page
 * has the owner's yes by then, which the request says. */
export function changeKalshiBook(action: "pause" | "resume"): Promise<service.KalshiBookView> {
  return send<service.KalshiBookView>(`/api/kalshi-book/${action}`, { confirmed: true });
}

/** stopJob asks a run to stop; it does not wait for it to end. */
export function stopJob(id: number): Promise<Job> {
  return send<Job>(`/api/jobs/${id}/stop`);
}

export function readJob(id: number, signal?: AbortSignal): Promise<JobOutput> {
  return readService<JobOutput>(`/api/jobs/${id}`, signal);
}

/** waitForJob reads the run every second until it has ended, and returns
 * what it printed. It gives up, throwing, when the run cannot be read, such as
 * after mantik web restarted. */
export async function waitForJob(id: number, signal?: AbortSignal, everyMs = 1000): Promise<JobOutput> {
  for (;;) {
    const job = await readJob(id, signal);
    if (job.state !== "running") return job;
    await new Promise<void>((resolve, reject) => {
      const t = setTimeout(resolve, everyMs);
      signal?.addEventListener("abort", () => {
        clearTimeout(t);
        reject(signal.reason);
      });
    });
  }
}

/** truncate is the terminal app's truncateRunes. */
function truncate(s: string, n: number): string {
  const runes = Array.from(s);
  return runes.length > n ? runes.slice(0, n - 1).join("") + "…" : s;
}

/** doneNotice is what the terminal app's jobDone says when a run ends: its
 * last line when it failed with one or printed only one, else that it is
 * done. */
export function doneNotice(job: JobOutput): [string, Tone] {
  const said = job.lines.filter((line) => line.trim() !== "");
  const last = said.length > 0 ? said[said.length - 1].replace(/^mantik: /, "").trim() : "";
  if (job.state === "failed" && last !== "") return [`${job.title} failed: ${truncate(last, 160)}`, "bad"];
  if (job.state === "failed") return [`${job.title} failed: ${job.error ?? "it failed"}`, "bad"];
  if (said.length === 1) return [truncate(last, 160), "good"];
  return [`${job.title} is done.`, "good"];
}
