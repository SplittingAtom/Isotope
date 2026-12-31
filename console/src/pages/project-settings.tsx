import { type ReactNode, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { useChangeProject, useDeleteProject, useLimits, useStores } from "../api/admin";
import { type Groups, type Project, type ProjectChange, type Quota, said } from "../api/client";
import { useMe, useProjects } from "../api/queries";
import { capital, days } from "../lib/words";
import { Button } from "../ui/button";
import { Confirm } from "../ui/dialog";
import { Choice, Field, Input } from "../ui/field";
import { Form } from "../ui/form";
import { GroupFields } from "../ui/groups";
import { Empty, PageHeader, Panel } from "../ui/panel";
import { Problem } from "../ui/problem";
import { QuotaFields } from "../ui/quota";

/** Who is in a project and when its databases are maintained, for its owners. What it can use is for administrators. */
export function ProjectSettingsPage() {
  const { project: name } = useParams();
  const projects = useProjects();
  const { data: me } = useMe();
  if (!projects.data) return projects.error ? <Problem error={projects.error} retry={() => void projects.refetch()} /> : <div role="status" aria-label="Loading" />;
  const project = projects.data.find((p) => p.name === name);
  if (!project || !["owner", "administrator"].includes(project.role)) {
    return (
      <Empty title={project ? "These settings are for owners" : `There is no project ${name}`}>
        <title>Project · Isotope</title>
        {project ? "Ask an owner of the project, or a platform administrator." : "Or you have no role in it."}
      </Empty>
    );
  }
  return (
    <>
      <Link to={`/projects/${project.name}`} className="rounded-sm text-sm text-muted-foreground underline-offset-4 hover:underline">
        {project.name}
      </Link>
      <PageHeader title={`Settings of ${project.name}`} />
      <div className="max-w-3xl space-y-6">
        <Access key={JSON.stringify(project.groups)} project={project} />
        <Maintenance key={JSON.stringify(project.maintenanceWindow)} project={project} />
        {me?.administrator && (
          <>
            <Limits key={JSON.stringify(project.ownQuota)} project={project} />
            <Store key={project.objectStore} project={project} />
            <Delete project={project} />
          </>
        )}
      </div>
    </>
  );
}

function Setting({ project, title, about, change, fields, children }: { project: Project; title: string; about: string; change?: ProjectChange; fields?: string[]; children: (error: Error | null) => ReactNode }) {
  const save = useChangeProject(project.name);
  return (
    <Panel className="p-5" aria-label={title}>
      <h2 className="font-display text-lg font-medium">{title}</h2>
      <p className="mb-4 text-sm text-pretty text-muted-foreground">{about}</p>
      <Form action="Save" doing="Saving" busy={save.isPending} ready={!!change} error={save.error} fields={fields} onSubmit={() => change && save.mutate(change)}>
        {children(save.error)}
      </Form>
    </Panel>
  );
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);
const filled = ({ owners = [], members = [], viewers = [] }: Groups) => ({ owners, members, viewers });

function Access({ project }: { project: Project }) {
  const [groups, setGroups] = useState<Groups>(filled(project.groups));
  return (
    <Setting
      project={project}
      title="Access"
      about="People get their role from the Catalyst groups they are in. Platform administrators can do everything."
      change={same(filled(groups), filled(project.groups)) ? undefined : { groups }}
    >
      {() => <GroupFields groups={groups} onChange={setGroups} />}
    </Setting>
  );
}

function Maintenance({ project }: { project: Project }) {
  const now = project.maintenanceWindow ?? { day: "sunday" as const, startUTC: "02:00" };
  const [wanted, setWanted] = useState(now);
  return (
    <Setting
      project={project}
      title="Maintenance window"
      about="Upgrades that restart a database start in this hour, unless the database has a window of its own."
      change={same(wanted, now) ? undefined : { maintenanceWindow: wanted }}
      fields={["maintenanceWindow.startUTC"]}
    >
      {(error) => (
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Day">
            <Choice value={wanted.day} onChange={(day) => setWanted({ ...wanted, day: day as typeof now.day })} options={days.map((day) => ({ value: day, label: capital(day) }))} />
          </Field>
          <Field label="Start, in UTC" error={said(error, "maintenanceWindow.startUTC")}>
            <Input type="time" value={wanted.startUTC} onValueChange={(startUTC) => setWanted({ ...wanted, startUTC })} className="tabular-nums" />
          </Field>
        </div>
      )}
    </Setting>
  );
}

function Limits({ project }: { project: Project }) {
  const limits = useLimits().data;
  const [quota, setQuota] = useState<Quota>(project.ownQuota);
  const changed = (["cpu", "memory", "storage", "databases"] as const).some((key) => quota[key] !== project.ownQuota[key]);
  return (
    <Setting
      project={project}
      title="Quota"
      about="What its databases can use together. A field that is empty follows the installation's limit, which is shown in grey."
      change={changed ? { quota } : undefined}
      fields={["quota.cpu", "quota.memory", "quota.storage", "quota.databases"]}
    >
      {(error) => <QuotaFields quota={quota} onChange={setQuota} otherwise={limits?.inForce.defaultQuota} error={(name) => said(error, `quota.${name}`)} />}
    </Setting>
  );
}

function Store({ project }: { project: Project }) {
  const stores = useStores().data ?? [];
  const [store, setStore] = useState(project.objectStore ?? "");
  return (
    <Setting
      project={project}
      title="Object store"
      about="Where the backups go. It can change only while the project has no databases and no backups."
      change={store === (project.objectStore ?? "") ? undefined : { objectStore: store }}
      fields={["objectStore"]}
    >
      {(error) => (
        <Field label="Object store" error={said(error, "objectStore")} className="max-w-xs">
          <Choice value={store} onChange={setStore} options={stores.map(({ name }) => ({ value: name, label: name }))} />
        </Field>
      )}
    </Setting>
  );
}

function Delete({ project }: { project: Project }) {
  const [asking, setAsking] = useState(false);
  const remove = useDeleteProject();
  const navigate = useNavigate();
  return (
    <Panel className="p-5" aria-label="Delete">
      <h2 className="font-display text-lg font-medium">Delete</h2>
      <p className="mt-1 mb-4 text-sm text-pretty text-muted-foreground">Only a project without databases, and without backups of deleted ones, can be deleted.</p>
      <Button intent="destructive" onClick={() => setAsking(true)}>
        Delete project
      </Button>
      <Confirm
        open={asking}
        onClose={() => {
          setAsking(false);
          remove.reset();
        }}
        title={`Delete ${project.name}?`}
        typing={project.name}
        action="Delete project"
        destructive
        busy={remove.isPending}
        error={remove.error?.message}
        onConfirm={() => remove.mutate(project.name, { onSuccess: () => void navigate("/administration/projects") })}
      >
        Its namespace goes with it, and everything that is in there.
      </Confirm>
    </Panel>
  );
}
