import { Plus } from "lucide-react";
import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { useCreateProject, useStores } from "../../api/admin";
import { type Groups, type Project, said } from "../../api/client";
import { useProjects } from "../../api/queries";
import { amount, bytes, cpus } from "../../lib/quantity";
import { thingStatus } from "../../lib/status";
import { Button } from "../../ui/button";
import { Choice, Field, Input } from "../../ui/field";
import { Cancel, Form, FormDialog } from "../../ui/form";
import { GroupFields } from "../../ui/groups";
import { Empty } from "../../ui/panel";
import { Status } from "../../ui/status";
import { Table } from "../../ui/table";
import { Intro, Loaded } from "./admin";

const of = (used: string | undefined, limit: string | undefined, show: (value: number) => string) => (limit === undefined ? show(amount(used)) : `${show(amount(used))} of ${show(amount(limit))}`);

export function ProjectsPage() {
  const projects = useProjects();
  const [creating, setCreating] = useState(false);
  const add = (
    <Button intent="primary" onClick={() => setCreating(true)}>
      <Plus aria-hidden />
      Create project
    </Button>
  );
  return (
    <>
      <Intro title="Projects" action={!!projects.data?.length && add}>
        A project gives groups of people their roles, and limits what their databases use together.
      </Intro>
      <Loaded query={projects}>
        {(all) =>
          all.length === 0 ? (
            <Empty title="No projects yet" action={add}>
              Databases live in projects.
            </Empty>
          ) : (
            <Table label="Projects" head={["Name", "Status", "Object store", ">CPU", ">Memory", ">Storage", ">Databases"]}>
              {all.map((project) => (
                <Row key={project.name} project={project} />
              ))}
            </Table>
          )
        }
      </Loaded>
      <FormDialog open={creating} onClose={() => setCreating(false)} title="Create a project">
        <Create />
      </FormDialog>
    </>
  );
}

function Row({ project: { name, status, objectStore, used, quota } }: { project: Project }) {
  const shown = thingStatus(status);
  return (
    <tr className="tabular-nums">
      <th scope="row" className="font-medium">
        <Link to={`/projects/${name}/settings`} className="rounded-sm underline-offset-4 hover:text-primary hover:underline">
          {name}
        </Link>
      </th>
      <td>
        <Status {...shown} />
        {shown.why && <p className="mt-1 max-w-sm min-w-56 text-xs text-pretty text-muted-foreground">{shown.why}</p>}
      </td>
      <td>{objectStore || <span className="text-muted-foreground">None, so no databases</span>}</td>
      <td className="text-right whitespace-nowrap">{of(used.cpu, quota.cpu, cpus)}</td>
      <td className="text-right whitespace-nowrap">{of(used.memory, quota.memory, bytes)}</td>
      <td className="text-right whitespace-nowrap">{of(used.storage, quota.storage, bytes)}</td>
      <td className="text-right whitespace-nowrap">{of(String(used.databases ?? 0), quota.databases?.toString(), String)}</td>
    </tr>
  );
}

function Create() {
  const create = useCreateProject();
  const stores = useStores();
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [chosen, setChosen] = useState<string>();
  const [groups, setGroups] = useState<Groups>({});
  const objectStore = chosen ?? (stores.data?.length === 1 ? stores.data[0]?.name : "") ?? "";
  const { error } = create;
  return (
    <Form
      action="Create project"
      doing="Creating"
      cancel={<Cancel />}
      busy={create.isPending}
      ready={!!name}
      error={error}
      fields={["name", "objectStore"]}
      onSubmit={() => create.mutate({ name, groups, objectStore }, { onSuccess: () => void navigate(`/projects/${name}/settings`) })}
    >
      <Field label="Name" hint="Lowercase letters, digits and dashes. It cannot be changed." error={said(error, "name")}>
        <Input value={name} onValueChange={(next) => setName(next.trim())} maxLength={40} />
      </Field>
      <Field label="Object store" hint="Where the backups of its databases go." error={said(error, "objectStore")}>
        <Choice value={objectStore} onChange={setChosen} options={(stores.data ?? []).map((s) => ({ value: s.name, label: s.name }))} />
      </Field>
      <GroupFields groups={groups} onChange={setGroups} />
    </Form>
  );
}
