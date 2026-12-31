import { Plus } from "lucide-react";
import { useState } from "react";
import { useParameters, useSaveParameters } from "../../api/admin";
import type { Parameter } from "../../api/client";
import { Button } from "../../ui/button";
import { Confirm } from "../../ui/dialog";
import { Choice, Field, Input, Lines, Switch } from "../../ui/field";
import { Cancel, Form, FormDialog } from "../../ui/form";
import { Actions, Table } from "../../ui/table";
import { Intro, Loaded } from "./admin";

const types = { boolean: "On or off", integer: "Whole number", real: "Number", enum: "One of a list", duration: "Duration", size: "Amount of memory" };

/** What a parameter takes, in words. */
function takes({ type, min, max, values }: Parameter) {
  if (type === "enum") return values?.join(", ");
  if (min && max) return `${types[type]}, ${min} to ${max}`;
  if (min) return `${types[type]}, at least ${min}`;
  if (max) return `${types[type]}, at most ${max}`;
  return types[type];
}

export function ParametersPage() {
  const parameters = useParameters();
  const [editing, setEditing] = useState<Parameter | "new">();
  const [removing, setRemoving] = useState("");
  const save = useSaveParameters();
  const close = () => setEditing(undefined);
  return (
    <>
      <Intro
        title="Parameters"
        action={
          <Button onClick={() => setEditing("new")} disabled={!parameters.data}>
            <Plus aria-hidden />
            Allow another parameter
          </Button>
        }
      >
        The settings of Postgres that people can change on their databases, and how far. Any other is refused. What a database has already stays as it is.
      </Intro>
      <Loaded query={parameters}>
        {(all) => (
          <>
            <Table label="Parameters" head={["Name", "Takes", "A change", "(Actions)"]}>
              {all
                .toSorted((a, b) => a.name.localeCompare(b.name))
                .map((parameter) => (
                  <tr key={parameter.name}>
                    <th scope="row" className="font-medium">
                      {parameter.name}
                    </th>
                    <td className="max-w-md">{takes(parameter)}</td>
                    <td className="whitespace-nowrap">{parameter.restartRequired ? "Restarts the database" : "Applies at once"}</td>
                    <Actions>
                      <Button intent="quiet" aria-label={`Edit ${parameter.name}`} onClick={() => setEditing(parameter)}>
                        Edit
                      </Button>
                      <Button intent="quiet" aria-label={`Withdraw ${parameter.name}`} onClick={() => setRemoving(parameter.name)}>
                        Withdraw
                      </Button>
                    </Actions>
                  </tr>
                ))}
            </Table>
            <FormDialog
              open={!!editing}
              onClose={close}
              title={editing === "new" ? "Allow another parameter" : "Edit a parameter"}
              about="Isotope refuses those that backups, failover or upgrades depend on."
            >
              {editing && <Rule all={all} rule={editing === "new" ? undefined : editing} done={close} />}
            </FormDialog>
            <Confirm
              open={!!removing}
              onClose={() => {
                setRemoving("");
                save.reset();
              }}
              title={`Withdraw ${removing}?`}
              action="Withdraw parameter"
              busy={save.isPending}
              error={save.error?.message}
              onConfirm={() =>
                save.mutate(
                  all.filter(({ name }) => name !== removing),
                  { onSuccess: () => setRemoving("") },
                )
              }
            >
              Databases that set it keep their value. Nobody can set it to another.
            </Confirm>
          </>
        )}
      </Loaded>
    </>
  );
}

function Rule({ all, rule, done }: { all: Parameter[]; rule?: Parameter; done: () => void }) {
  const save = useSaveParameters();
  const [name, setName] = useState(rule?.name ?? "");
  const [type, setType] = useState<Parameter["type"]>(rule?.type ?? "integer");
  const [min, setMin] = useState(rule?.min ?? "");
  const [max, setMax] = useState(rule?.max ?? "");
  const [values, setValues] = useState(rule?.values?.join("\n") ?? "");
  const [restart, setRestart] = useState(rule?.restartRequired ?? false);
  const taken = !rule && all.some((r) => r.name === name);
  const bounded = type !== "enum" && type !== "boolean";
  const wanted: Parameter = { name, type, restartRequired: restart };
  if (bounded && min) wanted.min = min;
  if (bounded && max) wanted.max = max;
  if (type === "enum") wanted.values = values.split("\n").map((v) => v.trim()).filter(Boolean);
  return (
    <Form
      action={rule ? "Save" : "Allow parameter"}
      doing="Saving"
      cancel={<Cancel />}
      busy={save.isPending}
      ready={!!name && !taken && (type !== "enum" || !!wanted.values?.length)}
      error={save.error}
      onSubmit={() => save.mutate([...all.filter((r) => r.name !== name), wanted], { onSuccess: done })}
    >
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Name" error={taken ? "It is on the list already. Edit it instead." : undefined}>
          <Input value={name} onValueChange={(next) => setName(next.trim())} disabled={!!rule} />
        </Field>
        <Field label="Takes">
          <Choice value={type} onChange={(next) => setType(next as Parameter["type"])} options={Object.entries(types).map(([value, label]) => ({ value, label }))} />
        </Field>
      </div>
      {bounded && (
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="At least, optional" hint="Written as Postgres takes it, such as 30s or 64MB.">
            <Input value={min} onValueChange={(next) => setMin(next.trim())} />
          </Field>
          <Field label="At most, optional">
            <Input value={max} onValueChange={(next) => setMax(next.trim())} />
          </Field>
        </div>
      )}
      {type === "enum" && <Lines label="Choices" hint="One on each line." value={values} onChange={setValues} rows={4} />}
      <Switch label="A change restarts the database" checked={restart} onChange={setRestart} />
    </Form>
  );
}
