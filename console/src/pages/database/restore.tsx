import { useState } from "react";
import { type Backup, said } from "../../api/client";
import { useRestore } from "../../api/recovery";
import { clock, fromInput, toInput } from "../../lib/moment";
import { at } from "../../lib/words";
import { Cards } from "../../ui/cards";
import { Choice, Field, Input } from "../../ui/field";
import { Cancel, Form, FormDialog } from "../../ui/form";

/** What a new database can be made from. */
export interface Source {
  project: string;
  /** What the API calls it: a database, or one that was deleted or upgraded. */
  database: string;
  title: string;
  /** Whether it runs now, so that there is a latest state that still changes. */
  runs: boolean;
  earliest?: string;
  latest?: string;
  /** Its named backups. */
  backups: Backup[];
  /** The one that was asked for. */
  backup?: string;
}

/** Makes a new database from another, as it is or as it was. */
export function RestoreDialog({ source, onClose }: { source?: Source; onClose: () => void }) {
  return (
    <FormDialog open={!!source} onClose={onClose} title={source?.title ?? ""} about="This makes a new database. The one it is made from is not touched, and the new one counts in the project's quota.">
      {source && <Restoring source={source} done={onClose} />}
    </FormDialog>
  );
}

function Restoring({ source, done }: { source: Source; done: () => void }) {
  const restore = useRestore(source.project);
  const [from, setFrom] = useState(source.backup ? "backup" : "latest");
  const [name, setName] = useState("");
  const [when, setWhen] = useState(source.latest ? toInput(source.latest) : "");
  const [backup, setBackup] = useState(source.backup ?? source.backups[0]?.name ?? "");
  const { error } = restore;
  const point = fromInput(when);
  const options = [
    { value: "latest", label: "The latest state", about: source.runs ? "As it is now" : source.latest ? `As it was on ${at(source.latest)}` : "The last there is" },
    ...(source.earliest ? [{ value: "time", label: "A point in time", about: `From ${at(source.earliest)} to ${source.runs || !source.latest ? "now" : at(source.latest)}` }] : []),
    ...(source.backups.length > 0 ? [{ value: "backup", label: "A named backup", about: "As it was when that was taken" }] : []),
  ];
  return (
    <Form
      action="Make the database"
      doing="Asking"
      cancel={<Cancel />}
      busy={restore.isPending}
      ready={!!name && (from !== "time" || !!point) && (from !== "backup" || !!backup)}
      error={error}
      fields={["name", ...(from === "time" ? ["pointInTime"] : []), ...(from === "backup" ? ["backup"] : [])]}
      onSubmit={() => restore.mutate({ name, database: source.database, ...(from === "time" ? { pointInTime: point } : {}), ...(from === "backup" ? { backup } : {}) }, { onSuccess: done })}
    >
      <Field label="Name of the new database" error={said(error, "name")}>
        <Input value={name} onValueChange={(next) => setName(next.trim())} />
      </Field>
      <Cards label="Made from" value={from} onChange={setFrom} options={options} />
      {from === "time" && (
        <Field label="Point in time" hint={`To the second, on your clock (${clock()}). Everything written after it is left out.`} error={said(error, "pointInTime")} className="max-w-xs">
          <Input type="datetime-local" step={1} min={source.earliest && toInput(source.earliest)} value={when} onValueChange={setWhen} className="tabular-nums" />
        </Field>
      )}
      {from === "backup" && (
        <Field label="Backup" error={said(error, "backup")}>
          <Choice value={backup} onChange={setBackup} options={source.backups.map((b) => ({ value: b.name, label: b.name, about: b.completedAt && at(b.completedAt) }))} />
        </Field>
      )}
    </Form>
  );
}
