import { Play, Square } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { useLimits } from "../../api/admin";
import { type Database, Refusal, type SQLResult, type Statement } from "../../api/client";
import { useRunSQL, useSchema, useStatements } from "../../api/sql";
import { cn } from "../../lib/cn";
import { completions, isNumber, placeOf } from "../../lib/sql";
import { at, capital } from "../../lib/words";
import { Button } from "../../ui/button";
import { Editor, type EditorHandle } from "../../ui/editor";
import { Switch } from "../../ui/field";
import { Empty, Panel } from "../../ui/panel";
import { Problem } from "../../ui/problem";
import { Table } from "../../ui/table";
import { useThis } from "./database";

const count = (n: number) => n.toLocaleString("en");
const rowsOf = (n: number) => `${count(n)} ${n === 1 ? "row" : "rows"}`;
const took = (ms: number) => (ms < 1_000 ? `${ms.toLocaleString("en", { maximumSignificantDigits: 2 })} ms` : `${(ms / 1_000).toLocaleString("en", { maximumFractionDigits: 1 })} s`);

/** What was typed for each database, until the console is closed. It is kept nowhere else. */
const drafts = new Map<string, string>();

export function SQLPage() {
  const db = useThis();
  return (
    <>
      <title>{`SQL in ${db.name} · Isotope`}</title>
      {db.sqlAccess === "none" ? (
        <Empty title="You cannot run SQL here">That needs the role member or owner in the project {db.project}. An owner of the project can give it to you.</Empty>
      ) : (
        <Runner key={`${db.project}/${db.name}`} db={db} />
      )}
    </>
  );
}

function Runner({ db }: { db: Database }) {
  const name = `${db.project}/${db.name}`;
  const [draft, setDraft] = useState(drafts.get(name) ?? "");
  const [selected, setSelected] = useState(false);
  const [changes, setChanges] = useState(false);
  const [wrong, setWrong] = useState<number>();
  const editor = useRef<EditorHandle>(null);
  const stop = useRef<AbortController>(null);
  const run = useRunSQL(db);
  const limits = useLimits().data?.inForce;
  const schema = useSchema(db, db.state === "running").data;
  const tables = useMemo(() => (schema ? completions(schema) : {}), [schema]);
  const stopped = run.isError && run.variables.signal.aborted;
  const start = () => {
    const chosen = editor.current?.chosen();
    if (!chosen?.text.trim() || run.isPending) return;
    stop.current = new AbortController();
    setWrong(undefined);
    run.mutate(
      { statement: chosen.text, allowChanges: changes, signal: stop.current.signal },
      { onError: (error) => error instanceof Refusal && error.position && setWrong(chosen.from + placeOf(chosen.text, error.position)) },
    );
  };
  return (
    <div className="space-y-6">
      <section aria-label="Statement" className="space-y-3">
        <Editor
          label="SQL"
          value={draft}
          onChange={(text) => {
            drafts.set(name, text);
            setDraft(text);
          }}
          onSelect={setSelected}
          onRun={start}
          schema={tables}
          ref={editor}
        />
        <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
          {run.isPending ? (
            <Button onClick={() => stop.current?.abort()}>
              <Square aria-hidden />
              Cancel
            </Button>
          ) : (
            <Button intent="primary" disabled={!draft.trim()} onClick={start} aria-keyshortcuts="Control+Enter Meta+Enter">
              <Play aria-hidden />
              {selected ? "Run the selection" : "Run"}
            </Button>
          )}
          {db.sqlAccess !== "read-only" && <Switch label="Allow changes" checked={changes} onChange={setChanges} />}
          {limits && (
            <p className="text-sm text-muted-foreground">
              One statement at a time, up to {rowsOf(limits.sqlMaxRows ?? 0)} and {limits.sqlTimeoutSeconds} seconds.
            </p>
          )}
        </div>
        <p className="max-w-prose text-sm text-pretty text-muted-foreground">
          {changes ? changing[db.sqlAccess] : db.sqlAccess === "read-only" ? "You can read here. Whoever manages the database can let you change data too." : "It can only read until you allow changes."} Every statement is recorded with your name.
        </p>
      </section>
      <section aria-label="Result" aria-live="polite" aria-busy={run.isPending}>
        {run.isPending ? (
          <p className="text-sm text-muted-foreground">Running</p>
        ) : stopped ? (
          <p className="text-sm">You cancelled it.</p>
        ) : run.error ? (
          <div role="alert" className="space-y-2 rounded-md border border-destructive px-4 py-3 text-sm">
            <p className="text-pretty break-words whitespace-pre-wrap">{capital(run.error.message)}</p>
            {wrong !== undefined && <Button onClick={() => editor.current?.goTo(wrong)}>Go to where it is</Button>}
          </div>
        ) : run.data ? (
          <Result key={run.submittedAt} result={run.data} />
        ) : null}
      </section>
      <Recent db={db} onUse={(text) => editor.current?.replace(text)} />
    </div>
  );
}

const changing: Record<Database["sqlAccess"], string> = {
  none: "",
  "read-only": "",
  "read-write": "It can change the data in the tables, and takes effect at once.",
  owner: "It can change data and tables, and takes effect at once.",
};

