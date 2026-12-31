import { useState } from "react";
import { useParameters } from "../../api/admin";
import type { Database, Parameter } from "../../api/client";
import { takes } from "../../lib/parameters";
import { Choice, Field, Input } from "../../ui/field";
import { Problem } from "../../ui/problem";
import { useThis } from "./database";
import { Setting, WhoMayChange } from "./setting";

export function ParametersPage() {
  const db = useThis();
  const { data, error, refetch } = useParameters();
  if (error && !data) return <Problem error={error} retry={() => void refetch()} />;
  if (!data) return <div role="status" aria-label="Loading" />;
  const saved = db.postgres.parameters ?? {};
  return (
    <div className="max-w-4xl space-y-6">
      <title>{`Parameters of ${db.name} · Isotope`}</title>
      <WhoMayChange db={db} />
      <Parameters key={JSON.stringify(saved)} db={db} allowed={data} saved={saved} />
    </div>
  );
}

const nothing = "default";

function Parameters({ db, allowed, saved }: { db: Database; allowed: Parameter[]; saved: Record<string, string> }) {
  const [values, setValues] = useState(saved);
  const [find, setFind] = useState("");
  // One that was withdrawn since stays until it is taken off.
  const known = new Set(allowed.map(({ name }) => name));
  const all = [...allowed, ...Object.keys(saved).filter((name) => !known.has(name)).map((name): Parameter => ({ name, type: "enum", values: [saved[name] ?? ""] }))].toSorted((a, b) => Number(b.name in saved) - Number(a.name in saved) || a.name.localeCompare(b.name));
  const wanted = Object.fromEntries(Object.entries(values).filter(([, value]) => value.trim() !== ""));
  const changed = all.filter(({ name }) => (wanted[name] ?? "") !== (saved[name] ?? ""));
  const shown = all.filter(({ name }) => name.includes(find.trim().toLowerCase()));
  return (
    <Setting
      db={db}
      title="Parameters"
      long
      about="Settings of Postgres that differ from the default. A field that is empty has the default. Those that are set come first."
      change={changed.length > 0 ? { postgres: { parameters: wanted } } : undefined}
      action={changed.length > 1 ? `Save ${changed.length} changes` : "Save"}
    >
      {(_, disabled) => (
        <>
          <input
            type="search"
            aria-label="Find a parameter"
            placeholder="Find a parameter"
            value={find}
            onChange={(event) => setFind(event.target.value)}
            className="h-9 w-full max-w-xs rounded-md border border-input bg-card px-3 text-sm placeholder:text-muted-foreground"
          />
          {shown.length === 0 && <p className="text-sm text-muted-foreground">Nothing that can be set has that name.</p>}
          <div className="grid gap-x-8 gap-y-5 sm:grid-cols-2">
            {shown.map((parameter) => {
              const { name, type } = parameter;
              const set = (value: string) => setValues({ ...values, [name]: value });
              const options = type === "boolean" ? ["on", "off"] : type === "enum" ? parameter.values : undefined;
              return (
                <Field key={name} label={name} hint={`${known.has(name) ? takes(parameter) : "It can no longer be set, only taken off"}. ${parameter.restartRequired ? "Restarts the database." : "Applies at once."}`}>
                  {options ? (
                    <Choice value={values[name] || nothing} onChange={(value) => set(value === nothing ? "" : value)} disabled={disabled} options={[{ value: nothing, label: "Default" }, ...options.map((value) => ({ value, label: value }))]} />
                  ) : (
                    <Input value={values[name] ?? ""} onValueChange={set} placeholder="Default" disabled={disabled} className="tabular-nums" />
                  )}
                </Field>
              );
            })}
          </div>
        </>
      )}
    </Setting>
  );
}
