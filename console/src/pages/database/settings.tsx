import { type ReactNode, useState } from "react";
import { useNavigate } from "react-router";
import { toast } from "sonner";
import { type Database, type DatabaseChange, type Preview, said, saidOther } from "../../api/client";
import { isBusy, useChangeDatabase, useDeleteDatabase, usePresets, usePreview, useProjects } from "../../api/queries";
import { amount, bytes, cpus, gib } from "../../lib/quantity";
import { capital, days, shapes } from "../../lib/words";
import { Button } from "../../ui/button";
import { Confirm } from "../../ui/dialog";
import { Choice, Field, Input, Switch } from "../../ui/field";
import { Panel } from "../../ui/panel";
import { Refused } from "../../ui/refused";
import { useThis } from "./database";

export function SettingsPage() {
  const db = useThis();
  return (
    <div className="max-w-3xl space-y-6">
      <title>{`Settings of ${db.name} · Isotope`}</title>
      {!db.canManage && <p className="text-sm text-muted-foreground">You can look at these settings. An owner of the project, or the member who created the database, can change them.</p>}
      {db.canManage && isBusy(db) && (
        <p role="status" className="text-sm text-muted-foreground">
          A change is running. The next one can be made when it is done.
        </p>
      )}
      {/* Each starts again from what is saved when that changes. */}
      <Size key={db.preset} db={db} />
      <Storage key={`${db.storage} ${db.storageGrowthLimit}`} db={db} />
      <Shape key={`${db.shape} ${db.readReplicas}`} db={db} />
      <Backups key={`backup ${db.backup.retentionDays}`} db={db} />
      <Maintenance key={`${db.maintenanceWindow?.day} ${db.maintenanceWindow?.startUTC}`} db={db} />
      <Protection db={db} />
      {db.canManage && <Delete db={db} />}
    </div>
  );
}

interface SettingProps {
  db: Database;
  title: string;
  about?: string;
  /** What saving would change, or nothing when it is all as it was. */
  change?: DatabaseChange;
  /** The fields that show their own errors. */
  fields?: string[];
  children: (error: Error | null, disabled: boolean) => ReactNode;
}

/** A group of settings that are saved together. A change that restarts the database is asked about first. */
function Setting({ db, title, about, change, fields = [], children }: SettingProps) {
  const preview = usePreview(db);
  const save = useChangeDatabase(db, () => toast.success("Saved"));
  const [asked, setAsked] = useState<Preview>();
  const disabled = !db.canManage || isBusy(db);
  const pending = preview.isPending || save.isPending;
  const error = save.error ?? preview.error;
  const apply = (wanted: DatabaseChange) =>
save.mutate(wanted, { onSettled: () => setAsked(undefined) });
  return (
    <Panel className="p-5" aria-label={title}>
      <h2 className="font-display text-lg font-medium">{title}</h2>
      {about && <p className="text-sm text-pretty text-muted-foreground">{about}</p>}
      <form
        noValidate
        className="mt-4 space-y-4"
        onSubmit={(event) => {
          event.preventDefault();
          if (!change || pending || disabled) return;
          save.reset();
          preview.mutate(change, { onSuccess: (would) => (would.restarts ? setAsked(would) : apply(change)) });
        }}
      >
        {children(error, disabled)}
        <Refused>{saidOther(error, ...fields)}</Refused>
        {db.canManage && (
          <Button type="submit" intent={change ? "primary" : "secondary"} disabled={!change || pending || disabled}>
            {pending ? "Saving" : "Save"}
          </Button>
        )}
      </form>
      <Confirm open={!!asked} onClose={() => setAsked(undefined)} title="This restarts the database" action="Save and restart" busy={save.isPending} onConfirm={() => change && apply(change)}>
        <p>{db.instances > 1 ? "Another instance takes over. Connections are interrupted for some seconds." : "It has one instance, so it cannot be used until that has started again."}</p>
        {asked?.because.map((line) => (
          <p key={line}>{capital(line)}</p>
        ))}
      </Confirm>
    </Panel>
  );
}

