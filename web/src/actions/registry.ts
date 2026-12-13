// The sections' keyed actions, by "tab/section", in the terminal app's order.
// The key handler, the palette and the touch menus all read them from here.
// web/src/sections.json lists the same keys (registry.test.ts checks), and
// TestWebSectionsManifest in internal/cli compares those with the terminal
// app's. An action is added here and its key in sections.json, and its
// "tab/section key" entry comes off webPending.
import { stopJob } from "@/jobs/api";
import { askCommand } from "@/jobs/command";
import { findSection } from "@/layout/tabs";
import { stockLink } from "@/lib/stock";
import { collectorUnit, collectorWarning } from "@/sections/collector";
import { servicePath } from "@/sections/records";
import { runState } from "@/sections/runs";
import { bookActions } from "./book";
import { askInvestigate } from "./investigate";
import { runs } from "./runs";
import { postActions, watchActions } from "./bluesky";
import { kalshiBookActions } from "./kalshi";
import { stockActions } from "./stock";
import { problemActions, serviceActions } from "./system";
import type { Action, Destination } from "./types";

/** openRecords shows a service path under Records › Opened, as openRecords in
 * internal/cli does. It returns what is wrong with a path outside /v1/ before
 * anything is read. */
function openRecords(path: string, go: (to: Destination) => void): string | undefined {
  const checked = servicePath(path);
  if ("error" in checked) return checked.error;
  go({ tab: "records", section: "list", search: { path: checked.path } });
  return undefined;
}

// recordActions: internal/cli's recordListActions and recordActions.
const openAPath: Action = {
  key: "o",
  label: "open a path",
  needsRow: false,
  run: ({ ask, go }) =>
    ask({
      title: "Open a service path",
      intro: "Any read-only path of the Mantik service, for example /v1/cases or /v1/paper-decisions/ID.",
      label: "Path",
      placeholder: "/v1/cases",
      // The terminal app adds the leading slash, then wants /v1/.
      submit: (text) => openRecords(text.trim().startsWith("/") ? text : `/${text.trim()}`, go),
    }),
};

export const sectionActions: Record<string, Action[]> = {
  "stocks/stocks": stockActions,
  "stocks/scan": stockActions,
  "stocks/all": stockActions,
  "portfolio/account": stockActions,
  "portfolio/orders": stockActions,
  "portfolio/book": bookActions,
  "kalshi/book": kalshiBookActions,
  "system/data": stockActions,
  "system/problems": problemActions,
  "system/services": serviceActions,
  // noteActions: internal/cli's noteActions.
  "research/notes": [
    { key: "n", label: "new investigation", needsRow: false, run: (ctx) => askInvestigate(ctx) },
    {
      key: "o",
      label: "open the stock",
      needsRow: true,
      run: ({ row, go }) => {
        const symbol = row?.detail?.stock;
        if (symbol) go(stockLink(symbol).params);
      },
    },
  ],
  // runActions: "enter" starts the run under the cursor.
  "runs/start": [
    {
      key: "enter",
      label: "start",
      needsRow: true,
      run: (ctx) => runs.find((r) => r.title === ctx.row?.key)?.start(ctx, findAction),
    },
  ],
  "social/accounts": watchActions,
  "social/posts": postActions,
  // collectorActions: the unit check is the server's. It refuses a unit that
  // System › Services does not list, and its reason is shown.
  "trading/collector": [
    {
      key: "a",
      label: "run it now",
      needsRow: false,
      confirm: () => ({ title: `Start ${collectorUnit}?`, warning: collectorWarning }),
      run: async (ctx) => {
        await ctx.startJob({ kind: "systemctl", verb: "start", unit: collectorUnit, title: `Start ${collectorUnit}` }, { reload: [["/api/collector"], ["/api/home"]] });
      },
    },
    {
      key: "v",
      label: "its log",
      needsRow: false,
      run: async (ctx) => {
        await ctx.startJob({ kind: "journalctl", unit: collectorUnit, title: "Collector log" });
      },
    },
  ],
  "runs/jobs": [
    {
      key: "x",
      label: "stop the run",
      needsRow: true,
      confirm: ({ row }) => {
        if (runState(row) !== "running") throw new Error("This run has already ended.");
        return { title: "Stop this run?", warning: row?.cells[1]?.text ?? "" };
      },
      run: async ({ row }) => {
        if (row) await stopJob(Number(row.key));
      },
    },
  ],
  "runs/commands": [{ key: "a", label: "run it", needsRow: true, run: (ctx) => (ctx.row ? askCommand(ctx, ctx.row.key) : undefined) }],
  "records/lists": [
    {
      key: "enter",
      label: "open the list",
      needsRow: true,
      // A list's row is keyed by its service path.
      run: ({ row, go, say }) => {
        const problem = row && openRecords(row.key, go);
        if (problem) say(problem, "bad");
      },
    },
    openAPath,
  ],
  "records/list": [openAPath],
};

/** findAction is another section's action by "tab/section" and key, for a run
 * that is that key. */
function findAction(section: string, key: string): Action | undefined {
  return sectionActions[section]?.find((a) => a.key === key);
}

/** startActions are the runs of Runs › Start a run as actions, which the
 * palette lists as "start", wherever the app is, as the terminal app's does. */
export const startActions: Action[] = runs.map((r) => ({
  key: "",
  label: r.title.charAt(0).toLowerCase() + r.title.slice(1),
  needsRow: false,
  run: (ctx) => r.start(ctx, findAction),
}));

const none: Action[] = [];

/** actionsFor lists the open page's actions. A stock's page, /stocks/<SYMBOL>,
 * is no section, but has the stock actions. */
export function actionsFor(tab: string | undefined, section: string | undefined): Action[] {
  if (tab === "stocks" && section && !findSection(tab, section)) return stockActions;
  return sectionActions[`${tab}/${section}`] ?? none;
}
