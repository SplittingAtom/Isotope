import type { Metrics, Series } from "../api/client";

const number = (value: number, digits = 1) => value.toLocaleString("en", { maximumFractionDigits: digits });
const largest = (value: number, units: [number, string][]) => units.find(([size]) => Math.abs(value) >= size) ?? [1, ""] as const;

const sizes: [number, string][] = [[2 ** 40, "TiB"], [2 ** 30, "GiB"], [2 ** 20, "MiB"], [2 ** 10, "KiB"], [0, "B"]];
const times: [number, string][] = [[2 * 86_400, "d"], [2 * 3_600, "h"], [120, "min"], [1, "s"], [0, "ms"]];
const lengths: Record<string, number> = { d: 86_400, h: 3_600, min: 60, s: 1, ms: 0.001 };

/** A measured value, with its unit. */
export function measure(value: number, unit: string): string {
  if (unit === "bytes") {
    const [size, name] = largest(value, sizes);
    return `${number(value / (size || 1))} ${name}`;
  }
  if (unit === "seconds") {
    if (value === 0) return "0 s";
    const [, name] = largest(value, times);
    return `${number(value / (lengths[name] ?? 1))} ${name}`;
  }
  if (unit === "cores") return `${number(value, value < 0.1 ? 3 : 2)} CPU`;
  if (unit === "per second") return `${number(value, value < 10 ? 2 : 0)}/s`;
  return number(value);
}

/** A value on the scale of a chart, in the same unit all along it. The heading names what is left out here. */
export function mark(value: number, unit: string, most: number): string {
  if (unit === "cores" || unit === "per second") return number(value, 3);
  if (unit !== "seconds" || value === 0) return measure(value, unit);
  const [, name] = largest(most, times);
  return `${number(value / (lengths[name] ?? 1))} ${name}`;
}

const seconds = [1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1_800, 3_600, 7_200, 10_800, 21_600, 43_200, 86_400, 2 * 86_400, 5 * 86_400, 10 * 86_400, 20 * 86_400];

function step(most: number, unit: string): number {
  const about = most / 4;
  if (unit === "bytes") return 2 ** Math.ceil(Math.log2(Math.max(about, 1)));
  const round = [1, 2, 5, 10].map((n) => n * 10 ** Math.floor(Math.log10(about))).find((n) => n >= about) ?? about;
  if (unit === "seconds" && about > 1) return seconds.find((n) => n >= about) ?? round;
  return unit === "connections" ? Math.max(1, round) : round;
}

/** Round values from nothing to the most there is. */
export function scale(most: number, unit: string): number[] {
  if (!(most > 0)) return [0, unit === "bytes" ? 1024 : 1];
  const by = step(most, unit);
  return Array.from({ length: Math.ceil(most / by - 1e-9) + 1 }, (_, i) => i * by);
}

/** Round moments between two, on the clock of the person who looks. */
export function moments(from: number, to: number): number[] {
  const minutes = (to - from) / 60_000;
  const every = [15, 60, 240, 1_440].find((n) => minutes / n <= 7) ?? 1_440;
  const next = new Date(from);
  next.setHours(0, 0, 0, 0);
  const found: number[] = [];
  for (; next.getTime() <= to; next.setMinutes(next.getMinutes() + every)) if (next.getTime() >= from) found.push(next.getTime());
  return found;
}

export type Row = { at: number } & Record<string, number | null>;

/** The name of a line of the database as a whole. */
export const WHOLE = "database";

/** The lines of a series side by side, with a hole where one was not measured. */
export function rows({ lines }: Series, { from, stepSeconds, to }: Pick<Metrics, "from" | "to" | "stepSeconds">): Row[] {
  const [start, end, every] = [Date.parse(from), Date.parse(to), stepSeconds * 1000];
  const known = lines.map(({ instance, points }) => ({ name: instance ?? WHOLE, at: new Map(points.map((p) => [Math.round((Date.parse(p.at) - start) / every), p.value])) }));
  return Array.from({ length: Math.round((end - start) / every) + 1 }, (_, i) => ({
    ...Object.fromEntries(known.map(({ name, at }) => [name, at.get(i) ?? null])),
    at: start + i * every,
  })) as Row[];
}

const byNumber = new Intl.Collator("en", { numeric: true }).compare;

/** Every instance that any series knows, so that each has one colour in all the charts. */
export const instances = ({ series }: Pick<Metrics, "series">) => [...new Set(series.flatMap(({ lines }) => lines.flatMap(({ instance }) => instance ?? [])))].sort(byNumber);

/** What was measured last, unless that is a while ago. */
export function latest(points: Series["lines"][number]["points"], { to, stepSeconds }: Pick<Metrics, "to" | "stepSeconds">): number | undefined {
  const last = points.at(-1);
  return last && Date.parse(to) - Date.parse(last.at) <= Math.max(3 * stepSeconds, 120) * 1000 ? last.value : undefined;
}

/** The most a chart has to show. The limit is part of it once the values come near. */
export function top({ lines, limit }: Series): number {
  const most = Math.max(0, ...lines.flatMap(({ points }) => points.map(({ value }) => value)));
  return limit && most > limit / 2 ? Math.max(most, limit) : most;
}
