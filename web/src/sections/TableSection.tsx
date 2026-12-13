// A section that reads one service path, refetches it on the section's
// interval and shows it as a table whose rows open to their details.
import { useMemo } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useServiceRead, type ServiceError } from "@/lib/api";
import { cn } from "@/lib/utils";
import { DataTable, useDataTable, visibleRows } from "@/table/DataTable";
import { Facts } from "@/table/Facts";
import type { Pane } from "@/table/pane";
import { CloseButton, RowDetail } from "@/table/RowDetail";
import { ReadStatus } from "./ReadStatus";
import type { SectionProps } from "./types";

const noPane: Pane = { columns: [], rows: [], empty: "" };

interface TableSectionProps<T> extends SectionProps {
  /** path is the service route, read through mantik web's /v1 forward. */
  path: string;
  /** toPane turns the answer into the table; readAt is when it was read. */
  toPane: (data: T, readAt: Date) => Pane;
  /** recover turns a failed read into an answer, or throws a better error. */
  recover?: (err: ServiceError) => T | undefined;
}

export function TableSection<T>({ path, toPane, recover, everySeconds, view, setView }: TableSectionProps<T>) {
  const query = useServiceRead<T>(path, everySeconds, recover);
  const pane = useMemo(() => (query.data === undefined ? undefined : toPane(query.data, new Date(query.dataUpdatedAt))), [query.data, query.dataUpdatedAt, toPane]);
  const table = useDataTable(pane ?? noPane, view, setView);
  const rows = visibleRows(table);
  const opened = view.row === undefined ? undefined : pane?.rows.find((r) => r.key === view.row);
  const close = () => setView({ row: undefined }, true);

  let body;
  if (!pane) {
    body = query.error ? (
      <div className="space-y-2 p-3">
        <p className="text-tone-bad">{query.error.message}</p>
        <Button variant="outline" size="sm" onClick={() => void query.refetch()}>
          Try again
        </Button>
      </div>
    ) : (
      <p className="p-3 text-tone-dim">Reading…</p>
    );
  } else if (pane.rows.length === 0) {
    body = <p className="p-3 text-tone-dim">{pane.empty}</p>;
  } else {
    body = (
      <>
        <DataTable table={table} pane={pane} opened={view.row} onOpen={(key) => setView({ row: key }, true)} />
        {rows.length === 0 && (
          <div className="flex items-center gap-2 p-3 text-tone-dim">
            No row matches “{view.q}”.
            <Button variant="link" size="sm" className="px-0" onClick={() => setView({ q: undefined })}>
              Clear the filter
            </Button>
          </div>
        )}
      </>
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b px-3 py-1.5">
        <Input
          type="search"
          className="h-7 w-full sm:w-60"
          placeholder="Filter"
          aria-label="Filter rows"
          value={view.q ?? ""}
          onChange={(e) => setView({ q: e.target.value || undefined })}
        />
        {pane && pane.rows.length > 0 && (
          <span className="text-xs text-tone-dim tabular-nums">
            {view.q ? `${rows.length} of ${pane.rows.length}` : pane.rows.length === 1 ? "1 row" : `${pane.rows.length} rows`}
          </span>
        )}
        <ReadStatus className="sm:ml-auto" everySeconds={everySeconds} read={{ hasData: pane !== undefined, dataUpdatedAt: query.dataUpdatedAt, error: query.error }} />
      </div>
      <div className="flex min-h-0 flex-1">
        <div className={cn("min-h-0 min-w-0 flex-1 overflow-auto", view.row !== undefined && "hidden lg:block")}>
          {pane?.head && <Facts facts={pane.head} className="border-b p-3" />}
          {body}
        </div>
        {view.row !== undefined && (
          <aside aria-label="Opened row" className="min-h-0 w-full overflow-auto p-3 lg:w-[32rem] lg:flex-none lg:border-l">
            {opened?.detail ? (
              <RowDetail detail={opened.detail} onClose={close} />
            ) : (
              <div className="flex items-start gap-2">
                <p className="flex-1 text-tone-dim">{pane ? `This section has no row “${view.row}” now.` : "Reading…"}</p>
                <CloseButton onClose={close} />
              </div>
            )}
          </aside>
        )}
      </div>
    </div>
  );
}
