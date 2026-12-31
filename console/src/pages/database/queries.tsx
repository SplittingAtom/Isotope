import { useState } from "react";
import type { Query } from "../../api/client";
import { type Order, orders, useTopQueries } from "../../api/insight";
import { cn } from "../../lib/cn";
import { at } from "../../lib/words";
import { Choice, Field } from "../../ui/field";
import { Empty } from "../../ui/panel";
import { Table } from "../../ui/table";
import { useThis } from "./database";
import { NotNow } from "./notnow";

const count = (n: number) => n.toLocaleString("en");
const took = (ms: number) => (ms < 1_000 ? `${ms.toLocaleString("en", { maximumSignificantDigits: 3 })} ms` : `${(ms / 1_000).toLocaleString("en", { maximumFractionDigits: 1 })} s`);

export function QueriesPage() {
  const db = useThis();
  const [order, setOrder] = useState<Order>("total-time");
  const { data, error, refetch, isPlaceholderData } = useTopQueries(db, order);
  return (
    <>
      <title>{`Top queries of ${db.name} · Isotope`}</title>
      <div className="mb-6 flex flex-wrap items-end gap-6">
        <Field label="Most by" className="w-48">
          <Choice value={order} onChange={(next) => setOrder(next as Order)} options={(Object.keys(orders) as Order[]).map((value) => ({ value, label: orders[value] }))} />
        </Field>
        {data?.since && <p className="pb-2 text-sm text-muted-foreground">Counted since {at(data.since)}. The values in a statement are left out.</p>}
      </div>
      {error ? (
        <NotNow error={error} retry={() => void refetch()} />
      ) : !data ? (
        <div role="status" aria-label="Loading" />
      ) : data.items.length === 0 ? (
        <Empty title="No statement has run yet">They are here once an application uses the database.</Empty>
      ) : (
        <div className={cn("transition-opacity", isPlaceholderData && "opacity-60")}>
          <Table label="Top queries" head={["Statement", ">Runs", ">Total time", ">Average", ">Longest", ">Rows", ">From memory"]}>
            {data.items.map((q) => (
              <Statement key={`${q.id} ${q.role}`} query={q} />
            ))}
          </Table>
        </div>
      )}
    </>
  );
}

function Statement({ query: q }: { query: Query }) {
  const [whole, setWhole] = useState(false);
  const long = q.text.length > 120 || q.text.includes("\n");
  return (
    <tr className="[&>td]:text-right [&>td]:whitespace-nowrap [&>td]:tabular-nums">
      <th scope="row" className="min-w-72 font-normal">
        <code className={cn("block font-mono text-xs break-words", whole ? "whitespace-pre-wrap" : "line-clamp-2")}>{q.text}</code>
        <span className="mt-1 flex gap-3 text-xs text-muted-foreground">
          {q.role && <span>{q.role}</span>}
          {long && (
            <button type="button" aria-expanded={whole} onClick={() => setWhole(!whole)} className="cursor-pointer rounded-sm underline underline-offset-4 hover:text-foreground">
              {whole ? "Show less" : "Show all of it"}
            </button>
          )}
        </span>
      </th>
      <td>{count(q.calls)}</td>
      <td>{took(q.totalMilliseconds)}</td>
      <td>{took(q.meanMilliseconds)}</td>
      <td>{took(q.maxMilliseconds)}</td>
      <td>{count(q.rows)}</td>
      <td>{q.cacheHitPercent === undefined ? "" : `${q.cacheHitPercent.toLocaleString("en", { maximumFractionDigits: 1 })}%`}</td>
    </tr>
  );
}
