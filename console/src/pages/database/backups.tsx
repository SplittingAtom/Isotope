import { Copy, History, Plus } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Link } from "react-router";
import { type Backup, type Database, said } from "../../api/client";
import { isBusy, useProjects } from "../../api/queries";
import { useBackups, useBackUp, useDeleteBackup, useDeleted, useRestores } from "../../api/recovery";
import { amount, bytes } from "../../lib/quantity";
import { thingStatus } from "../../lib/status";
import { at } from "../../lib/words";
import { Button } from "../../ui/button";
import { Confirm } from "../../ui/dialog";
import { Field, Input } from "../../ui/field";
import { Cancel, Form, FormDialog } from "../../ui/form";
import { Panel } from "../../ui/panel";
import { Problem } from "../../ui/problem";
import { Status } from "../../ui/status";
import { Actions, Table } from "../../ui/table";
import { useThis } from "./database";
import { RestoreDialog, type Source } from "./restore";

export function BackupsPage() {
  const db = useThis();
  const backups = useBackups(db.project);
  const before = useDeleted(db.project).data?.filter(({ database }) => database === db.name) ?? [];
  const mayCreate = useProjects().data?.some(({ name, role }) => name === db.project && role !== "viewer") ?? false;
  const [source, setSource] = useState<Source>();
  const [naming, setNaming] = useState(false);
  const [removing, setRemoving] = useState<Backup>();
  const remove = useDeleteBackup(db.project);
  if (backups.error && !backups.data) return <Problem error={backups.error} retry={() => void backups.refetch()} />;
  const named = backups.data?.filter(({ database }) => database === db.name) ?? [];
  const done = named.filter(({ status }) => status.phase === "Ready");
  const from = (title: string, backup?: string): Source => ({ project: db.project, database: db.name, title, runs: true, earliest: db.recovery?.earliestPoint, latest: db.recovery?.latestPoint, backups: done, backup });
  const restorable = !!db.recovery?.earliestPoint;
  return (
    <div className="space-y-8">
      <title>{`Backups of ${db.name} · Isotope`}</title>
      <Panel className="p-5" aria-label="Recoverable window">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <h2 className="font-display text-lg font-medium">Recoverable window</h2>
            <p className="text-sm text-pretty text-muted-foreground">
              {restorable ? "A new database can be made from any moment in it." : "It opens when the first backup is complete."}
            </p>
          </div>
          {mayCreate && restorable && (
            <div className="flex flex-wrap gap-2">
              <Button onClick={() => setSource(from(`Clone ${db.name}`))}>
                <Copy aria-hidden />
                Clone
              </Button>
              <Button intent="primary" onClick={() => setSource(from(`Restore ${db.name}`))}>
                <History aria-hidden />
                Restore
              </Button>
            </div>
          )}
        </div>
        {restorable && <Window db={db} />}
      </Panel>

      {before.length > 0 && (
        <Section title="Before a major upgrade" about="The database as it was. Restoring makes a new database with the version before, without what was written since.">
          <Table label="Before a major upgrade" head={["Upgrade", "Restorable until", "(Actions)"]}>
            {before.map((d) => (
              <tr key={d.name}>
                <th scope="row" className="font-medium">
                  Postgres {d.version} to {d.upgradedTo}, {at(d.deletedAt)}
                </th>
                <td>{at(d.expiresAt)}</td>
                <Actions>
                  {mayCreate && (
                    <Button
                      intent="quiet"
                      aria-label={`Restore from before the upgrade to ${d.upgradedTo}`}
                      onClick={() => setSource({ project: db.project, database: d.name, title: `Restore ${db.name} from before the upgrade to Postgres ${d.upgradedTo}`, runs: false, earliest: d.earliestPoint, latest: d.latestPoint, backups: [] })}
                    >
                      Restore
                    </Button>
                  )}
                </Actions>
              </tr>
            ))}
          </Table>
        </Section>
      )}

      <Section
        title="Named backups"
        about="Kept until somebody deletes them, also when the database is deleted."
        action={
          db.canManage && (
            <Button onClick={() => setNaming(true)} disabled={db.state === "stopped"}>
              <Plus aria-hidden />
              Back up now
            </Button>
          )
        }
      >
        {named.length === 0 ? (
          <p className="text-sm text-muted-foreground">There are none. The database is backed up every day without them.</p>
        ) : (
          <Table label="Named backups" head={["Name", "State", "Taken", ">Size", "(Actions)"]}>
            {named.map((b) => {
              const status = thingStatus(b.status);
              return (
                <tr key={b.name}>
                  <th scope="row" className="font-medium">
                    {b.name}
                  </th>
                  <td>
                    <Status {...status} />
                    {status.why && <p className="mt-1 max-w-sm text-xs text-pretty text-muted-foreground">{status.why}</p>}
                  </td>
                  <td className="whitespace-nowrap">{at(b.completedAt ?? b.createdAt)}</td>
                  <td className="text-right whitespace-nowrap tabular-nums">{b.size ? bytes(amount(b.size)) : ""}</td>
                  <Actions>
                    {mayCreate && b.status.phase === "Ready" && (
                      <Button intent="quiet" aria-label={`Restore ${b.name}`} onClick={() => setSource(from(`Restore ${db.name}`, b.name))}>
                        Restore
                      </Button>
                    )}
                    {db.canManage && (
                      <Button intent="quiet" aria-label={`Delete ${b.name}`} onClick={() => setRemoving(b)}>
                        Delete
                      </Button>
                    )}
                  </Actions>
                </tr>
              );
            })}
          </Table>
        )}
      </Section>

      <Restores db={db} names={[db.name, ...before.map(({ name }) => name)]} />

      <RestoreDialog source={source} onClose={() => setSource(undefined)} />
      <FormDialog open={naming} onClose={() => setNaming(false)} title="Back up now" about="The database serves meanwhile.">
        <NameBackup db={db} done={() => setNaming(false)} />
      </FormDialog>
      <Confirm
        open={!!removing}
        onClose={() => {
          setRemoving(undefined);
          remove.reset();
        }}
        title={`Delete the backup ${removing?.name}?`}
        action="Delete backup"
        destructive
        busy={remove.isPending}
        error={remove.error?.message}
        onConfirm={() => removing && remove.mutate(removing, { onSuccess: () => setRemoving(undefined) })}
      >
        <p>Nobody can restore to it any more. Databases that were made from it stay.</p>
      </Confirm>
    </div>
  );
}

