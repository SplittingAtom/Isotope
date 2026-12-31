import type { ComponentProps, ReactNode } from "react";
import { cn } from "../lib/cn";

/** A section of a page. */
export function Panel({ className, ...rest }: ComponentProps<"section">) {
  return <section className={cn("glow-hover rounded-xl border bg-card", className)} {...rest} />;
}

/** What a page says when there is nothing to show, and what comes next. */
export function Empty({ title, children, action }: { title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <Panel className="flex flex-col items-center gap-2 px-6 py-16 text-center">
      <h2 className="font-display text-xl font-medium">{title}</h2>
      {children && <div className="max-w-prose text-sm text-pretty text-muted-foreground">{children}</div>}
      {action && <div className="mt-4">{action}</div>}
    </Panel>
  );
}

export function PageHeader({ title, children, actions }: { title: string; children?: ReactNode; actions?: ReactNode }) {
  return (
    <header className="mb-6 flex flex-wrap items-end justify-between gap-4">
      <div className="min-w-0">
        <title>{`${title} · Isotope`}</title>
        <h1 className="truncate font-display text-2xl font-medium">{title}</h1>
        {children && <p className="mt-1 text-sm text-muted-foreground">{children}</p>}
      </div>
      {actions && <div className="flex items-center gap-2">{actions}</div>}
    </header>
  );
}
