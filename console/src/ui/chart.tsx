import { CartesianGrid, Line, LineChart, ReferenceLine, ResponsiveContainer, Tooltip, type TooltipContentProps, XAxis, YAxis } from "recharts";
import type { Metrics, Series } from "../api/client";
import { mark, measure, moments, rows, scale, top, WHOLE } from "../lib/series";

const colours = 8;
/** The colour of an instance: by its place among all of them, in every chart the same. */
export const colour = (place: number) => (place < colours ? `var(--series-${place + 1})` : "var(--muted-foreground)");

const clock = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" });
const day = new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric" });
const moment = new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

interface Props {
  title: string;
  series: Series;
  span: Pick<Metrics, "from" | "to" | "stepSeconds">;
  /** Every instance there is, for the colours. */
  instances: string[];
}

/** The lines of one series over time. */
export function TimeChart({ title, series, span, instances }: Props) {
  const [from, to] = [Date.parse(span.from), Date.parse(span.to)];
  const most = top(series);
  const marks = scale(most, series.unit);
  const tick = { fill: "var(--muted-foreground)", fontSize: 11 };
  const inDays = to - from > 2 * 86_400_000;
  const paint = (name: string) => colour(name === WHOLE ? 0 : instances.indexOf(name));
  return (
    <ResponsiveContainer width="100%" height={180}>
      <LineChart data={rows(series, span)} syncId="database" margin={{ top: 8, right: 12, bottom: 0, left: 0 }} title={`${title}. The arrow keys go through the values.`}>
        <CartesianGrid vertical={false} stroke="var(--border)" />
        <XAxis dataKey="at" type="number" scale="time" domain={[from, to]} ticks={moments(from, to)} tickFormatter={(t: number) => (inDays ? day : clock).format(t)} tick={tick} tickLine={false} axisLine={{ stroke: "var(--border)" }} />
        <YAxis width={64} domain={[0, marks.at(-1) ?? 1]} ticks={marks} tickFormatter={(v: number) => mark(v, series.unit, marks.at(-1) ?? 1)} tick={tick} tickLine={false} axisLine={false} />
        <Tooltip isAnimationActive={false} cursor={{ stroke: "var(--muted-foreground)" }} content={(props) => <Reading {...props} unit={series.unit} />} />
        {!!series.limit && most >= series.limit && <ReferenceLine y={series.limit} stroke="var(--muted-foreground)" strokeDasharray="4 4" />}
        {series.lines.map(({ instance = WHOLE }) => (
          <Line key={instance} dataKey={instance} stroke={paint(instance)} strokeWidth={2} dot={false} activeDot={{ r: 4, stroke: "var(--card)", strokeWidth: 2 }} isAnimationActive={false} />
        ))}
      </LineChart>
    </ResponsiveContainer>
  );
}

/** Every value at the moment that is pointed at. */
function Reading({ active, payload, label, unit }: TooltipContentProps & { unit: string }) {
  if (!active || !payload?.length) return null;
  return (
    <div className="rounded-md border bg-popover px-3 py-2 text-xs shadow-lg">
      <p className="mb-1 text-muted-foreground">{moment.format(Number(label))}</p>
      {payload.map(({ dataKey, color, value }) => (
        <p key={String(dataKey)} className="flex items-center gap-2">
          <Key colour={color} />
          <span className="font-medium tabular-nums">{measure(Number(value), unit)}</span>
          {dataKey !== WHOLE && <span className="text-muted-foreground">{String(dataKey)}</span>}
        </p>
      ))}
    </div>
  );
}

/** A piece of a line, to know it by. */
export const Key = ({ colour }: { colour?: string }) => (
  <svg aria-hidden width="14" height="4" className="shrink-0">
    <line x1="1" x2="13" y1="2" y2="2" stroke={colour} strokeWidth="2" strokeLinecap="round" />
  </svg>
);
