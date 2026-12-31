import type { Usage } from "../api/client";

type Peak = Usage["peaks"][number];

/** The last months up to now, the present one last, with what is known of each. */
export function months(peaks: Peak[], count: number, now = new Date()): { month: string; peak?: Peak }[] {
  return Array.from({ length: count }, (_, i) => {
    const month = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - (count - 1 - i))).toISOString().slice(0, 7);
    return { month, peak: peaks.find((p) => p.month === month) };
  });
}

const csv = (rows: (string | number)[][]) => rows.map((row) => `${row.join(",")}\r\n`).join("");

// No value has a comma or a quote: they are numbers, months, times and names of projects.
export const peaksCsv = (peaks: Peak[]) =>
  csv([["month", "databases", "cpu", "memory_bytes", "storage_bytes"], ...peaks.map((p) => [p.month, p.databases, p.cpuMillis / 1000, p.memoryBytes, p.storageBytes])]);
export const backupsCsv = (backups: Usage["backups"]) => csv([["project", "backup_bytes", "measured_at"], ...backups.map((b) => [b.project, b.bytes, b.measuredAt])]);

/** Has the browser save a file. */
export function save(name: string, text: string) {
  const address = URL.createObjectURL(new Blob([text], { type: "text/csv" }));
  const link = Object.assign(document.createElement("a"), { href: address, download: name });
  link.click();
  setTimeout(() => URL.revokeObjectURL(address), 10_000);
}
