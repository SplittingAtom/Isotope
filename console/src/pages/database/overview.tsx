import { Copy } from "lucide-react";
import type { ReactNode } from "react";
import { toast } from "sonner";
import type { Database } from "../../api/client";
import { isBusy, useOperation, usePresets } from "../../api/queries";
import { amount, bytes, cpus } from "../../lib/quantity";
import { databaseStatus, operationStatus } from "../../lib/status";
import { at, capital, operations, shapes } from "../../lib/words";
import { Button } from "../../ui/button";
import { Panel } from "../../ui/panel";
import { Status } from "../../ui/status";
import { useThis } from "./database";

export function OverviewPage() {
  const db = useThis();
  const { why } = databaseStatus(db);
  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <title>{`${db.name} · Isotope`}</title>
      {why && !isBusy(db) && <p className="rounded-lg border bg-card px-4 py-3 text-sm lg:col-span-2">{why}</p>}
      {db.operation && <LastOperation db={db} />}
      <Section title="Endpoints" about="Inside the cluster. They never change.">
        {db.endpoints ? (
          <dl className="space-y-4">
            <Address label="Pooled" about="For applications" address={db.endpoints.pooled} />
            <Address label="Direct" about="For migrations and tools that need a session of their own" address={db.endpoints.direct} />
            {db.endpoints.readOnly && <Address label="Read only" about="The replicas" address={db.endpoints.readOnly} />}
          </dl>
        ) : (
          <p className="text-sm text-muted-foreground">They are here once the database has been created.</p>
        )}
      </Section>
      <Sizes db={db} />
      <Section title="Recoverable window" about="The database can be restored to any moment in it.">
        <Recovery db={db} />
      </Section>
    </div>
  );
}

function Section({ title, about, children }: { title: string; about?: string; children: ReactNode }) {
  return (
    <Panel className="p-5" aria-label={title}>
      <h2 className="font-display text-lg font-medium">{title}</h2>
      {about && <p className="text-sm text-muted-foreground">{about}</p>}
      <div className="mt-4">{children}</div>
    </Panel>
  );
}

function Address({ label, about, address }: { label: string; about: string; address: string }) {
  return (
    <div>
      <dt className="text-sm">
        {label} <span className="text-muted-foreground">· {about}</span>
      </dt>
      <dd className="mt-1 flex items-center gap-1">
        <code className="min-w-0 flex-1 rounded-md bg-muted px-2.5 py-2 font-mono text-xs break-all">{address}</code>
        <Button
          intent="quiet"
          size="icon"
          aria-label={`Copy the ${label.toLowerCase()} address`}
          onClick={() =>
            navigator.clipboard.writeText(address).then(
              () => toast.success("Copied"),
              () => toast.error("The browser did not allow copying"),
            )
          }
        >
          <Copy aria-hidden />
        </Button>
      </dd>
    </div>
  );
}

function Facts({ facts }: { facts: [string, ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm">
      {facts.map(([name, value]) => (
        <div key={name} className="contents">
          <dt className="text-muted-foreground">{name}</dt>
          <dd className="tabular-nums">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

function Sizes({ db }: { db: Database }) {
  const preset = usePresets().data?.find(({ name }) => name === db.preset);
  return (
    <Section title="Shape and size">
      <Facts
        facts={[
          ["Shape", shapes[db.shape] ?? db.shape],
          ...(db.readReplicas > 0 ? [["Read replicas", db.readReplicas] as [string, ReactNode]] : []),
          ["Instances", `${db.readyInstances} of ${db.instances} ready`],
          ["Size", preset ? `${capital(db.preset)}: ${cpus(amount(preset.cpu))}, ${bytes(amount(preset.memory))} each` : capital(db.preset)],
          ["Storage", `${bytes(amount(db.storage))} each${db.storageUsedPercent > 0 ? `, ${db.storageUsedPercent}% full` : ""}`],
          ["Automatic growth", db.storageGrowthLimit ? `Up to ${bytes(amount(db.storageGrowthLimit))}` : "Off"],
          ["Created", `${at(db.createdAt)}${db.createdBy?.name ? ` by ${db.createdBy.name}` : ""}`],
        ]}
      />
    </Section>
  );
}

function Recovery({ db: { recovery, backup } }: { db: Database }) {
  if (!recovery?.earliestPoint) return <p className="text-sm text-muted-foreground">It opens when the first backup is complete.</p>;
  return (
    <Facts
      facts={[
        ["From", at(recovery.earliestPoint)],
        ["To", recovery.latestPoint ? at(recovery.latestPoint) : "Not known yet"],
        ["Last backup", recovery.lastBackupAt ? at(recovery.lastBackupAt) : "None yet"],
        ["Kept for", `${backup.retentionDays} ${backup.retentionDays === 1 ? "day" : "days"}`],
      ]}
    />
  );
}

function LastOperation({ db }: { db: Database }) {
  const running = isBusy(db);
  const operation = db.operation;
  const { data } = useOperation(db.project, operation?.name ?? "", running);
  if (!operation) return null;
  return (
    <Section title={running ? "Running operation" : "Last operation"}>
      <Facts
        facts={[
          ["What", operations[operation.type] ?? capital(operation.type)],
          ["State", <Status key="state" {...operationStatus(operation.phase)} />],
          ...(operation.startedAt ? [["Started", at(operation.startedAt)] as [string, ReactNode]] : []),
          ...(operation.finishedAt ? [["Finished", at(operation.finishedAt)] as [string, ReactNode]] : []),
        ]}
      />
      {operation.message && <p className="mt-3 text-sm text-pretty">{operation.message}</p>}
      {running && data && data.steps.length > 0 && (
        <ol className="mt-4 space-y-2 border-t pt-4 text-sm">
          {data.steps.map((step) => (
            <li key={step.name}>
              <Status {...operationStatus(step.phase)} word={capital(step.name.replaceAll("-", " "))} />
              {step.message && <p className="pl-4 text-xs text-muted-foreground">{step.message}</p>}
            </li>
          ))}
        </ol>
      )}
    </Section>
  );
}