function Section({ title, about, action, children }: { title: string; about: string; action?: ReactNode; children: ReactNode }) {
  return (
    <section>
      <div className="mb-3 flex flex-wrap items-end justify-between gap-4">
        <div>
          <h2 className="font-display text-lg font-medium">{title}</h2>
          <p className="text-sm text-pretty text-muted-foreground">{about}</p>
        </div>
        {action}
      </div>
      {children}
    </section>
  );
}

function Window({ db: { recovery, backup, state } }: { db: Database }) {
  const facts: [string, string | undefined][] = [
    ["From", recovery?.earliestPoint && at(recovery.earliestPoint)],
    ["To", recovery?.latestPoint ? at(recovery.latestPoint) : state === "running" ? "Not known yet" : undefined],
    ["Last successful backup", recovery?.lastBackupAt && at(recovery.lastBackupAt)],
    ["Last archived log position", recovery?.lastArchivedPosition],
    ["Kept for", `${backup.retentionDays} ${backup.retentionDays === 1 ? "day" : "days"}`],
  ];
  return (
    <dl className="mt-4 grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm">
      {facts.map(
        ([name, value]) =>
          value && (
            <div key={name} className="contents">
              <dt className="text-muted-foreground">{name}</dt>
              <dd className="break-all tabular-nums">{value}</dd>
            </div>
          ),
      )}
    </dl>
  );
}

function NameBackup({ db, done }: { db: Database; done: () => void }) {
  const save = useBackUp(db.project);
  const [name, setName] = useState("");
  return (
    <Form action="Back up" doing="Asking" cancel={<Cancel />} busy={save.isPending} ready={!!name} error={save.error} fields={["name"]} onSubmit={() => save.mutate({ name, database: db.name }, { onSuccess: done })}>
      <Field label="Name" hint={isBusy(db) ? "A change is running. The backup is taken when it is done." : "Such as before-launch."} error={said(save.error, "name")}>
        <Input value={name} onValueChange={(next) => setName(next.trim())} />
      </Field>
    </Form>
  );
}

/** The new databases that were made from this one, so that one that fails is seen. */
function Restores({ db, names }: { db: Database; names: string[] }) {
  const restores = useRestores(db.project).data?.filter(({ database }) => names.includes(database)).slice(0, 10) ?? [];
  if (restores.length === 0) return null;
  return (
    <Section title="Databases made from it" about="By restoring or cloning, the latest first.">
      <Table label="Databases made from it" head={["Name", "State", "As of", "Asked for"]}>
        {restores.map((r) => {
          const status = thingStatus(r.status);
          const ready = r.status.phase === "Ready";
          return (
            <tr key={r.id}>
              <th scope="row" className="font-medium">
                {ready ? (
                  <Link to={`/projects/${r.project}/databases/${r.name}`} className="rounded-sm underline-offset-4 hover:text-primary hover:underline">
                    {r.name}
                  </Link>
                ) : (
                  r.name
                )}
              </th>
              <td>
                <Status {...status} />
                {status.why && <p className="mt-1 max-w-md text-xs text-pretty text-muted-foreground">{status.why}</p>}
              </td>
              <td className="whitespace-nowrap">{r.backup ?? ((r.restoredTo ?? r.pointInTime) ? at(r.restoredTo ?? r.pointInTime ?? "") : "The latest state")}</td>
              <td className="whitespace-nowrap">{at(r.createdAt)}</td>
            </tr>
          );
        })}
      </Table>
    </Section>
  );
}
