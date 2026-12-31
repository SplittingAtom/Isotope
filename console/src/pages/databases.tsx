import { Plus, Search } from "lucide-react";
import { useState } from "react";
import { Link, Navigate, useLocation, useParams, useSearchParams } from "react-router";
import type { Database } from "../api/client";
import { useDatabases, useMe, useProjects } from "../api/queries";
import { useBackups, useDeleted } from "../api/recovery";
import { databaseStatus } from "../lib/status";
import { at, flavors, shapes } from "../lib/words";
import { Button, buttonStyle } from "../ui/button";
import { Empty, PageHeader, Panel } from "../ui/panel";
import { Problem } from "../ui/problem";
import { Status } from "../ui/status";
import { Actions, Table } from "../ui/table";
import { RestoreDialog, type Source } from "./database/restore";

/** The databases of one project, or of all the projects somebody is in. */
export function DatabasesPage() {
  const { project: name } = useParams();
  const { key } = useLocation();
  const projects = useProjects();
  const { data: me } = useMe();
  const databases = useDatabases();
  const project = projects.data?.find((p) => p.name === name);
  const error = projects.error ?? databases.error;

  if (error && !(projects.data && databases.data)) {
    return <Problem error={error} retry={() => void Promise.all([projects.refetch(), databases.refetch()])} />;
  }
  if (!projects.data || !databases.data) return <Loading title={name ?? "Databases"} />;
  if (name && !project) {
    return (
      <Empty title={`There is no project ${name}`}>
        <title>Not found · Isotope</title>
        Or you have no role in it. The projects you are in are listed at the top of the page.
      </Empty>
    );
  }
  // In a new installation there is something to do first.
  if (!name && me?.administrator && databases.data.length === 0 && projects.data.every(({ objectStore }) => !objectStore)) return <Navigate to="/setup" replace />;
  if (projects.data.length === 0) return <NoProjects />;
  const mayCreate = (project ? [project] : projects.data).some(({ role }) => role !== "viewer");
  const shown = name ? databases.data.filter((db) => db.project === name) : databases.data;
  return (
    <>
      <PageHeader title={name ?? "Databases"} actions={
          <>
            {project && (
              <Link to={`/projects/${project.name}/audit`} className={buttonStyle()}>
                Audit trail
              </Link>
            )}
            {project && ["owner", "administrator"].includes(project.role) && (
              <Link to={`/projects/${project.name}/settings`} className={buttonStyle()}>
                Project settings
              </Link>
            )}
            {mayCreate && shown.length > 0 && <Create project={name} />}
          </>
        }>
        {project ? `You are ${article(project.role)} in this project.` : "In every project you are in."}
      </PageHeader>
      {error && (
        <p role="status" className="mb-4 text-sm text-muted-foreground">
          This may be out of date: {error.message}
        </p>
      )}
      {shown.length === 0 ? <NoDatabases mayCreate={mayCreate} project={name} /> : <List key={key} databases={shown} withProject={!name} />}
      {name && <DeletedDatabases key={`deleted ${name}`} project={name} mayCreate={mayCreate} />}
    </>
  );
}

/** What was deleted and can still come back. */
function DeletedDatabases({ project, mayCreate }: { project: string; mayCreate: boolean }) {
  // Those from before an upgrade are with the database they belong to.
  const deleted = useDeleted(project).data?.filter(({ database }) => !database) ?? [];
  const backups = useBackups(project).data ?? [];
  const [source, setSource] = useState<Source>();
  if (deleted.length === 0) return null;
  return (
    <section className="mt-8">
      <h2 className="font-display text-lg font-medium">Deleted databases</h2>
      <p className="mb-3 text-sm text-pretty text-muted-foreground">Each can be restored as a new database until its backups expire.</p>
      <Table label="Deleted databases" head={["Name", "Deleted", "Restorable until", "Postgres", "(Actions)"]}>
        {deleted.map((d) => (
          <tr key={d.name}>
            <th scope="row" className="font-medium">
              {d.name}
            </th>
            <td className="whitespace-nowrap">{at(d.deletedAt)}</td>
            <td className="whitespace-nowrap">{at(d.expiresAt)}</td>
            <td>{d.version}</td>
            <Actions>
              {mayCreate && (
                <Button
                  intent="quiet"
                  aria-label={`Restore ${d.name}`}
                  onClick={() =>
                    setSource({ project, database: d.name, title: `Restore ${d.name}`, runs: false, earliest: d.earliestPoint, latest: d.latestPoint, backups: backups.filter((b) => b.database === d.name && b.status.phase === "Ready") })
                  }
                >
                  Restore
                </Button>
              )}
            </Actions>
          </tr>
        ))}
      </Table>
      <RestoreDialog source={source} onClose={() => setSource(undefined)} />
    </section>
  );
}

