import { Plus } from "lucide-react";
import { useState } from "react";
import { useDeletePreset, useSavePreset } from "../../api/admin";
import { type Preset, type PresetSize, said } from "../../api/client";
import { usePresets } from "../../api/queries";
import { amount, bytes, cpus } from "../../lib/quantity";
import { suggested } from "../../lib/presets";
import { capital } from "../../lib/words";
import { Button } from "../../ui/button";
import { Confirm } from "../../ui/dialog";
import { Field, Input } from "../../ui/field";
import { Cancel, Form, FormDialog } from "../../ui/form";
import { Actions, Table } from "../../ui/table";
import { Intro, Loaded } from "./admin";

export function SizesPage() {
  const presets = usePresets();
  const [editing, setEditing] = useState<Preset | "new">();
  const [removing, setRemoving] = useState("");
  const remove = useDeletePreset();
  const close = () => setEditing(undefined);
  return (
    <>
      <Intro
        title="Sizes"
        action={
          <Button onClick={() => setEditing("new")}>
            <Plus aria-hidden />
            Add size
          </Button>
        }
      >
        The processors and memory that one instance of a database gets, with the Postgres settings that go with them.
      </Intro>
      <Loaded query={presets}>
        {(all) => (
          <Table label="Sizes" head={["Name", ">CPU", ">Memory", ">Shared buffers", ">Connections", "(Actions)"]}>
            {all
              .toSorted((a, b) => amount(a.memory) - amount(b.memory) || amount(a.cpu) - amount(b.cpu))
              .map((preset) => (
                <tr key={preset.name} className="tabular-nums">
                  <th scope="row" className="font-medium">
                    {capital(preset.name)}
                  </th>
                  <td className="text-right">{cpus(amount(preset.cpu))}</td>
                  <td className="text-right">{bytes(amount(preset.memory))}</td>
                  <td className="text-right">{bytes(amount(preset.postgres.sharedBuffers))}</td>
                  <td className="text-right">{preset.postgres.maxConnections}</td>
                  <Actions>
                    <Button intent="quiet" aria-label={`Edit ${preset.name}`} onClick={() => setEditing(preset)}>
                      Edit
                    </Button>
                    <Button intent="quiet" aria-label={`Remove ${preset.name}`} onClick={() => setRemoving(preset.name)}>
                      Remove
                    </Button>
                  </Actions>
                </tr>
              ))}
          </Table>
        )}
      </Loaded>
      <FormDialog
        open={!!editing}
        onClose={close}
        title={editing === "new" ? "Add a size" : `Edit ${editing?.name}`}
        about={editing === "new" ? undefined : "Saving a change restarts every database of this size."}
      >
        {editing && <Size preset={editing === "new" ? undefined : editing} taken={presets.data?.map(({ name }) => name) ?? []} done={close} />}
      </FormDialog>
      <Confirm
        open={!!removing}
        onClose={() => {
          setRemoving("");
          remove.reset();
        }}
        title={`Remove ${removing}?`}
        action="Remove size"
        destructive
        busy={remove.isPending}
        error={remove.error?.message}
        onConfirm={() => remove.mutate(removing, { onSuccess: () => setRemoving("") })}
      >
        It can be removed only when no database has this size.
      </Confirm>
    </>
  );
}

const settings = [
  { key: "sharedBuffers", label: "Shared buffers" },
  { key: "effectiveCacheSize", label: "Effective cache size" },
  { key: "workMem", label: "Work memory" },
  { key: "maintenanceWorkMem", label: "Maintenance work memory" },
] as const;

function Size({ preset, taken, done }: { preset?: Preset; taken: string[]; done: () => void }) {
  const save = useSavePreset();
  const [name, setName] = useState(preset?.name ?? "");
  const [cpu, setCpu] = useState(preset?.cpu ?? "");
  const [memory, setMemory] = useState(preset?.memory ?? "");
  // What was not typed follows the memory.
  const [typed, setTyped] = useState<Partial<PresetSize["postgres"]>>(preset?.postgres ?? {});
  const postgres = { ...suggested(memory), ...typed };
  const exists = !preset && taken.includes(name);
  const { error } = save;
  return (
    <Form
      action={preset ? "Save and restart databases" : "Add size"}
      doing="Saving"
      cancel={<Cancel />}
      busy={save.isPending}
      ready={!!(name && cpu && memory) && !exists}
      error={error}
      fields={["cpu", "memory", ...settings.map(({ key }) => `postgres.${key}`), "postgres.maxConnections"]}
      onSubmit={() => save.mutate({ name, size: { cpu, memory, postgres } }, { onSuccess: done })}
    >
      <div className="grid gap-4 sm:grid-cols-3">
        <Field label="Name" error={exists ? "There is a size with this name." : undefined}>
          <Input value={name} onValueChange={(next) => setName(next.trim())} disabled={!!preset} />
        </Field>
        <Field label="CPU" hint="Such as 2 or 500m." error={said(error, "cpu")}>
          <Input value={cpu} onValueChange={(next) => setCpu(next.trim())} />
        </Field>
        <Field label="Memory" hint="Such as 8Gi." error={said(error, "memory")}>
          <Input value={memory} onValueChange={(next) => setMemory(next.trim())} />
        </Field>
      </div>
      <fieldset className="space-y-4">
        <legend className="text-sm font-medium">Postgres settings</legend>
        <p className="text-xs text-muted-foreground">They follow the memory until you change them.</p>
        <div className="grid gap-4 sm:grid-cols-2">
          {settings.map(({ key, label }) => (
            <Field key={key} label={label} error={said(error, `postgres.${key}`)}>
              <Input value={postgres[key]} onValueChange={(next) => setTyped({ ...typed, [key]: next.trim() })} />
            </Field>
          ))}
          <Field label="Connections" error={said(error, "postgres.maxConnections")}>
            <Input inputMode="numeric" value={String(postgres.maxConnections || "")} onValueChange={(next) => setTyped({ ...typed, maxConnections: Number(next.replace(/\D/g, "")) })} />
          </Field>
        </div>
      </fieldset>
    </Form>
  );
}