function Size({ db }: { db: Database }) {
  const presets = usePresets().data ?? [];
  const [preset, setPreset] = useState(db.preset);
  const options = presets.toSorted((a, b) => amount(a.memory) - amount(b.memory)).map((p) => ({ value: p.name, label: capital(p.name), about: `${cpus(amount(p.cpu))}, ${bytes(amount(p.memory))}` }));
  return (
    <Setting db={db} title="Size" about="Processors and memory of each instance." change={preset === db.preset ? undefined : { preset }} fields={["preset"]}>
      {(error, disabled) => (
        <Field label="Size" error={said(error, "preset")} className="max-w-xs">
          <Choice value={preset} onChange={setPreset} disabled={disabled} options={options.length > 0 ? options : [{ value: db.preset, label: capital(db.preset) }]} />
        </Field>
      )}
    </Setting>
  );
}

function Storage({ db }: { db: Database }) {
  const [storage, setStorage] = useState(String(gib(db.storage)));
  const [grows, setGrows] = useState(!!db.storageGrowthLimit);
  const [limit, setLimit] = useState(String(gib(db.storageGrowthLimit ?? "0") || Math.ceil(gib(db.storage) * 2)));
  const change: DatabaseChange = {};
  if (storage && Number(storage) !== gib(db.storage)) change.storage = `${storage}Gi`;
  if (!grows && db.storageGrowthLimit) change.storageGrowthLimit = "";
  if (grows && limit && Number(limit) !== gib(db.storageGrowthLimit ?? "0")) change.storageGrowthLimit = `${limit}Gi`;
  return (
    <Setting db={db} title="Storage" about="It can grow, and never shrink." change={Object.keys(change).length > 0 ? change : undefined} fields={["storage", ...(grows ? ["storageGrowthLimit"] : [])]}>
      {(error, disabled) => (
        <>
          <Field label="Storage in GiB" hint="Of each instance." error={said(error, "storage")} className="max-w-xs">
            <Input inputMode="decimal" value={storage} onValueChange={setStorage} disabled={disabled} className="tabular-nums" />
          </Field>
          <Switch label="Automatic growth" hint="Adds storage before it runs out." checked={grows} onChange={setGrows} disabled={disabled} />
          {grows && (
            <Field label="Grow up to, in GiB" error={said(error, "storageGrowthLimit")} className="max-w-xs">
              <Input inputMode="decimal" value={limit} onValueChange={setLimit} disabled={disabled} className="tabular-nums" />
            </Field>
          )}
        </>
      )}
    </Setting>
  );
}

function Shape({ db }: { db: Database }) {
  const [shape, setShape] = useState<string>(db.shape);
  const [replicas, setReplicas] = useState(String(db.readReplicas));
  const change: DatabaseChange = {};
  if (shape !== db.shape) change.shape = shape as Database["shape"];
  if (Number(replicas) !== db.readReplicas) change.readReplicas = Number(replicas);
  return (
    <Setting db={db} title="Shape" about="Every instance counts in the project's quota." change={Object.keys(change).length > 0 ? change : undefined} fields={["shape", "readReplicas"]}>
      {(error, disabled) => (
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Shape" hint="Highly available has a second instance that takes over." error={said(error, "shape")}>
            <Choice value={shape} onChange={setShape} disabled={disabled} options={Object.entries(shapes).map(([value, label]) => ({ value, label }))} />
          </Field>
          <Field label="Read replicas" hint="More instances, for reading only." error={said(error, "readReplicas")}>
            <Choice value={replicas} onChange={setReplicas} disabled={disabled} options={["0", "1", "2", "3", "4", "5"].map((n) => ({ value: n, label: n === "0" ? "None" : n }))} />
          </Field>
        </div>
      )}
    </Setting>
  );
}

