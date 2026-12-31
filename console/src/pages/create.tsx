import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { toast } from "sonner";
import { type Preset, type Project, said, saidOther } from "../api/client";
import { useCatalog, useCreateDatabase, useMe, usePresets, useProjects } from "../api/queries";
import { amount, bytes, cpus } from "../lib/quantity";
import { capital } from "../lib/words";
import { Button } from "../ui/button";
import { Cards } from "../ui/cards";
import { Choice, Field, Input } from "../ui/field";
import { Empty, PageHeader, Panel } from "../ui/panel";
import { Problem } from "../ui/problem";

const flavors = [
  { value: "standard", label: "Standard", about: "Postgres as it comes. Extensions can be added later." },
  { value: "vector", label: "Vector", about: "With the vector extension, and memory settings for searching embeddings." },
];
const shapes = [
  { value: "single", label: "Single", about: "One instance. It is away for a while when its node fails or it is upgraded." },
  { value: "highly-available", label: "Highly available", about: "Two instances. The second takes over within seconds. It counts twice in the quota." },
];

/** Asks the seven things a database needs. Everything else has a default that can be changed later. */
export function CreatePage() {
  const projects = useProjects();
  const presets = usePresets();
  const catalog = useCatalog();
  const { data: me } = useMe();
  const error = projects.error ?? presets.error ?? catalog.error;
  if (error && !(projects.data && presets.data && catalog.data)) return <Problem error={error} retry={() => void Promise.all([projects.refetch(), presets.refetch(), catalog.refetch()])} />;
  if (!projects.data || !presets.data || !catalog.data) return <div role="status" aria-label="Loading" />;

  const mine = projects.data.filter(({ role }) => role !== "viewer");
  if (mine.length === 0) {
    return (
      <Empty title="You cannot create databases yet">
        <title>Create a database · Isotope</title>
        That takes the role member or owner in a project. An owner of a project can give it to one of your Catalyst groups.
      </Empty>
    );
  }
  const missing = [
    catalog.data.versions.length === 0 && "No Postgres version is published.",
    presets.data.length === 0 && "There are no compute sizes.",
    mine.every((p) => !p.objectStore) && "No project of yours has an object store for its backups.",
  ].filter((line) => line !== false);
  if (missing.length > 0) {
    return (
      <Empty title="Isotope is not set up for databases yet">
        <title>Create a database · Isotope</title>
        <ul className="mb-2">
          {missing.map((line) => (
            <li key={line}>{line}</li>
          ))}
        </ul>
        {!me?.administrator && "A platform administrator can set this up."}
      </Empty>
    );
  }
  return <Form projects={mine} presets={presets.data} versions={catalog.data.versions.map(({ major, version }) => ({ value: major, label: `Postgres ${major}`, about: version }))} />;
}

const bySize = (a: Preset, b: Preset) => amount(a.memory) - amount(b.memory) || amount(a.cpu) - amount(b.cpu);

