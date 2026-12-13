import { useCallback, useEffect, useRef } from "react";
import { getRouteApi, Link } from "@tanstack/react-router";
import { sectionViews } from "@/sections/registry";
import { cn } from "@/lib/utils";
import { tableView, type TableView } from "./search";
import { builtSection, findSection, type SectionInfo, type TabInfo } from "./tabs";

const route = getRouteApi("/$tab/$section");

/** SectionPage is one tab's section bar and the open section. */
export function SectionPage() {
  const { tab, section } = route.useParams();
  const view = route.useSearch();
  const navigate = route.useNavigate();
  const found = findSection(tab, section);
  const built = builtSection(tab, section);
  const View = sectionViews[`${tab}/${section}`];

  // Filter and sort replace the history entry; opening or closing a row adds
  // one, so Back closes a row.
  const setView = useCallback(
    (patch: Partial<TableView>, push = false) => navigate({ search: (prev) => tableView({ ...prev, ...patch }), replace: !push }),
    [navigate],
  );

  if (!found) return null; // the route refuses unknown sections first
  return (
    <>
      <SectionBar tab={found.tab} current={section} book={view.book} />
      {View && built ? (
        <View key={`${tab}/${section}`} everySeconds={built.everySeconds} view={view} setView={setView} />
      ) : (
        <NotYet tab={found.tab} section={found.section} />
      )}
    </>
  );
}

// The paper book is chosen once for the Portfolio tab, as in the terminal app:
// the section links carry it, so Paper book, Fills and Deposits agree.
function SectionBar({ tab, current, book }: { tab: TabInfo; current: string; book?: string }) {
  const activeSection = useRef<HTMLAnchorElement>(null);
  useEffect(() => {
    activeSection.current?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [tab.id, current]);
  return (
    <nav aria-label={`${tab.title} sections`} className="flex overflow-x-auto border-b px-1 [scrollbar-width:none]">
      {tab.sections.map((s) => {
        const active = s.id === current;
        return (
          <Link
            key={s.id}
            ref={active ? activeSection : undefined}
            to="/$tab/$section"
            params={{ tab: tab.id, section: s.id }}
            search={tab.id === "portfolio" && book ? { book } : undefined}
            aria-current={active ? "page" : undefined}
            className={cn(
              "px-2.5 py-1.5 whitespace-nowrap text-muted-foreground hover:text-foreground",
              active && "font-semibold text-tone-title underline decoration-2 underline-offset-[0.4rem] hover:text-tone-title",
            )}
          >
            {s.title}
          </Link>
        );
      })}
    </nav>
  );
}

function NotYet({ tab, section }: { tab: TabInfo; section: SectionInfo }) {
  return (
    <div className="space-y-1 p-4">
      <p>
        {tab.title} › {section.title} is not in the web app yet.
      </p>
      <p className="text-muted-foreground">
        The terminal app has it: run <code className="font-mono">mantik</code> on the host and open {tab.title} › {section.title}.
      </p>
    </div>
  );
}
