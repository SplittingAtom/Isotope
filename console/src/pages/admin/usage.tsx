import { Download } from "lucide-react";
import { useUsage } from "../../api/admin";
import type { Amounts, Usage } from "../../api/client";
import { bytes, cpus } from "../../lib/quantity";
import { backupsCsv, months, peaksCsv, save } from "../../lib/usage";
import { at } from "../../lib/words";
import { Button } from "../../ui/button";
import { Empty, Panel } from "../../ui/panel";
import { Table } from "../../ui/table";
import { Intro, Loaded } from "./admin";

const measures: { key: keyof Amounts; label: string; show: (value: number) => string }[] = [
  { key: "databases", label: "Databases", show: (n) => n.toLocaleString("en") },
  { key: "cpuMillis", label: "CPU", show: (n) => cpus(n / 1000) },
  { key: "memoryBytes", label: "Memory", show: bytes },
  { key: "storageBytes", label: "Storage", show: bytes },
];

const monthName = new Intl.DateTimeFormat(undefined, { month: "short", year: "numeric", timeZone: "UTC" });
const named = (month: string) => monthName.format(new Date(`${month}-01T00:00:00Z`));

export function UsagePage() {
  const usage = useUsage();
  return (
    <>
      <Intro title="Usage">What all databases have together. Every instance counts, and a stopped database counts with its storage only.</Intro>
      <Loaded query={usage}>{(data) => <Shown usage={data} />}</Loaded>
    </>
  );
}

function Shown({ usage }: { usage: Usage }) {
  const today = new Date().toISOString().slice(0, 10);
  const shown = months(usage.peaks, 12);
  return (
    <div className="space-y-10">
      <section aria-label="Now and by month">
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          {measures.map(({ key, label, show }) => (
            <Panel key={key} className="p-5" aria-label={label}>
              <h3 className="text-sm text-muted-foreground">{label} now</h3>
              <p className="mt-1 font-display text-2xl font-medium">{show(usage.current[key])}</p>
              <Months values={shown.map(({ month, peak }) => ({ month, value: peak?.[key] }))} show={show} />
            </Panel>
          ))}
        </div>
      </section>
      <section>
        <div className="mb-3 flex flex-wrap items-end justify-between gap-4">
          <div className="max-w-prose">
            <h3 className="font-display font-medium">Peak of each month</h3>
            <p className="text-sm text-pretty text-muted-foreground">The most of each at any one time, looked at once a minute. Months are in UTC. The present month can still rise.</p>
          </div>
          <Button aria-label="Export the peaks of each month" onClick={() => save(`isotope-usage-${today}.csv`, peaksCsv(usage.peaks))}>
            <Download aria-hidden />
            Export
          </Button>
        </div>
        {usage.peaks.length === 0 ? (
          <Empty title="Nothing is recorded yet">The first figures come within a minute.</Empty>
        ) : (
          <Table label="Peak of each month" head={["Month", ...measures.map(({ label }) => `>${label}`)]}>
            {usage.peaks.map((peak) => (
              <tr key={peak.month} className="tabular-nums">
                <th scope="row" className="font-medium">
                  {named(peak.month)}
                </th>
                {measures.map(({ key, show }) => (
                  <td key={key} className="text-right">
                    {show(peak[key])}
                  </td>
                ))}
              </tr>
            ))}
          </Table>
        )}
      </section>
      <section>
        <div className="mb-3 flex flex-wrap items-end justify-between gap-4">
          <div className="max-w-prose">
            <h3 className="font-display font-medium">Storage of backups</h3>
            <p className="text-sm text-pretty text-muted-foreground">What each project has in its object store, backups of deleted databases included. It is added up once an hour, and has no limit.</p>
          </div>
          <Button aria-label="Export the storage of backups" onClick={() => save(`isotope-backups-${today}.csv`, backupsCsv(usage.backups))}>
            <Download aria-hidden />
            Export
          </Button>
        </div>
        {usage.backups.length === 0 ? (
          <Empty title="Nothing is added up yet">The first figure comes soon after a project gets an object store.</Empty>
        ) : (
          <Table label="Storage of backups" head={["Project", ">Backups", "Added up"]}>
            {usage.backups
              .toSorted((a, b) => b.bytes - a.bytes || a.project.localeCompare(b.project))
              .map(({ project, bytes: size, measuredAt }) => (
                <tr key={project} className="tabular-nums">
                  <th scope="row" className="font-medium">
                    {project}
                  </th>
                  <td className="text-right">{bytes(size)}</td>
                  <td className="whitespace-nowrap">{at(measuredAt)}</td>
                </tr>
              ))}
          </Table>
        )}
      </section>
    </div>
  );
}

/** One measure over the last twelve months. The table below has the same figures, so this is for the eye only. */
function Months({ values, show }: { values: { month: string; value?: number }[]; show: (value: number) => string }) {
  const most = Math.max(...values.map(({ value }) => value ?? 0));
  return (
    <div aria-hidden className="mt-4">
      <div className="flex h-16 items-end gap-0.5 border-b">
        {values.map(({ month, value }) => (
          <div key={month} className="group relative flex h-full flex-1 items-end">
            {!!value && <div className="w-full rounded-t bg-primary transition-opacity duration-150 group-hover:opacity-70" style={{ height: `${Math.max(4, (value / most) * 100)}%` }} />}
            <div className="pointer-events-none absolute bottom-full left-1/2 z-10 mb-1 hidden -translate-x-1/2 rounded-md border bg-popover px-2.5 py-1.5 text-xs whitespace-nowrap shadow-lg group-hover:block">
              <span className="font-medium">{value === undefined ? "No figure" : show(value)}</span> <span className="text-muted-foreground">{named(month)}</span>
            </div>
          </div>
        ))}
      </div>
      <div className="mt-1 flex justify-between text-xs text-muted-foreground">
        <span>{named(values[0]?.month ?? "")}</span>
        <span>{named(values.at(-1)?.month ?? "")}</span>
      </div>
    </div>
  );
}
