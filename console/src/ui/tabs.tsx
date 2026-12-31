import { NavLink } from "react-router";
import { cn } from "../lib/cn";

/** The pages of one thing. */
export function Tabs({ label, tabs }: { label: string; tabs: { to: string; label: string }[] }) {
  return (
    <nav aria-label={label} className="mt-6 mb-6 flex gap-1 overflow-x-auto border-b">
      {tabs.map(({ to, label }) => (
        <NavLink
          key={to}
          to={to}
          end={to === "."}
          className={({ isActive }) =>
            cn("border-b-2 px-3 py-2 text-sm font-medium whitespace-nowrap transition-colors duration-150", isActive ? "border-primary" : "border-transparent text-muted-foreground hover:text-foreground")
          }
        >
          {label}
        </NavLink>
      ))}
    </nav>
  );
}
