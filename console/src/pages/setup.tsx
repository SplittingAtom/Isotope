import { Check, Circle } from "lucide-react";
import type { ReactNode } from "react";
import { Link } from "react-router";
import { useChangeProject, useLimits, useNamespaces, useStores } from "../api/admin";
import type { Project } from "../api/client";
import { useCatalog, useMe, usePresets, useProjects } from "../api/queries";
import { amount, bytes, cpus } from "../lib/quantity";
import { missing } from "../lib/setup";
import { thingStatus } from "../lib/status";
import { capital } from "../lib/words";
import { Button, buttonStyle } from "../ui/button";
import { Empty, PageHeader, Panel } from "../ui/panel";
import { Problem } from "../ui/problem";
import { Refused } from "../ui/refused";
import { Status } from "../ui/status";
import { RegisterStore } from "./admin/stores";

/** Takes the first administrator through what has to be there before a database can be. */
export function SetupPage() {
  const { data: me } = useMe();
  if (!me?.administrator) {
    return (
      <Empty title="This is for platform administrators">
        <title>Setup · Isotope</title>
        They are the people in the Catalyst group Isotope Administrators.
      </Empty>
    );
  }
  return <Steps />;
}

function Steps() {
  const stores = useStores();
  const catalog = useCatalog();
  const presets = usePresets();
  const projects = useProjects();
  const limits = useLimits();
  const namespaces = useNamespaces();
  const all = [stores, catalog, presets, projects, limits, namespaces];
  const failed = all.find(({ data, error }) => !data && error);
  if (failed?.error) return <Problem error={failed.error} retry={() => void Promise.all(all.map((query) => query.refetch()))} />;
  if (!stores.data || !catalog.data || !presets.data || !projects.data || !limits.data || !namespaces.data) return <div role="status" aria-label="Loading" />;

  const { versions } = catalog.data;
  const working = stores.data.find(({ status }) => status.phase === "Ready");
  const without = projects.data.filter(({ objectStore }) => !objectStore);
  const admitted = namespaces.data.filter(({ accepts }) => accepts);
  const quota = limits.data.inForce.defaultQuota;
  const left = missing({ versions: versions.length, presets: presets.data.length, projects: projects.data });
  const ready = !!working && left.length === 0;
  return (
    <div className="mx-auto max-w-3xl">
      <PageHeader title={ready ? "Isotope is ready" : "Set up Isotope"}>
        {ready ? "People can create databases. You can change all of this later under Administration." : "This has to be there before anybody can create a database. Everything else is filled in already."}
      </PageHeader>
      <ol className="space-y-4">
        <Step title="Register an object store" done={!!working} about="Every database is backed up, from the first minute. The backups go to an S3-compatible store.">
          {stores.data.map((store) => (
            <p key={store.name} className="flex flex-wrap items-center gap-x-3 text-sm">
              <span className="font-medium">{store.name}</span>
              <Status {...thingStatus(store.status)} />
              {store.status.phase === "Failed" && <span className="text-muted-foreground">{store.status.message}</span>}
            </p>
          ))}
          {stores.data.length === 0 && <RegisterStore />}
          {stores.data.length > 0 && !working && (
            <Link to="/administration" className={buttonStyle()}>
              Object stores
            </Link>
          )}
        </Step>
        <Step title="Give a project its object store" done={projects.data.some(({ objectStore }) => objectStore)} about="Databases live in projects. A project gives groups of people their roles.">
          {projects.data.length === 0 && (
            <Link to="/administration/projects" className={buttonStyle({ intent: "primary" })}>
              Create a project
            </Link>
          )}
          {projects.data
            .filter(({ objectStore }) => objectStore)
            .map(({ name, objectStore }) => (
              <p key={name} className="text-sm">
                <Link to={`/projects/${name}/settings`} className="rounded-sm font-medium underline-offset-4 hover:underline">
                  {name}
                </Link>{" "}
                uses {objectStore}.
              </p>
            ))}
          {without.map((project) => (
            <Give key={project.name} project={project} store={working?.name} />
          ))}
        </Step>
        <Step
          title="Check what databases are made of"
          done={versions.length > 0 && presets.data.length > 0}
          about="Isotope came with these. They suit a first try."
        >
          <dl className="grid gap-x-6 gap-y-2 text-sm sm:grid-cols-[auto_1fr_auto]">
            <Row name="Postgres" to="/administration/postgres">
              {versions.map(({ version }) => version).join(", ") || "No version is published"}
            </Row>
            <Row name="Sizes" to="/administration/sizes">
              {presets.data
                .toSorted((a, b) => amount(a.memory) - amount(b.memory))
                .map(({ name, cpu, memory }) => `${capital(name)} (${cpus(amount(cpu))}, ${bytes(amount(memory))})`)
                .join(", ") || "There are none"}
            </Row>
            <Row name="Quota of a project" to="/administration/limits">
              {quota && `${cpus(amount(quota.cpu))}, ${bytes(amount(quota.memory))} of memory, ${bytes(amount(quota.storage))} of storage, ${quota.databases} databases`}
            </Row>
          </dl>
        </Step>
        <Step title="Admit namespaces" optional done={admitted.length > 0} about="An application gets its password as a Secret in its own namespace, once you admit that namespace. This can wait until there is an application.">
          {admitted.length > 0 && <p className="text-sm">{admitted.map(({ name }) => name).join(", ")}</p>}
          <Link to="/administration/namespaces" className={buttonStyle()}>
            Choose namespaces
          </Link>
        </Step>
      </ol>
      {ready && (
        <div className="mt-6 flex justify-end gap-2">
          <Link to="/" className={buttonStyle()}>
            All databases
          </Link>
          <Link to="/create" className={buttonStyle({ intent: "primary" })}>
            Create the first database
          </Link>
        </div>
      )}
    </div>
  );
}

function Step({ title, about, done, optional, children }: { title: string; about: string; done: boolean; optional?: boolean; children: ReactNode }) {
  return (
    <Panel className="p-5" aria-label={title} role="listitem">
      <div className="flex gap-3">
        {done ? <Check aria-hidden className="mt-1 size-5 shrink-0 text-status-success" /> : <Circle aria-hidden className="mt-1 size-5 shrink-0 text-muted-foreground" />}
        <div className="min-w-0 grow">
          <h2 className="font-display text-lg font-medium">
            {title}
            <span className="ml-2 font-sans text-sm font-normal text-muted-foreground">{done ? "Done" : optional ? "Optional" : "To do"}</span>
          </h2>
          <p className="text-sm text-pretty text-muted-foreground">{about}</p>
          <div className="mt-4 space-y-3">{children}</div>
        </div>
      </div>
    </Panel>
  );
}

function Row({ name, to, children }: { name: string; to: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{name}</dt>
      <dd>{children}</dd>
      <dd>
        <Link to={to} aria-label={`Change: ${name}`} className="rounded-sm text-primary underline-offset-4 hover:underline">
          Change
        </Link>
      </dd>
    </>
  );
}

function Give({ project, store }: { project: Project; store?: string }) {
  const change = useChangeProject(project.name);
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-3 text-sm">
        <span>
          <span className="font-medium">{project.name}</span> has none.
        </span>
        <Button intent={store ? "primary" : "secondary"} disabled={!store || change.isPending} onClick={() => change.mutate({ objectStore: store })}>
          {store ? `Use ${store} for ${project.name}` : "Register an object store first"}
        </Button>
      </div>
      <Refused>{change.error?.message}</Refused>
    </div>
  );
}
