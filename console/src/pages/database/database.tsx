import { Play, Square } from "lucide-react";
import { Link, NavLink, Outlet, useOutletContext, useParams } from "react-router";
import { toast } from "sonner";
import { type Database, Refusal } from "../../api/client";
import { isBusy, useChangeDatabase, useDatabase } from "../../api/queries";
import { cn } from "../../lib/cn";
import { databaseStatus } from "../../lib/status";
import { flavors, shapes } from "../../lib/words";
import { Button, buttonStyle } from "../../ui/button";
import { Empty } from "../../ui/panel";
import { Problem } from "../../ui/problem";
import { Status } from "../../ui/status";

/** The database that the page inside is about. */
export const useThis = () => useOutletContext<Database>();

const tabs = [
  { to: ".", label: "Overview" },
  { to: "settings", label: "Settings" },
];

/** What is around each page of a database. */
export function DatabasePage() {
  const { project = "", database = "" } = useParams();
  const { data: db, error, refetch } = useDatabase(project, database);
  if (error instanceof Refusal && error.status === 404) {
    return (
      <Empty
        title={`There is no database ${database}`}
        action={
          <Link to={`/projects/${project}`} className={buttonStyle()}>
            Databases of {project}
          </Link>
        }
      >
        <title>Not found · Isotope</title>
        It may have been deleted, or you have no role in the project {project}.
      </Empty>
    );
  }
  if (!db) return error ? <Problem error={error} retry={() => void refetch()} /> : <div role="status" aria-label="Loading" />;
  return (
    <>
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <Link to={`/projects/${project}`} className="rounded-sm text-sm text-muted-foreground underline-offset-4 hover:underline">
            {project}
          </Link>
          <div className="mt-1 flex flex-wrap items-center gap-x-4 gap-y-1">
            <h1 className="truncate font-display text-2xl font-medium">{db.name}</h1>
            <span role="status" className="text-sm">
              <Status {...databaseStatus(db)} />
            </span>
          </div>
          <p className="mt-1 text-sm text-muted-foreground">
            Postgres {db.runningVersion || db.postgres.version} · {flavors[db.flavor] ?? db.flavor} · {shapes[db.shape] ?? db.shape}
          </p>
        </div>
        {db.canManage && db.status.phase !== "Deleting" && <StopOrStart db={db} />}
      </header>
      <nav aria-label="Database" className="mt-6 mb-6 flex gap-1 border-b">
        {tabs.map(({ to, label }) => (
          <NavLink
            key={to}
            to={to}
            end
            className={({ isActive }) =>
              cn("-mb-px border-b-2 px-3 py-2 text-sm font-medium transition-colors duration-150", isActive ? "border-primary" : "border-transparent text-muted-foreground hover:text-foreground")
            }
          >
            {label}
          </NavLink>
        ))}
      </nav>
      <Outlet context={db} />
    </>
  );
}

function StopOrStart({ db }: { db: Database }) {
  const change = useChangeDatabase(db, ({ state }) => toast.success(state === "running" ? `${db.name} is starting` : `${db.name} is stopping. Its data and backups stay.`));
  const stopped = db.state === "stopped";
  return (
    <Button
      disabled={isBusy(db) || change.isPending}
      onClick={() => change.mutate({ state: stopped ? "running" : "stopped" }, { onError: ({ message }) => toast.error(message) })}
    >
      {stopped ? <Play aria-hidden /> : <Square aria-hidden />}
      {stopped ? "Start" : "Stop"}
    </Button>
  );
}
