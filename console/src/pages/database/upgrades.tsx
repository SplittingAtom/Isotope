import { type ReactNode, useState } from "react";
import { Link, useNavigate } from "react-router";
import { toast } from "sonner";
import type { Database, UpgradeCheck } from "../../api/client";
import { isBusy, useCatalog } from "../../api/queries";
import { useDeleted } from "../../api/recovery";
import { useApplyUpgrade, useCheck, useChecks, useDefer, useMajorUpgrade } from "../../api/upgrades";
import { clock, fromInput, lasted, toInput } from "../../lib/moment";
import { thingStatus } from "../../lib/status";
import { at } from "../../lib/words";
import { Button } from "../../ui/button";
import { Confirm } from "../../ui/dialog";
import { Choice, Field, Input } from "../../ui/field";
import { Cancel, Form, FormDialog } from "../../ui/form";
import { Panel } from "../../ui/panel";
import { Refused } from "../../ui/refused";
import { Status } from "../../ui/status";
import { useThis } from "./database";
import { interruption, WhoMayChange } from "./setting";

export function UpgradesPage() {
  const db = useThis();
  return (
    <div className="max-w-3xl space-y-6">
      <title>{`Upgrades of ${db.name} · Isotope`}</title>
      <WhoMayChange db={db} />
      <Minor db={db} />
      <Major db={db} />
    </div>
  );
}

function Minor({ db }: { db: Database }) {
  const { upgrade } = db;
  const [asking, setAsking] = useState(false);
  const [deferring, setDeferring] = useState(false);
  const apply = useApplyUpgrade(db);
  const back = useDefer(db);
  return (
    <Panel className="p-5" aria-label="Minor upgrade">
      <h2 className="font-display text-lg font-medium">Minor upgrade</h2>
      {!upgrade ? (
        <p className="mt-1 text-sm text-pretty text-muted-foreground">
          {`Postgres ${db.runningVersion || db.postgres.version} is the latest there is of this version. The next is applied by itself, in the maintenance window.`}
        </p>
      ) : (
        <>
          <p className="mt-1 text-sm text-pretty">
            Postgres {upgrade.version} is there, with fixes and nothing that applications notice. It is applied on <strong className="font-medium">{at(upgrade.dueAt)}</strong>, in the maintenance window.
          </p>
          {db.upgradeNotBefore && <p className="mt-1 text-sm text-muted-foreground">It was put off until {at(db.upgradeNotBefore)}.</p>}
          {db.canManage && (
            <div className="mt-4 flex flex-wrap gap-2">
              <Button intent="primary" disabled={isBusy(db) || db.state === "stopped"} onClick={() => setAsking(true)}>
                Apply now
              </Button>
              <Button disabled={isBusy(db)} onClick={() => setDeferring(true)}>
                Put off
              </Button>
              {db.upgradeNotBefore && (
                <Button
                  intent="quiet"
                  disabled={isBusy(db) || back.isPending}
                  onClick={() => back.mutate(new Date(0).toISOString().replace(".000", ""), { onSuccess: () => toast.success("It is no longer put off"), onError: ({ message }) => toast.error(message) })}
                >
                  No longer put off
                </Button>
              )}
            </div>
          )}
          <Confirm
            open={asking}
            onClose={() => {
              setAsking(false);
              apply.reset();
            }}
            title={`Upgrade to Postgres ${upgrade.version} now?`}
            action="Upgrade now"
            busy={apply.isPending}
            error={apply.error?.message}
            onConfirm={() => apply.mutate(undefined, { onSuccess: () => setAsking(false) })}
          >
            <p>This restarts the database. {interruption(db)}</p>
          </Confirm>
          <FormDialog open={deferring} onClose={() => setDeferring(false)} title="Put the upgrade off" about="It is applied in the first maintenance window after the time you choose.">
            <Defer db={db} upgrade={upgrade} done={() => setDeferring(false)} />
          </FormDialog>
        </>
      )}
    </Panel>
  );
}

