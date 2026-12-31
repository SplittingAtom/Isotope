import { Link } from "react-router";
import type { Operation } from "../../api/client";
import { useOperations } from "../../api/insight";
import { lasted } from "../../lib/moment";
import { operationStatus } from "../../lib/status";
import { at, capital, operations } from "../../lib/words";
import { Button } from "../../ui/button";
import { Empty } from "../../ui/panel";
import { Problem } from "../../ui/problem";
import { Status } from "../../ui/status";
import { Table } from "../../ui/table";
import { useThis } from "./database";

export function HistoryPage() {
  const db = useThis();
  const { data, error, refetch, hasNextPage, fetchNextPage, isFetchingNextPage } = useOperations(db);
  if (error && !data) return <Problem error={error} retry={() => void refetch()} />;
  // One that ends while the pages are read can be on two of them.
  const all = [...new Map(data?.pages.flatMap(({ items }) => items).map((o) => [o.name, o])).values()];
  return (
    <>
      <title>{`History of ${db.name} · Isotope`}</title>
      {!data ? (
        <div role="status" aria-label="Loading" />
      ) : all.length === 0 ? (
        <Empty title="Nothing was done yet" />
      ) : (
        <Table label="History" head={["What", "Outcome", "Asked for by", "Started", "Took"]}>
          {all.map((o) => (
            <Entry key={o.name} operation={o} />
          ))}
        </Table>
      )}
      {hasNextPage && (
        <div className="mt-4 text-center">
          <Button disabled={isFetchingNextPage} onClick={() => void fetchNextPage()}>
            Show earlier ones
          </Button>
        </div>
      )}
    </>
  );
}

/** Who asked, in words. Not everything is asked for by a person. */
function Requester({ requester: { kind, name, agent } }: Pick<Operation, "requester">) {
  if (kind === "system") return "Isotope";
  if (kind === "administrator") return "An administrator, in Kubernetes";
  return (
    <>
      {name}
      {agent && <span className="block text-xs text-muted-foreground">Through the agent {agent}</span>}
    </>
  );
}

function Entry({ operation: o }: { operation: Operation }) {
  return (
    <tr>
      <th scope="row" className="font-medium">
        {o.type === "major-upgrade" ? (
          <Link to={`../upgrades/${o.name}`} className="rounded-sm underline underline-offset-4">
            {operations[o.type]}
          </Link>
        ) : (
          (operations[o.type] ?? capital(o.type))
        )}
        {o.message && (o.phase !== "Succeeded" || o.type.startsWith("superuser")) && <p className="mt-0.5 max-w-prose text-xs font-normal text-pretty text-muted-foreground">{o.message}</p>}
      </th>
      <td>
        <Status {...operationStatus(o.phase)} />
      </td>
      <td>
        <Requester requester={o.requester} />
      </td>
      <td className="whitespace-nowrap">{o.startedAt ? at(o.startedAt) : "Not yet"}</td>
      <td className="whitespace-nowrap tabular-nums">{o.startedAt && o.finishedAt ? lasted(Math.max(0, Math.round((Date.parse(o.finishedAt) - Date.parse(o.startedAt)) / 1000))) : ""}</td>
    </tr>
  );
}
