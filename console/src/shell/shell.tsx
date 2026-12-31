import { useEffect, useRef } from "react";
import { Link, NavLink, Outlet, useLocation } from "react-router";
import { Bot, Settings } from "lucide-react";
import { useDatabases, useMe, useProjects } from "../api/queries";
import { cn } from "../lib/cn";
import { buttonStyle } from "../ui/button";
import { Problem } from "../ui/problem";
import { CommandMenu } from "./command-menu";
import { ProjectSwitcher } from "./project-switcher";
import { UserMenu } from "./user-menu";

export function Brand() {
  return (
    <span className="flex items-center gap-2 font-display text-lg font-medium">
      <img src="/icon.svg" alt="" className="size-6" />
      Isotope
    </span>
  );
}

const link = ({ isActive }: { isActive: boolean }) => cn(buttonStyle({ intent: "quiet" }), isActive && "bg-secondary text-foreground");

/** What is around every page for somebody who is signed in. */
export function Shell() {
  const me = useMe();
  const projects = useProjects();
  const databases = useDatabases();
  const main = useRef<HTMLElement>(null);
  const { pathname } = useLocation();
  const last = useRef(pathname);
  useEffect(() => {
    // Whoever uses a keyboard or a screen reader starts at the top of the new page.
    if (last.current !== pathname) main.current?.focus();
    last.current = pathname;
  }, [pathname]);

  if (me.isError) {
    return (
      <main className="mx-auto max-w-2xl p-6 pt-24">
        <Problem error={me.error} retry={() => void me.refetch()} />
      </main>
    );
  }
  if (!me.data) return <div role="status" aria-label="Loading" />;
  return (
    <>
      <a href="#main" className="sr-only z-50 rounded-md bg-primary px-4 py-2 text-sm text-primary-foreground focus:not-sr-only focus:fixed focus:top-3 focus:left-3">
        Skip to the page
      </a>
      <header className="sticky top-0 z-40 border-b bg-card">
        <div className="mx-auto flex h-14 max-w-7xl items-center gap-3 px-4 sm:px-6">
          <Link to="/" className="rounded-md max-sm:hidden">
            <Brand />
          </Link>
          <nav aria-label="Project" className="sm:ml-3">
            <ProjectSwitcher projects={projects.data ?? []} />
          </nav>
          <div className="ml-auto flex items-center gap-1">
            <NavLink to="/agents" aria-label="Agents" className={link}>
              <Bot aria-hidden />
              <span className="max-md:hidden">Agents</span>
            </NavLink>
            {me.data.administrator && (
              <NavLink to="/administration" aria-label="Administration" className={link}>
                <Settings aria-hidden />
                <span className="max-md:hidden">Administration</span>
              </NavLink>
            )}
            <CommandMenu projects={projects.data ?? []} databases={databases.data ?? []} administrator={me.data.administrator} />
            <UserMenu me={me.data} />
          </div>
        </div>
      </header>
      <main id="main" ref={main} tabIndex={-1} className="mx-auto max-w-7xl px-4 py-8 outline-none sm:px-6">
        <Outlet />
      </main>
    </>
  );
}
