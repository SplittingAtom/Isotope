import { Link, useParams } from "react-router";
import type { AuditEntry } from "../api/client";
import { useAudit } from "../api/insight";
import { outcomeStatus } from "../lib/status";
import { at, capital } from "../lib/words";
import { Button } from "../ui/button";
import { Empty, PageHeader } from "../ui/panel";
import { Problem } from "../ui/problem";
import { Status } from "../ui/status";
import { Table } from "../ui/table";
import { Intro } from "./admin/admin";

/** Who did what in the whole installation, for platform administrators. */
export function AuditPage() {
  return (
    <>
      <Intro title="Audit trail">Everything that people and agents did or tried in this installation, latest first. Nobody can change it here.</Intro>
      <Trail />
    </>
  );
}

/** The same for one project, for everybody with a role in it. */
export function ProjectAuditPage() {
  const { project = "" } = useParams();
  return (
    <>
      <title>{`Audit trail of ${project} · Isotope`}</title>
      <Link to={`/projects/${project}`} className="rounded-sm text-sm text-muted-foreground underline-offset-4 hover:underline">
        {project}
      </Link>
      <PageHeader title={`Audit trail of ${project}`}>Everything that people and agents did or tried in this project, latest first.</PageHeader>
      <Trail project={project} />
    </>
  );
}

function Trail({ project }: { project?: string }) {
  const { data, error, refetch, hasNextPage, fetchNextPage, isFetchingNextPage } = useAudit(project);
  if (error && !data) return <Problem error={error} retry={() => void refetch()} />;
  if (!data) return <div role="status" aria-label="Loading" />;
  const all = data.pages.flatMap(({ items }) => items);
  if (all.length === 0) return <Empty title="Nothing was done yet" />;
  return (
    <>
      <Table label="Audit trail" head={["What", "Where", "Outcome", "Who", "When"]}>
        {all.map((entry, i) => (
          <Entry key={`${entry.at} ${i}`} entry={entry} whole={project === undefined} />
        ))}
      </Table>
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

function Entry({ entry: e, whole }: { entry: AuditEntry; whole: boolean }) {
  const place = [whole && e.project, e.database, e.target].filter(Boolean).join(" / ");
  return (
    <tr>
      <th scope="row" className="font-medium">
        {capital(e.action.replaceAll("-", " "))}
        {e.detail && <p className="mt-0.5 max-w-prose text-xs font-normal text-pretty break-words text-muted-foreground">{e.detail}</p>}
      </th>
      <td className="break-words">{place}</td>
      <td>
        <Status {...outcomeStatus(e.outcome)} />
        {e.message && <p className="mt-0.5 max-w-prose text-xs text-pretty text-muted-foreground">{e.message}</p>}
      </td>
      <td>
        {e.person.name || e.person.id}
        {e.agent && <span className="block text-xs text-muted-foreground">Through the agent {e.agent}</span>}
      </td>
      <td className="whitespace-nowrap">{at(e.at)}</td>
    </tr>
  );
}
