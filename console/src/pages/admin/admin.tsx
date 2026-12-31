import type { UseQueryResult } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { Outlet } from "react-router";
import { useMe } from "../../api/queries";
import { Empty, PageHeader } from "../../ui/panel";
import { Problem } from "../../ui/problem";
import { Tabs } from "../../ui/tabs";

export const adminPages = [
  { to: "/administration", label: "Object stores" },
  { to: "/administration/postgres", label: "Postgres" },
  { to: "/administration/sizes", label: "Sizes" },
  { to: "/administration/parameters", label: "Parameters" },
  { to: "/administration/projects", label: "Projects" },
  { to: "/administration/namespaces", label: "Namespaces" },
  { to: "/administration/limits", label: "Limits" },
  { to: "/administration/usage", label: "Usage" },
  { to: "/administration/audit", label: "Audit trail" },
];

/** What is around the pages of the platform administrator. */
export function AdminPage() {
  const { data: me } = useMe();
  if (!me?.administrator) {
    return (
      <Empty title="This is for platform administrators">
        <title>Administration · Isotope</title>
        They are the people in the Catalyst group Isotope Administrators.
      </Empty>
    );
  }
  return (
    <>
      <PageHeader title="Administration">What every project in this installation has to work with.</PageHeader>
      <Tabs label="Administration" tabs={adminPages} />
      <Outlet />
    </>
  );
}

/** Shows what was asked for once it is there. */
export function Loaded<T>({ query, children }: { query: UseQueryResult<T, Error>; children: (data: T) => ReactNode }) {
  if (query.data !== undefined) return children(query.data);
  return query.error ? <Problem error={query.error} retry={() => void query.refetch()} /> : <div role="status" aria-label="Loading" />;
}

/** What a page is for, and what can be added on it. */
export function Intro({ title, children, action }: { title: string; children: ReactNode; action?: ReactNode }) {
  return (
    <div className="mb-4 flex flex-wrap items-end justify-between gap-4">
      <title>{`${title} · Isotope`}</title>
      <div className="max-w-prose">
        <h2 className="font-display text-lg font-medium">{title}</h2>
        <p className="text-sm text-pretty text-muted-foreground">{children}</p>
      </div>
      {action}
    </div>
  );
}
