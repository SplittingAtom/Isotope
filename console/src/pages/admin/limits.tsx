import { useState } from "react";
import { useLimits, useSaveLimits } from "../../api/admin";
import { type Limits, type Quota, said } from "../../api/client";
import { Field, Input } from "../../ui/field";
import { Form } from "../../ui/form";
import { Panel } from "../../ui/panel";
import { QuotaFields } from "../../ui/quota";
import { Intro, Loaded } from "./admin";

const groups = [
  {
    title: "Backups and upgrades",
    fields: [
      { key: "maxRetentionDays", label: "Longest that backups are kept, in days", hint: "Databases that keep them longer already go on doing so." },
      { key: "maxUpgradeDeferralDays", label: "Longest that a minor upgrade can be put off, in days", hint: undefined },
    ],
  },
  {
    title: "Credentials of people",
    fields: [
      { key: "credentialHours", label: "Usual life, in hours", hint: "For whoever does not ask for another." },
      { key: "maxCredentialHours", label: "Longest life, in hours", hint: undefined },
    ],
  },
  {
    title: "SQL that people and agents run through Isotope",
    fields: [
      { key: "sqlMaxRows", label: "Most rows that a statement returns", hint: "At most 10000." },
      { key: "sqlTimeoutSeconds", label: "Longest that a statement may take, in seconds", hint: "At most 300." },
    ],
  },
  {
    title: "Records",
    fields: [
      { key: "keepAuditDays", label: "Audit entries are kept, in days", hint: "Lowering this removes older entries within the hour, for good." },
      { key: "keepOperationsDays", label: "Finished operations are kept, in days", hint: "Lowering this removes older operations within the hour, for good." },
      { key: "keepStatementsDays", label: "The record of SQL that people and agents ran is kept, in days", hint: "Lowering this removes older statements within the hour, for good." },
    ],
  },
] as const;
type Key = (typeof groups)[number]["fields"][number]["key"];
const keys: Key[] = groups.flatMap(({ fields }) => fields.map(({ key }) => key));

export function LimitsPage() {
  const limits = useLimits();
  return (
    <>
      <Intro title="Limits">They hold for every project. A field that is empty is as Isotope was installed with, which is shown in grey.</Intro>
      {/* It starts again from what is saved when that changes. */}
      <Loaded query={limits}>{({ own, inForce }) => <Edit key={JSON.stringify(own)} own={own} inForce={inForce} />}</Loaded>
    </>
  );
}

function Edit({ own, inForce }: { own: Limits; inForce: Limits }) {
  const save = useSaveLimits();
  const [quota, setQuota] = useState<Quota>(own.defaultQuota ?? {});
  const [typed, setTyped] = useState(Object.fromEntries(keys.map((key) => [key, own[key]?.toString() ?? ""])) as Record<Key, string>);
  const wanted: Limits = { defaultQuota: quota };
  for (const key of keys) if (typed[key]) wanted[key] = Number(typed[key]);
  const { error } = save;
  const quotaFields = ["cpu", "memory", "storage", "databases"].map((name) => `defaultQuota.${name}`);
  return (
    <div className="max-w-3xl">
      <Form
        action="Save limits"
        doing="Saving"
        busy={save.isPending}
        error={error}
        fields={[...keys, ...quotaFields]}
        onSubmit={() => save.mutate(wanted)}
      >
        <Panel className="p-5" aria-label="Quota of a project">
          <h3 className="font-display font-medium">Quota of a project that has none of its own</h3>
          <div className="mt-4">
            <QuotaFields quota={quota} onChange={setQuota} otherwise={inForce.defaultQuota} error={(name) => said(error, `defaultQuota.${name}`)} />
          </div>
        </Panel>
        {groups.map(({ title, fields }) => (
          <Panel key={title} className="p-5" aria-label={title}>
            <h3 className="font-display font-medium">{title}</h3>
            <div className="mt-4 grid gap-4 sm:grid-cols-2">
              {fields.map(({ key, label, hint }) => (
                <Field key={key} label={label} hint={hint} error={said(error, key)}>
                  <Input
                    inputMode="numeric"
                    className="tabular-nums"
                    placeholder={inForce[key]?.toString()}
                    value={typed[key]}
                    onValueChange={(next) => setTyped({ ...typed, [key]: next.replace(/\D/g, "") })}
                  />
                </Field>
              ))}
            </div>
          </Panel>
        ))}
      </Form>
    </div>
  );
}