function Form({ projects, presets, versions }: { projects: Project[]; presets: Preset[]; versions: { value: string; label: string; about: string }[] }) {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const create = useCreateDatabase();
  const asked = projects.find(({ name }) => name === params.get("project"));
  const [projectName, setProject] = useState((asked ?? (projects.length === 1 ? projects[0] : undefined))?.name ?? "");
  const [name, setName] = useState("");
  const [flavor, setFlavor] = useState("standard");
  const [presetName, setPreset] = useState(presets.toSorted(bySize)[0]?.name ?? "");
  const [storage, setStorage] = useState("10");
  const [shape, setShape] = useState("single");
  const [version, setVersion] = useState(versions.toSorted((a, b) => Number(a.value) - Number(b.value)).at(-1)?.value ?? "");
  const project = projects.find((p) => p.name === projectName);
  const preset = presets.find((p) => p.name === presetName);
  const { error, isPending } = create;

  return (
    <div className="mx-auto max-w-2xl">
      <PageHeader title="Create a database">Everything else has a default, and can be changed later.</PageHeader>
      <Panel className="p-6">
        <form
          noValidate
          className="flex flex-col gap-6"
          onSubmit={(event) => {
            event.preventDefault();
            if (isPending) return;
            create.mutate(
              { project: projectName, name, flavor: flavor as "standard", preset: presetName, storage: `${storage}Gi`, shape: shape as "single", postgres: { version } },
              {
                onSuccess: (db) => {
                  toast.success(`${db.name} is being created`);
                  void navigate(`/projects/${db.project}/databases/${db.name}`);
                },
              },
            );
          }}
        >
          <div className="grid gap-6 sm:grid-cols-2">
            <Field label="Project" hint={project && !project.objectStore ? "This project has no object store for backups, so it cannot have databases yet." : undefined}>
              <Choice value={projectName} onChange={setProject} options={projects.map((p) => ({ value: p.name, label: p.name }))} />
            </Field>
            <Field label="Name" hint="Lowercase letters, digits and dashes. It cannot be changed." error={said(error, "name")}>
              <Input value={name} onValueChange={setName} maxLength={40} />
            </Field>
          </div>
          <Cards label="Flavor" options={flavors} value={flavor} onChange={setFlavor} />
          <Cards label="Shape" options={shapes} value={shape} onChange={setShape} />
          <div className="grid gap-6 sm:grid-cols-3">
            <Field label="Size" error={said(error, "preset")}>
              <Choice value={presetName} onChange={setPreset} options={presets.toSorted(bySize).map((p) => ({ value: p.name, label: capital(p.name), about: `${cpus(amount(p.cpu))}, ${bytes(amount(p.memory))}` }))} />
            </Field>
            <Field label="Storage in GiB" hint="It can grow, and never shrink." error={said(error, "storage")}>
              <Input inputMode="numeric" value={storage} onValueChange={setStorage} className="tabular-nums" />
            </Field>
            <Field label="Version" error={said(error, "postgres.version")}>
              <Choice value={version} onChange={setVersion} options={versions} />
            </Field>
          </div>
          {project && preset && <Quota project={project} preset={preset} storage={amount(`${storage}Gi`)} instances={shape === "single" ? 1 : 2} />}
          <Refused>{saidOther(error, "name", "preset", "storage", "postgres.version")}</Refused>
          <div className="flex justify-end gap-2">
            <Button type="submit" intent="primary" disabled={!projectName || !name || !storage || isPending}>
              {isPending ? "Creating" : "Create database"}
            </Button>
          </div>
        </form>
      </Panel>
    </div>
  );
}

/** Why something was refused, when it is not about one field. */
export function Refused({ children }: { children?: string }) {
  if (!children) return null;
  return (
    <p role="alert" className="rounded-md border border-destructive px-3 py-2 text-sm text-pretty">
      {children}
    </p>
  );
}

/** What this database takes, and what the project has left for it. */
function Quota({ project: { quota, used }, preset, storage, instances }: { project: Project; preset: Preset; storage: number; instances: number }) {
  const rows = [
    { name: "CPU", takes: amount(preset.cpu) * instances, limit: quota.cpu, used: used.cpu, show: cpus },
    { name: "Memory", takes: amount(preset.memory) * instances, limit: quota.memory, used: used.memory, show: bytes },
    { name: "Storage", takes: storage * instances, limit: quota.storage, used: used.storage, show: bytes },
    { name: "Databases", takes: 1, limit: quota.databases?.toString(), used: used.databases?.toString(), show: String },
  ];
  return (
    <table className="w-full text-sm">
      <caption className="mb-2 text-left font-medium">Quota of the project</caption>
      <thead className="text-muted-foreground">
        <tr className="border-b [&>th]:py-2 [&>th]:font-normal">
          <td />
          <th scope="col" className="text-right">
            This database
          </th>
          <th scope="col" className="text-right">
            Left
          </th>
          <th scope="col" className="text-right">
            Limit
          </th>
        </tr>
      </thead>
      <tbody className="tabular-nums">
        {rows.map(({ name, takes, limit, used, show }) => {
          const left = limit === undefined ? Infinity : Math.max(0, amount(limit) - amount(used));
          const over = takes > left;
          return (
            <tr key={name} className="border-b last:border-0 [&>*]:py-2">
              <th scope="row" className="text-left font-normal">
                {name}
              </th>
              <td className="text-right">{Number.isNaN(takes) ? "" : show(takes)}</td>
              <td className={over ? "text-right font-medium text-destructive" : "text-right"}>
                {limit === undefined ? "No limit" : show(left)}
                {over && <span className="sr-only">, which is not enough</span>}
              </td>
              <td className="text-right text-muted-foreground">{limit === undefined ? "" : show(amount(limit))}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
