import { useState } from "react";
import type { Metrics, Series } from "../../api/client";
import { type Range, ranges, useMetrics } from "../../api/insight";
import { cn } from "../../lib/cn";
import { instances, latest, measure, WHOLE } from "../../lib/series";
import { at } from "../../lib/words";
import { colour, Key, TimeChart } from "../../ui/chart";
import { Choice, Field, Switch } from "../../ui/field";
import { Empty, Panel } from "../../ui/panel";
import { Problem } from "../../ui/problem";
import { Table } from "../../ui/table";
import { useThis } from "./database";

const about: Record<Series["name"], [title: string, about: string]> = {
  cpu: ["CPU", "What each instance uses"],
  memory: ["Memory", "What each instance uses, with the cache it needs"],
  storage: ["Storage", "Data and log on each instance"],
  connections: ["Connections", "Open to each instance"],
  transactions: ["Transactions", "Committed and rolled back per second, on each instance"],
  "replication-lag": ["Replication lag", "How far each replica is behind"],
  "recoverable-window": ["Recoverable window", "How far back the database can be restored"],
};

const choices = <T extends string>(options: Record<T, string>) => (Object.entries(options) as [T, string][]).map(([value, label]) => ({ value, label }));

export function MetricsPage() {
  const db = useThis();
  const [range, setRange] = useState<Range>("1h");
  const [table, setTable] = useState(false);
  const { data, error, refetch, isPlaceholderData } = useMetrics(db, range);
  if (error && !data) return <Problem error={error} retry={() => void refetch()} />;
  return (
    <>
      <title>{`Metrics of ${db.name} · Isotope`}</title>
      <div className="mb-6 flex flex-wrap items-end gap-6">
        <Field label="Time" className="w-48">
          <Choice value={range} onChange={(next) => setRange(next as Range)} options={choices(ranges)} />
        </Field>
        <Switch label="As tables" checked={table} onChange={setTable} />
      </div>
      {!data ? (
        <div role="status" aria-label="Loading" />
      ) : !data.available ? (
        <Empty title="There are no metrics here">{data.message}</Empty>
      ) : (
        <div className={cn("grid gap-6 transition-opacity lg:grid-cols-2", isPlaceholderData && "opacity-60")}>
          {data.series.map((series) => (
            <Measured key={series.name} series={series} metrics={data} table={table} />
          ))}
        </div>
      )}
    </>
  );
}

function Measured({ series, metrics, table }: { series: Series; metrics: Metrics; table: boolean }) {
  const [title, what] = about[series.name] ?? [series.name, ""];
  const all = instances(metrics);
  const { lines, limit, unit } = series;
  const said = (value?: number) => (value === undefined ? "Nothing now" : measure(value, unit));
  return (
    <Panel className="min-w-0 p-5" aria-label={title}>
      <h2 className="font-display text-lg font-medium">{title}</h2>
      <p className="text-sm text-muted-foreground">
        {what}
        {!!limit && `, of ${measure(limit, unit)}`}
      </p>
      {lines.length === 0 ? (
        <p className="py-16 text-center text-sm text-muted-foreground">{series.name === "replication-lag" ? "There is no replica to be behind." : "Nothing was measured in this time."}</p>
      ) : (
        <>
          <ul className="my-3 flex flex-wrap gap-x-5 gap-y-1 text-sm" aria-label="Latest values">
            {lines.map(({ instance, points }) => (
              <li key={instance ?? WHOLE} className="flex items-center gap-2">
                {lines.length > 1 && <Key colour={colour(all.indexOf(instance ?? ""))} />}
                <span className="font-medium tabular-nums">{said(latest(points, metrics))}</span>
                {instance && <span className="text-muted-foreground">{instance}</span>}
              </li>
            ))}
          </ul>
          {table ? <Values title={title} series={series} /> : <TimeChart title={title} series={series} span={metrics} instances={all} />}
        </>
      )}
    </Panel>
  );
}

/** What the chart shows, to read. */
function Values({ title, series: { lines, unit } }: { title: string; series: Series }) {
  const times = [...new Set(lines.flatMap(({ points }) => points.map((p) => p.at)))].sort().reverse();
  const columns = lines.map(({ instance = WHOLE, points }) => ({ instance, known: new Map(points.map((p) => [p.at, measure(p.value, unit)])) }));
  return (
    <div className="max-h-64 overflow-y-auto">
      <Table label={`${title}, as a table`} head={["Time", ...lines.map(({ instance }) => `>${instance ?? "Database"}`)]}>
        {times.map((time) => (
          <tr key={time}>
            <th scope="row" className="font-normal whitespace-nowrap">
              {at(time)}
            </th>
            {columns.map(({ instance, known }) => (
              <td key={instance} className="text-right tabular-nums">
                {known.get(time)}
              </td>
            ))}
          </tr>
        ))}
      </Table>
    </div>
  );
}
