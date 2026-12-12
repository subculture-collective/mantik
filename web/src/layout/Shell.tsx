import { useEffect, useRef } from "react";
import { Link, Outlet, useParams } from "@tanstack/react-router";
import { LogOut } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { tabs } from "./tabs";
import { ThemeToggle } from "./ThemeToggle";

/** Shell is the tab bar above every page. */
export function Shell() {
  const params = useParams({ strict: false }) as { tab?: string };
  const activeTab = useRef<HTMLAnchorElement>(null);
  useEffect(() => {
    // On a phone the tab bar scrolls; keep the open tab in sight.
    activeTab.current?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [params.tab]);
  return (
    <div className="flex h-dvh flex-col">
      <header className="flex items-stretch bg-bar text-bar-foreground">
        <h1 className="flex items-center px-3 font-semibold max-sm:sr-only">
          <Link to="/$tab/$section" params={{ tab: "home", section: "home" }}>
            Mantik
          </Link>
        </h1>
        <nav aria-label="Tabs" className="flex min-w-0 flex-1 overflow-x-auto [scrollbar-width:none]">
          {tabs.map((t) => {
            const active = t.id === params.tab;
            return (
              <Link
                key={t.id}
                ref={active ? activeTab : undefined}
                to="/$tab/$section"
                params={{ tab: t.id, section: t.sections[0].id }}
                aria-current={active ? "page" : undefined}
                className={cn("px-3 py-1.5 whitespace-nowrap", active ? "bg-bar-active font-semibold text-bar-active-foreground" : "hover:bg-bar-active/20")}
              >
                {t.title}
              </Link>
            );
          })}
        </nav>
        <div className="flex items-center gap-0.5 px-1">
          <ThemeToggle />
          <form method="post" action="/sign-out" className="flex">
            <Button type="submit" variant="ghost" size="sm" className="hover:bg-bar-active/20 hover:text-bar-foreground" aria-label="Sign out" title="Sign out">
              <LogOut aria-hidden />
              <span className="hidden md:inline">Sign out</span>
            </Button>
          </form>
        </div>
      </header>
      <main className="flex min-h-0 flex-1 flex-col">
        <Outlet />
      </main>
    </div>
  );
}

export function NotFound() {
  return (
    <div className="p-4">
      <p>The web app has no such page.</p>
      <Link to="/$tab/$section" params={{ tab: "home", section: "home" }} className="text-primary underline underline-offset-4">
        Go to Home
      </Link>
    </div>
  );
}