function Defer({ db, upgrade, done }: { db: Database; upgrade: NonNullable<Database["upgrade"]>; done: () => void }) {
  const defer = useDefer(db);
  const [until, setUntil] = useState(toInput(db.upgradeNotBefore ?? upgrade.deferrableUntil));
  const chosen = fromInput(until);
  return (
    <Form
      action="Put off"
      doing="Saving"
      cancel={<Cancel />}
      busy={defer.isPending}
      ready={!!chosen}
      error={defer.error}
      onSubmit={() =>
        chosen &&
        defer.mutate(chosen, {
          onSuccess: () => {
            toast.success("The upgrade is put off");
            done();
          },
        })
      }
    >
      <Field label="Not before" hint={`At the latest ${at(upgrade.deferrableUntil)}, on your clock (${clock()}).`} className="max-w-xs">
        <Input type="datetime-local" step={1} max={toInput(upgrade.deferrableUntil)} value={until} onValueChange={setUntil} className="tabular-nums" />
      </Field>
    </Form>
  );
}

function Major({ db }: { db: Database }) {
  const later = (useCatalog().data?.versions ?? [])
    .map(({ major }) => major)
    .filter((major) => Number(major) > Number(db.postgres.version))
    .toSorted((a, b) => Number(a) - Number(b));
  const [chosen, setChosen] = useState("");
  const version = later.find((major) => major === chosen) ?? later.at(-1);
  return (
    <Panel className="p-5" aria-label="Major upgrade">
      <h2 className="font-display text-lg font-medium">Major upgrade</h2>
      <p className="mt-1 text-sm text-pretty text-muted-foreground">To another major version of Postgres. It is never made by itself, and the database does not serve while it runs.</p>
      <Last db={db} />
      {db.operation?.type === "major-upgrade" && (
        <p className="mt-4 text-sm">
          {isBusy(db) && "An upgrade is running. "}
          <Link to={db.operation.name} className="rounded-sm text-primary underline underline-offset-4">
            {isBusy(db) ? "Show its progress" : "Show how it went"}
          </Link>
        </p>
      )}
      {!version ? (
        <p className="mt-4 text-sm">There is no later version on offer.</p>
      ) : (
        <div className="mt-4 space-y-4">
          {later.length > 1 && (
            <Field label="Version" className="max-w-xs">
              <Choice value={version} onChange={setChosen} options={later.map((major) => ({ value: major, label: `Postgres ${major}` }))} />
            </Field>
          )}
          <Steps key={version} db={db} version={version} />
        </div>
      )}
    </Panel>
  );
}

/** How the last one went, and the way back from it. */
export function Last({ db }: { db: Database }) {
  const last = db.majorUpgrade;
  const before = useDeleted(db.project).data?.find(({ database, upgradedTo }) => database === db.name && upgradedTo === last?.to);
  if (!last || db.operation?.type === "major-upgrade" && isBusy(db)) return null;
  if (last.failure)
    return (
      <div role="status" className="mt-4 rounded-lg border px-4 py-3 text-sm text-pretty">
        <p className="font-medium">The upgrade to Postgres {last.to} did not succeed.</p>
        <p className="mt-1 text-muted-foreground">{last.failure}</p>
      </div>
    );
  if (!last.servingAt) return null;
  const outage = last.stoppedAt && Math.round((Date.parse(last.servingAt) - Date.parse(last.stoppedAt)) / 1000);
  return (
    <div role="status" className="mt-4 rounded-lg border px-4 py-3 text-sm text-pretty">
      <p>
        It was upgraded from Postgres {last.from} to {last.to} on {at(last.servingAt)}
        {outage ? `, and did not serve for ${lasted(outage)}` : ""}.
      </p>
      {before && (
        <p className="mt-1 text-muted-foreground">
          Until {at(before.expiresAt)} it can be restored{" "}
          <Link to="../backups" className="rounded-sm text-primary underline underline-offset-4">
            as it was before
          </Link>
          , as a new database and without what was written since.
        </p>
      )}
    </div>
  );
}

