import { Check, Circle, LoaderCircle, X } from "lucide-react";
import { useEffect, useState } from "react";
import { Link, useParams } from "react-router";
import type { Database, Operation } from "../../api/client";
import { useChecks, useUpgradeOperation } from "../../api/upgrades";
import { cn } from "../../lib/cn";
import { lasted } from "../../lib/moment";
import { over, type Part, progress } from "../../lib/upgrade";
import { buttonStyle } from "../../ui/button";
import { Empty, Panel } from "../../ui/panel";
import { useThis } from "./database";
import { Last } from "./upgrades";

/** Follows a major upgrade from its confirmation to its end, and shows afterwards how it went. */
export function UpgradeProgressPage() {
  const db = useThis();
  const { operation: name = "" } = useParams();
  const { data: operation, error } = useUpgradeOperation(db, name);
  // The database knows of one before it is recorded.
  if ((error && !operation && db.operation?.name !== name) || (operation && operation.type !== "major-upgrade"))
    return (
      <Empty
        title="There is no such upgrade"
        action={
          <Link to=".." relative="path" className={buttonStyle()}>
            Upgrades of {db.name}
          </Link>
        }
      >
        It may be too long ago. Finished operations are not kept forever.
      </Empty>
    );
  return <Progress db={db} name={name} operation={operation} />;
}

function Progress({ db, name, operation }: { db: Database; name: string; operation?: Operation }) {
  const { parts, serves, stoppedAt } = progress(operation);
  const ended = !!operation && over(operation);
  const failed = operation?.phase === "Failed";
  const now = useNow(!ended);
  const version = versionOf(db, name, operation);
  const rehearsed = useChecks(db).data?.find(({ to, rehearse, status }) => rehearse && to === version && status.phase === "Ready")?.rehearsal?.outageSeconds;
  const since = (from: string, to?: string) => lasted(Math.max(0, Math.round(((to ? Date.parse(to) : now) - Date.parse(from)) / 1000)));
  return (
    <div className="max-w-3xl space-y-6">
      <title>{`${ended ? "Upgrade" : "Upgrading"} ${ended ? "of " : ""}${db.name} · Isotope`}</title>
      <Panel className="p-5" aria-label="Progress of the upgrade">
        <h2 className="font-display text-lg font-medium">
          {ended ? "Upgrade" : "Upgrading"} to {version ? `Postgres ${version}` : "another major version"}
        </h2>
        <p role="status" className="mt-1 text-sm font-medium text-pretty">
          {failed ? "The upgrade did not succeed." : ended ? "The upgrade is complete. The database is online." : serves ? "The upgrade is running. The database is online." : "The upgrade is running. The database is offline for now."}
        </p>
        {!ended && (
          <p className="mt-1 text-sm text-pretty text-muted-foreground">
            {!serves && stoppedAt && `It has been offline for ${since(stoppedAt)}. `}
            {rehearsed && !(serves && stoppedAt) ? `In the rehearsal it was offline for ${lasted(rehearsed)}. ` : ""}
            You can leave this page. The upgrade goes on by itself, and the way back here is under Upgrades.
          </p>
        )}
        <ol className="mt-5">
          {parts.map((part, i) => (
            <Row key={part.title} part={part} last={i === parts.length - 1} took={part.startedAt && since(part.startedAt, part.finishedAt)} />
          ))}
        </ol>
        {operation?.startedAt && (
          <p className="mt-4 border-t pt-4 text-sm text-muted-foreground tabular-nums">
            {ended ? "It took" : "Running for"} {since(operation.startedAt, operation.finishedAt)}
          </p>
        )}
        {ended && (version ? <Last db={db} /> : operation.message && <p className="mt-4 text-sm text-pretty">{operation.message}</p>)}
      </Panel>
      <Link to=".." relative="path" className={buttonStyle()}>
        Back to upgrades
      </Link>
    </div>
  );
}

const icons = { waiting: Circle, running: LoaderCircle, done: Check, failed: X };
const words = { waiting: "Waiting", running: "Running", done: "Done", failed: "Failed" };

function Row({ part: { title, about, state }, took, last }: { part: Part; took?: string; last: boolean }) {
  const Icon = icons[state];
  return (
    <li className="flex gap-3" aria-current={state === "running" ? "step" : undefined}>
      <div className="flex flex-col items-center">
        <span
          className={cn(
            "flex size-6 shrink-0 items-center justify-center rounded-full border",
            state === "done" && "border-status-success text-status-success",
            state === "running" && "border-status-info text-status-info",
            state === "failed" && "border-status-error text-status-error",
            state === "waiting" && "text-muted-foreground",
          )}
        >
          <Icon aria-hidden className={cn("size-3.5", state === "waiting" && "size-2", state === "running" && "motion-safe:animate-spin")} />
        </span>
        {!last && <span aria-hidden className="w-px flex-1 bg-border" />}
      </div>
      <div className={cn("min-w-0 flex-1 text-sm", !last && "pb-5")}>
        <div className="flex flex-wrap justify-between gap-x-4">
          <h3 className={cn("font-medium", state === "waiting" && "text-muted-foreground")}>{title}</h3>
          <span className="text-muted-foreground tabular-nums">
            {words[state]}
            {took && state !== "waiting" ? `, ${took}` : ""}
          </span>
        </div>
        {(state === "running" || state === "waiting") && <p className="mt-0.5 text-pretty text-muted-foreground">{about}</p>}
      </div>
    </li>
  );
}

/** The version that this upgrade was to. The database knows it of the last one only. */
function versionOf(db: Database, name: string, operation?: Operation): string | undefined {
  if (db.operation?.name === name && operation?.phase !== "Failed") return db.postgres.version;
  const last = db.majorUpgrade;
  if (!last || !operation?.startedAt || !operation.finishedAt) return undefined;
  const during = last.stoppedAt ? last.stoppedAt >= operation.startedAt && last.stoppedAt <= operation.finishedAt : db.operation?.name === name;
  return during ? last.to : undefined;
}

/** The time, every second while something runs. */
function useNow(running: boolean): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!running) return;
    const timer = setInterval(() => setNow(Date.now()), 1_000);
    return () => clearInterval(timer);
  }, [running]);
  return now;
}
