import { useState } from "react";
import type { LogLine } from "../../api/client";
import { type Severity, severities, useLogs } from "../../api/insight";
import { cn } from "../../lib/cn";
import type { Tone } from "../../lib/status";
import { capital } from "../../lib/words";
import { Choice, Field, Switch } from "../../ui/field";
import { Empty, Panel } from "../../ui/panel";
import { Status } from "../../ui/status";
import { useThis } from "./database";
import { NotNow } from "./notnow";

const time = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit" });
const tones: Record<string, Tone> = { WARNING: "warning", ERROR: "error", FATAL: "error", PANIC: "error" };

export function LogsPage() {
  const db = useThis();
  const [severity, setSeverity] = useState<Severity>("all");
  const [instance, setInstance] = useState("");
  const [follow, setFollow] = useState(true);
  const { data, error, refetch, isPlaceholderData } = useLogs(db, severity, instance, follow);
  // Lines of one instance do not name the others, so those are remembered.
  const [known, setKnown] = useState<string[]>([]);
  const unknown = data?.instances.filter((name) => !known.includes(name)) ?? [];
  if (unknown.length > 0) setKnown([...known, ...unknown].sort());
  return (
    <>
      <title>{`Logs of ${db.name} · Isotope`}</title>
      <div className="mb-6 flex flex-wrap items-end gap-6">
        <Field label="Show" className="w-52">
          <Choice value={severity} onChange={(next) => setSeverity(next as Severity)} options={(Object.keys(severities) as Severity[]).map((value) => ({ value, label: severities[value] }))} />
        </Field>
        <Field label="Instance" className="w-52">
          <Choice value={instance || "all"} onChange={(next) => setInstance(next === "all" ? "" : next)} options={[{ value: "all", label: "All" }, ...known.map((value) => ({ value, label: value }))]} />
        </Field>
        <Switch label="Follow" checked={follow} onChange={setFollow} />
      </div>
      {error ? (
        <NotNow error={error} retry={() => void refetch()} />
      ) : !data ? (
        <div role="status" aria-label="Loading" />
      ) : data.items.length === 0 ? (
        <Empty title="There are no such lines">{severity === "all" ? "The database has logged nothing that its servers still have." : "That is a good sign."}</Empty>
      ) : (
        <>
          <Panel className={cn("transition-opacity", isPlaceholderData && "opacity-60")}>
            <ol aria-label="Log, latest first" className="divide-y">
              {data.items.toReversed().map((line, i) => (
                <Entry key={`${line.at} ${line.instance} ${data.items.length - i}`} line={line} />
              ))}
            </ol>
          </Panel>
          <p className="mt-3 text-sm text-muted-foreground">These are the latest lines that the servers still have. Older ones are in your cluster's log system, if it collects them.</p>
        </>
      )}
    </>
  );
}

function Entry({ line }: { line: LogLine }) {
  const who = [line.instance, line.user, line.application, line.code].filter(Boolean).join(" · ");
  return (
    <li className="grid gap-x-4 gap-y-1 px-4 py-2.5 text-sm sm:grid-cols-[10rem_6.5rem_1fr]">
      <time dateTime={line.at} className="text-xs leading-5 whitespace-nowrap text-muted-foreground tabular-nums">
        {time.format(new Date(line.at))}
      </time>
      <span className="text-xs leading-5">
        <Status word={capital(line.severity.toLowerCase())} tone={tones[line.severity] ?? "neutral"} />
      </span>
      <div className="min-w-0">
        <p className="font-mono text-xs leading-5 break-words whitespace-pre-wrap">{line.message}</p>
        {[line.detail, line.hint, line.statement].filter(Boolean).map((more) => (
          <p key={more} className="font-mono text-xs leading-5 break-words whitespace-pre-wrap text-muted-foreground">
            {more}
          </p>
        ))}
        <p className="text-xs leading-5 text-muted-foreground">{who}</p>
      </div>
    </li>
  );
}