function Steps({ db, version }: { db: Database; version: string }) {
  const checks = useChecks(db).data?.filter(({ to }) => to === version) ?? [];
  const checked = checks.find(({ rehearse }) => !rehearse);
  const rehearsed = checks.find(({ rehearse }) => rehearse);
  const check = useCheck(db);
  const navigate = useNavigate();
  const upgrade = useMajorUpgrade(db, ({ operation }) => {
    if (operation) void navigate(operation.name);
  });
  const [asking, setAsking] = useState(false);
  const running = (c?: UpgradeCheck) => !!c && !["Ready", "Failed"].includes(c.status.phase);
  const off = !db.canManage || isBusy(db) || db.state === "stopped";
  const asked = check.isPending ? check.variables : undefined;
  return (
    <>
      {db.state === "stopped" && <p className="text-sm text-muted-foreground">The database is stopped. Start it to upgrade it.</p>}
      <ol className="space-y-5">
        <Step
          title="1. Check"
          about="Looks for what stands in the way, such as an extension without an image for the new version. Changes nothing."
          action={
            <Button disabled={off || check.isPending || running(checked)} onClick={() => check.mutate({ version })}>
              {asked && !asked.rehearse ? "Checking" : checked ? "Check again" : "Check"}
            </Button>
          }
        >
          {checked && <Outcome check={checked} />}
        </Step>
        <Step
          title="2. Rehearse"
          about="Upgrades a copy, made from the backups, and says how long that did not serve. The copy counts in the quota while it is there, and is removed afterwards."
          action={
            <Button disabled={off || check.isPending || running(rehearsed)} onClick={() => check.mutate({ version, rehearse: true })}>
              {running(rehearsed) || asked?.rehearse ? "Rehearsing" : rehearsed ? "Rehearse again" : "Rehearse"}
            </Button>
          }
        >
          {rehearsed && <Outcome check={rehearsed} />}
        </Step>
        <Step
          title="3. Upgrade"
          about={<WayBack db={db} version={version} />}
          action={
            <Button intent="primary" disabled={off || running(rehearsed)} onClick={() => setAsking(true)}>
              Upgrade to Postgres {version}
            </Button>
          }
        />
      </ol>
      <Refused>{check.error?.message}</Refused>
      <Confirm
        open={asking}
        onClose={() => {
          setAsking(false);
          upgrade.reset();
        }}
        title={`Upgrade ${db.name} to Postgres ${version}?`}
        typing={db.name}
        action="Upgrade"
        destructive
        busy={upgrade.isPending}
        error={upgrade.error?.message}
        onConfirm={() => upgrade.mutate(version)}
      >
        <p>
          {rehearsed?.status.phase === "Ready" && rehearsed.rehearsal?.outageSeconds
            ? `It does not serve while this runs. The rehearsal took ${lasted(rehearsed.rehearsal.outageSeconds)}.`
            : "It does not serve while this runs. It has not been rehearsed, so nobody knows for how long."}
        </p>
        <WayBack db={db} version={version} />
      </Confirm>
    </>
  );
}

const WayBack = ({ db, version }: { db: Database; version: string }) => (
  <>
    <p>It is backed up first. If the upgrade fails, the database runs Postgres {db.postgres.version} again, with its data as it was.</p>
    <p>
      Once it has succeeded, the only way back from Postgres {version} is to restore that backup as a new database. What was written after the upgrade is lost there. The backup is kept for {db.backup.retentionDays} days.
    </p>
  </>
);

function Step({ title, about, action, children }: { title: string; about: ReactNode; action: ReactNode; children?: ReactNode }) {
  return (
    <li className="border-t pt-4">
      <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
        <div className="min-w-0 flex-1 basis-72">
          <h3 className="text-sm font-medium">{title}</h3>
          <div className="mt-1 space-y-1 text-sm text-pretty text-muted-foreground">{typeof about === "string" ? <p>{about}</p> : about}</div>
        </div>
        {action}
      </div>
      {children}
    </li>
  );
}

function Outcome({ check }: { check: UpgradeCheck }) {
  const state = thingStatus(check.status);
  const word = check.status.phase === "Ready" ? "Nothing stands in the way" : check.status.phase === "Failed" ? (check.blockers?.length ? "This stands in the way" : "It did not succeed") : "Running";
  return (
    <div role="status" className="mt-3 rounded-lg border px-4 py-3 text-sm">
      <div className="flex flex-wrap justify-between gap-x-4">
        <Status {...state} word={check.rehearse && check.status.phase === "Ready" ? "The copy was upgraded" : word} />
        <span className="text-muted-foreground">{at(check.createdAt)}</span>
      </div>
      {check.blockers?.length ? (
        <ul className="mt-2 list-disc space-y-1 pl-5 text-pretty">
          {check.blockers.map((blocker) => (
            <li key={blocker}>{blocker}</li>
          ))}
        </ul>
      ) : (
        check.rehearse && <p className="mt-1 text-pretty text-muted-foreground">{check.rehearsal?.outageSeconds && check.status.phase === "Ready" ? `It did not serve for ${lasted(check.rehearsal.outageSeconds)}. The database will take about as long.` : check.rehearsal?.message || check.status.message}</p>
      )}
    </div>
  );
}