const article = (role: string) => `${/^[aeiou]/.test(role) ? "an" : "a"} ${role}`;

function NoProjects() {
  const { data: me } = useMe();
  return (
    <Empty title={me?.administrator ? "There are no projects yet" : "You are not in a project yet"}>
      <title>Databases · Isotope</title>
      {me?.administrator
        ? "Databases live in projects. A project gives groups of people their roles and has a quota."
        : "Databases live in projects. A platform administrator, or an owner of a project, lets you in by giving one of your Catalyst groups a role."}
    </Empty>
  );
}

const Create = ({ project }: { project?: string }) => (
  <Link to={project ? `/create?project=${project}` : "/create"} className={buttonStyle({ intent: "primary" })}>
    <Plus aria-hidden />
    Create database
  </Link>
);

function NoDatabases({ mayCreate, project }: { mayCreate: boolean; project?: string }) {
  return (
    <Empty title="No databases yet" action={mayCreate && <Create project={project} />}>
      {mayCreate ? "A database is ready to use a minute or so after you create it." : "You can look at databases here once a member or an owner of the project has created one."}
    </Empty>
  );
}

function Loading({ title }: { title: string }) {
  return (
    <div role="status" aria-label="Loading">
      <PageHeader title={title} />
      <Panel className="h-56 animate-pulse" />
    </div>
  );
}

function List({ databases, withProject }: { databases: Database[]; withProject: boolean }) {
  // What is typed does not go through the address, which is too slow for it.
  const [params] = useSearchParams();
  const [wanted, setWanted] = useState(params.get("q") ?? "");
  const found = databases.filter((db) => db.name.includes(wanted.trim().toLowerCase()));
  return (
    <>
      <div className="relative mb-4 max-w-xs">
        <Search aria-hidden className="pointer-events-none absolute top-2.5 left-3 size-4 text-muted-foreground" />
        <input
          type="search"
          aria-label="Find a database"
          placeholder="Find a database"
          value={wanted}
          onChange={(event) => setWanted(event.target.value)}
          className="h-9 w-full rounded-md border border-input bg-card pr-3 pl-9 text-sm placeholder:text-muted-foreground"
        />
      </div>
      <p role="status" className="sr-only">
        {found.length} of {databases.length} databases
      </p>
      {found.length === 0 ? (
        <Empty title="Nothing has that name" />
      ) : (
        <Panel className="overflow-x-auto" aria-label="Databases" tabIndex={0}>
          <table className="w-full text-left text-sm">
            <thead className="text-muted-foreground">
              <tr className="border-b [&>th]:px-4 [&>th]:py-3 [&>th]:font-medium [&>th]:whitespace-nowrap">
                <th scope="col">Name</th>
                {withProject && <th scope="col">Project</th>}
                <th scope="col">Status</th>
                <th scope="col">Shape</th>
                <th scope="col">Size</th>
                <th scope="col" className="text-right">
                  Storage
                </th>
                <th scope="col">Postgres</th>
              </tr>
            </thead>
            <tbody>
              {found.map((db) => (
                <Row key={`${db.project}/${db.name}`} db={db} withProject={withProject} />
              ))}
            </tbody>
          </table>
        </Panel>
      )}
    </>
  );
}

function Row({ db, withProject }: { db: Database; withProject: boolean }) {
  const status = databaseStatus(db);
  const running = db.status.phase === "Ready" || db.status.phase === "Changing";
  return (
    <tr className="border-b last:border-0 [&>*]:px-4 [&>*]:py-3 [&>*]:align-top">
      <th scope="row" className="max-w-64 truncate font-medium">
        <Link to={`/projects/${db.project}/databases/${db.name}`} className="rounded-sm underline-offset-4 hover:text-primary hover:underline">
          {db.name}
        </Link>
      </th>
      {withProject && <td className="max-w-48 truncate">{db.project}</td>}
      <td>
        <Status {...status} />
        {status.why && <p className="mt-1 max-w-sm min-w-56 text-xs text-pretty break-words text-muted-foreground">{status.why}</p>}
      </td>
      <td className="whitespace-nowrap">
        {shapes[db.shape] ?? db.shape}
        {db.readReplicas > 0 && <span className="text-muted-foreground"> + {db.readReplicas} read</span>}
      </td>
      <td>{db.preset}</td>
      <td className="text-right whitespace-nowrap tabular-nums">
        {db.storage}
        {running && db.storageUsedPercent > 0 && <span className="text-muted-foreground"> · {db.storageUsedPercent}% full</span>}
      </td>
      <td className="whitespace-nowrap">
        {db.runningVersion || db.postgres.version}
        {db.flavor !== "standard" && <span className="text-muted-foreground"> · {flavors[db.flavor] ?? db.flavor}</span>}
      </td>
    </tr>
  );
}
