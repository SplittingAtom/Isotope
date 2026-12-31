import type { Quota } from "../api/client";
import { Field, Input } from "./field";

const fields = [
  { key: "cpu", label: "CPU", hint: "Of all running instances together, such as 8." },
  { key: "memory", label: "Memory", hint: "Of all running instances together, such as 16Gi." },
  { key: "storage", label: "Storage", hint: "Of all instances together, such as 200Gi." },
] as const;

/** The four limits of a project. An empty one is what otherwise says. */
export function QuotaFields({ quota, onChange, otherwise, error, disabled }: { quota: Quota; onChange: (quota: Quota) => void; otherwise?: Quota; error: (field: string) => string | undefined; disabled?: boolean }) {
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      {fields.map(({ key, label, hint }) => (
        <Field key={key} label={label} hint={hint} error={error(key)}>
          <Input value={quota[key] ?? ""} placeholder={otherwise?.[key]} disabled={disabled} onValueChange={(next) => onChange({ ...quota, [key]: next.trim() || undefined })} />
        </Field>
      ))}
      <Field label="Databases" hint="How many there can be." error={error("databases")}>
        <Input
          inputMode="numeric"
          value={quota.databases?.toString() ?? ""}
          placeholder={otherwise?.databases?.toString()}
          disabled={disabled}
          onValueChange={(next) => {
            const digits = next.replace(/\D/g, "");
            onChange({ ...quota, databases: digits ? Number(digits) : undefined });
          }}
        />
      </Field>
    </div>
  );
}