function Backups({ db }: { db: Database }) {
  const [kept, setKept] = useState(String(db.backup.retentionDays));
  return (
    <Setting db={db} title="Backups" change={kept && Number(kept) !== db.backup.retentionDays ? { backup: { retentionDays: Number(kept) } } : undefined} fields={["backup.retentionDays"]}>
      {(error, disabled) => (
        <Field label="Days to keep backups" hint="How far back the database can be restored." error={said(error, "backup.retentionDays")} className="max-w-xs">
          <Input inputMode="numeric" value={kept} onValueChange={setKept} disabled={disabled} className="tabular-nums" />
        </Field>
      )}
    </Setting>
  );
}

function Maintenance({ db }: { db: Database }) {
  const project = useProjects().data?.find(({ name }) => name === db.project);
  const now = db.maintenanceWindow ?? project?.maintenanceWindow ?? { day: "sunday" as const, startUTC: "02:00" };
  const [chosen, setChosen] = useState<Partial<typeof now>>({});
  const wanted = { ...now, ...chosen };
  const same = wanted.day === now.day && wanted.startUTC === now.startUTC;
  return (
    <Setting
      db={db}
      title="Maintenance window"
      about={db.maintenanceWindow ? "Upgrades that restart the database start in this hour." : "Upgrades that restart the database start in this hour. It is the project's, until you choose another."}
      change={same ? undefined : { maintenanceWindow: wanted }}
      fields={["maintenanceWindow.day", "maintenanceWindow.startUTC"]}
    >
      {(error, disabled) => (
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Day" error={said(error, "maintenanceWindow.day")}>
            <Choice value={wanted.day} onChange={(day) => setChosen({ ...chosen, day: day as typeof now.day })} disabled={disabled} options={days.map((day) => ({ value: day, label: capital(day) }))} />
          </Field>
          <Field label="Start, in UTC" error={said(error, "maintenanceWindow.startUTC")}>
            <Input type="time" value={wanted.startUTC} onValueChange={(startUTC) => setChosen({ ...chosen, startUTC })} disabled={disabled} className="tabular-nums" />
          </Field>
        </div>
      )}
    </Setting>
  );
}

function Protection({ db }: { db: Database }) {
  const save = useChangeDatabase(db, (change) => toast.success(change.deletionProtection ? "Deletion protection is on" : "Deletion protection is off"));
  return (
    <Panel className="p-5" aria-label="Deletion protection">
      <Switch
        label="Deletion protection"
        hint="While it is on, nobody can delete the database."
        checked={db.deletionProtection}
        disabled={!db.canManage || isBusy(db) || save.isPending}
        onChange={(on) => save.mutate({ deletionProtection: on }, { onError: ({ message }) => toast.error(message) })}
      />
    </Panel>
  );
}

function Delete({ db }: { db: Database }) {
  const [asking, setAsking] = useState(false);
  const remove = useDeleteDatabase(db);
  const navigate = useNavigate();
  return (
    <Panel className="p-5" aria-label="Delete">
      <h2 className="font-display text-lg font-medium">Delete</h2>
      <p id="delete-about" className="mt-1 mb-4 text-sm text-pretty text-muted-foreground">
        {db.deletionProtection ? "Deletion protection is on. Turn it off above to delete the database." : `Its last changes are backed up first. It can be restored for ${db.backup.retentionDays} days.`}
      </p>
      <Button intent="destructive" disabled={db.deletionProtection || db.status.phase === "Deleting"} aria-describedby="delete-about" onClick={() => setAsking(true)}>
        Delete database
      </Button>
      <Confirm
        open={asking}
        onClose={() => {
          setAsking(false);
          remove.reset();
        }}
        title={`Delete ${db.name}?`}
        typing={db.name}
        action="Delete database"
        destructive
        busy={remove.isPending}
        error={remove.error?.message}
        onConfirm={() =>
          remove.mutate(undefined, {
            onSuccess: () => {
              toast.success(`${db.name} is being deleted`);
              void navigate(`/projects/${db.project}`);
            },
          })
        }
      >
        <p>Applications that use it stop working, and its credentials end.</p>
        <p>It can be restored from its backups for {db.backup.retentionDays} days.</p>
      </Confirm>
    </Panel>
  );
}