/** How many rows are drawn at first, and how many more each time. */
const some = 100;

function Result({ result: r }: { result: SQLResult }) {
  const [shown, setShown] = useState(some);
  const summary = `${r.columns.length > 0 ? rowsOf(r.rows.length) : r.command} in ${took(r.durationMilliseconds)}`;
  return (
    <div className="space-y-3">
      <p className="text-sm">
        {summary}
        {r.columns.length > 0 && !r.command.startsWith("SELECT") && <span className="text-muted-foreground"> · {r.command}</span>}
      </p>
      {r.truncated && <p className="border-l-2 border-status-warning pl-3 text-sm text-pretty">{r.message}</p>}
      {r.columns.length > 0 && (
        <Panel className="relative max-h-[36rem] overflow-auto" aria-label="Rows" tabIndex={0}>
          <table className="text-left font-mono text-xs">
            <thead className="sticky top-0 bg-card">
              <tr>
                {r.columns.map((c, i) => (
                  // Two columns can have the same name.
                  <th key={i} scope="col" className={cn("border-b px-3 py-2 font-medium whitespace-nowrap", isNumber(c.type) && "text-right")}>
                    {c.name}
                    {c.type && <span className="block font-normal text-muted-foreground">{c.type}</span>}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody className="[&>tr]:border-b [&>tr]:last:border-0">
              {r.rows.slice(0, shown).map((row, n) => (
                <tr key={n}>
                  {row.map((value, i) => (
                    <td key={i} className={cn("max-w-md px-3 py-1.5 align-top", isNumber(r.columns[i]?.type) && "text-right tabular-nums")}>
                      <Value value={value} />
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
          {r.rows.length > shown && (
            <div className="p-3">
              <Button onClick={() => setShown(shown + 5 * some)}>Show more rows</Button>
            </div>
          )}
        </Panel>
      )}
    </div>
  );
}

function Value({ value }: { value: string | null }) {
  const [whole, setWhole] = useState(false);
  if (value === null) return <span className="text-muted-foreground italic">null</span>;
  if (value.length <= 200) return <span className="break-words whitespace-pre-wrap">{value}</span>;
  return (
    <>
      <span className="break-words whitespace-pre-wrap">{whole ? value : `${value.slice(0, 200)}…`}</span>{" "}
      <button type="button" aria-expanded={whole} onClick={() => setWhole(!whole)} className="cursor-pointer rounded-sm font-sans text-muted-foreground underline underline-offset-4 hover:text-foreground">
        {whole ? "Less" : "All of it"}
      </button>
    </>
  );
}

const outcomes: Record<Statement["outcome"], string> = { started: "Running, or its end was not recorded", done: "Done", refused: "Refused", failed: "Failed" };

function Recent({ db, onUse }: { db: Database; onUse: (text: string) => void }) {
  const { data, error, refetch, hasNextPage, fetchNextPage, isFetchingNextPage } = useStatements(db);
  const all = data?.pages.flatMap(({ items }) => items) ?? [];
  if (error && !data) return <Problem error={error} retry={() => void refetch()} />;
  if (all.length === 0) return null;
  return (
    <section aria-label="Statements before">
      <h2 className="font-display text-lg font-medium">{db.sqlAccess === "owner" ? "What was run" : "What you ran"}</h2>
      <p className="mb-3 text-sm text-pretty text-muted-foreground">
        Results are not kept.
        {db.canManage && (
          <>
            {" "}
            Who may change data is in the{" "}
            <Link to="../settings" className="underline underline-offset-4">
              settings
            </Link>
            .
          </>
        )}
      </p>
      <Table label="Statements before" head={["Statement", "By", "Outcome", ">Rows", ">Took", "(What to do)"]}>
        {all.map((s, i) => (
          <tr key={`${s.at} ${i}`}>
            <th scope="row" className="min-w-72 font-normal">
              <code className="line-clamp-3 font-mono text-xs break-words whitespace-pre-wrap">{s.statement}</code>
            </th>
            <td className="whitespace-nowrap">
              {s.person.name || s.person.id}
              {s.agent && <span className="block text-xs text-muted-foreground">Through the agent {s.agent}</span>}
              <span className="block text-xs text-muted-foreground">{at(s.at)}</span>
            </td>
            <td className="min-w-40">
              {outcomes[s.outcome]}
              {s.message && <span className="block text-xs text-pretty text-muted-foreground">{s.message}</span>}
              {s.access && s.access !== "read-only" && <span className="block text-xs text-muted-foreground">With changes allowed</span>}
            </td>
            <td className="text-right tabular-nums">{s.outcome === "done" ? count(s.rowCount) : ""}</td>
            <td className="text-right whitespace-nowrap tabular-nums">{s.outcome === "done" ? took(s.durationMilliseconds) : ""}</td>
            <td className="w-0">
              <Button intent="quiet" className="-my-1.5" onClick={() => onUse(s.statement)}>
                Use again
              </Button>
            </td>
          </tr>
        ))}
      </Table>
      {hasNextPage && (
        <div className="mt-4 text-center">
          <Button disabled={isFetchingNextPage} onClick={() => void fetchNextPage()}>
            Show earlier ones
          </Button>
        </div>
      )}
    </section>
  );
}
