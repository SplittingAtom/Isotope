import { useState } from "react";
import { useCreateToken, useRevokeToken, useTokens } from "../api/agents";
import { type IssuedToken, said, type Token } from "../api/client";
import { useDatabases, useMe, useProjects } from "../api/queries";
import { type AgentClient, clients, mcpAddress } from "../lib/agents";
import { at } from "../lib/words";
import { Button } from "../ui/button";
import { CopyButton } from "../ui/copy";
import { Confirm } from "../ui/dialog";
import { Choice, Field, Input, Switch } from "../ui/field";
import { Form } from "../ui/form";
import { Empty, PageHeader, Panel } from "../ui/panel";
import { Problem } from "../ui/problem";
import { Actions, Table } from "../ui/table";

const lives = [
  { value: "1", label: "1 day" },
  { value: "7", label: "7 days" },
  { value: "30", label: "30 days" },
  { value: "90", label: "90 days" },
  { value: "365", label: "1 year" },
];

/** Where a person gives an agent access, and takes it back. */
export function AgentsPage() {
  // The token is kept here only, so that leaving the page is the end of it.
  const [issued, setIssued] = useState<IssuedToken>();
  const address = mcpAddress();
  return (
    <div className="mx-auto max-w-3xl space-y-10">
      <title>Agents · Isotope</title>
      <div>
        <PageHeader title="Connect an agent">
          An agent works with Isotope through its MCP server. It can do what you can do, less what you leave out here. It never sees the password of a database.
        </PageHeader>
        <Panel className="p-5" aria-label="Address of the MCP server">
          <p className="text-sm text-muted-foreground">Address of the MCP server</p>
          <p className="flex items-center gap-1">
            <code className="min-w-0 font-mono text-sm break-all">{address}</code>
            <CopyButton text={address} what="the address" />
          </p>
        </Panel>
      </div>
      <section aria-label="New access token">
        <h2 className="mb-3 font-display text-lg font-medium">{issued ? "Your new token" : "Create an access token"}</h2>
        {issued ? <Issued token={issued} address={address} onDone={() => setIssued(undefined)} /> : <Create onIssued={setIssued} />}
      </section>
      <section aria-label="Your access tokens">
        <h2 className="mb-3 font-display text-lg font-medium">Your access tokens</h2>
        <Tokens onRevoked={(id) => issued?.id === id && setIssued(undefined)} />
      </section>
    </div>
  );
}

function Create({ onIssued }: { onIssued: (token: IssuedToken) => void }) {
  const { data: me } = useMe();
  const projects = useProjects();
  const databases = useDatabases();
  const create = useCreateToken();
  const [name, setName] = useState("");
  const [chosen, setProject] = useState("");
  const [database, setDatabase] = useState("");
  const [readOnly, setReadOnly] = useState(false);
  const [days, setDays] = useState("30");
  if (projects.error && !projects.data) return <Problem error={projects.error} retry={() => void projects.refetch()} />;
  if (!projects.data || !me) return <div role="status" aria-label="Loading" />;
  if (projects.data.length === 0) return <Empty title="You have no project yet">A token is for one project. A platform administrator gives you a role in one.</Empty>;
  const project = chosen || (projects.data.length === 1 ? (projects.data[0]?.name ?? "") : "");
  const only = readOnly || me.readOnly;
  return (
    <Panel className="p-5">
      <Form
        action="Create token"
        doing="Creating"
        busy={create.isPending}
        ready={!!name.trim() && !!project}
        error={create.error}
        fields={["name", "expiresInDays"]}
        onSubmit={() =>
          create.mutate({ name: name.trim(), limits: { project, database: database || undefined, readOnly: only }, expiresInDays: Number(days) }, { onSuccess: onIssued })
        }
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Name" hint="Such as the agent it is for. It is in the history of what the agent does." error={said(create.error, "name")}>
            <Input value={name} onValueChange={setName} maxLength={100} />
          </Field>
          <Field label="Ends after" error={said(create.error, "expiresInDays")}>
            <Choice options={lives} value={days} onChange={setDays} />
          </Field>
          <Field label="Project">
            <Choice
              options={projects.data.map(({ name }) => ({ value: name, label: name }))}
              value={project}
              onChange={(next) => {
                setProject(next);
                setDatabase("");
              }}
            />
          </Field>
          <Field label="Database" hint="With one database, the agent cannot create others.">
            <Choice
              options={[{ value: "all", label: "All of the project" }, ...(databases.data ?? []).filter((db) => db.project === project).map(({ name }) => ({ value: `db:${name}`, label: name }))]}
              value={database ? `db:${database}` : "all"}
              onChange={(next) => setDatabase(next === "all" ? "" : next.slice(3))}
              disabled={!project}
            />
          </Field>
        </div>
        <Switch label="Reading only" hint={me.readOnly ? "You signed in for reading only, so your tokens are too." : "The agent can look at everything and change nothing."} checked={only} onChange={setReadOnly} disabled={me.readOnly} />
      </Form>
    </Panel>
  );
}

function Issued({ token, address, onDone }: { token: IssuedToken; address: string; onDone: () => void }) {
  const [client, setClient] = useState<AgentClient>();
  const now = client ?? clients[0];
  const settings = now?.settings(address, token.secret) ?? "";
  return (
    <Panel className="space-y-5 p-5">
      <div>
        <p className="text-sm font-medium">This is the only time that the token is shown. Copy it now, or the settings below, which have it in them.</p>
        <p className="mt-2 flex items-center gap-1 rounded-md border bg-background px-3 py-1">
          <code className="min-w-0 font-mono text-sm break-all" data-testid="token">
            {token.secret}
          </code>
          <CopyButton text={token.secret} what="the token" />
        </p>
      </div>
      <div>
        <Field label="Settings for" className="max-w-xs">
          <Choice options={clients.map(({ name }) => ({ value: name, label: name }))} value={now?.name ?? ""} onChange={(name) => setClient(clients.find((c) => c.name === name))} />
        </Field>
        <p className="mt-3 mb-2 text-sm text-muted-foreground">Put this in {now?.file}. Keep the file out of version control, because the token is in it.</p>
        <pre aria-label="Settings" tabIndex={0} className="overflow-x-auto rounded-md border bg-background p-4 font-mono text-xs">
          {settings}
        </pre>
        <p className="mt-3 text-sm text-muted-foreground">Another client needs the address above, and the token as a bearer token in the header Authorization.</p>
      </div>
      <div className="flex justify-end gap-2">
        <CopyButton text={settings} what="the settings" label="Copy settings" />
        <Button intent="primary" onClick={onDone}>
          Done
        </Button>
      </div>
    </Panel>
  );
}

function Tokens({ onRevoked }: { onRevoked: (id: string) => void }) {
  const tokens = useTokens();
  const revoke = useRevokeToken();
  const [asked, setAsked] = useState<Token>();
  if (tokens.error && !tokens.data) return <Problem error={tokens.error} retry={() => void tokens.refetch()} />;
  if (!tokens.data) return <div role="status" aria-label="Loading" />;
  if (tokens.data.length === 0) return <Empty title="You have no access tokens" />;
  return (
    <>
      <Table label="Your access tokens" head={["Name", "For", "Can", "Ends", "(What to do)"]}>
        {tokens.data.map((token) => (
          <tr key={token.id}>
            <th scope="row" className="font-medium">
              {token.name}
            </th>
            <td>
              {token.limits.project}
              {token.limits.database && ` / ${token.limits.database}`}
            </td>
            <td>{token.limits.readOnly ? "Read" : "What you can"}</td>
            <td className="whitespace-nowrap">{new Date(token.expiresAt) < new Date() ? "Ended" : at(token.expiresAt)}</td>
            <Actions>
              <Button
                intent="quiet"
                aria-label={`Revoke ${token.name}`}
                onClick={() => {
                  revoke.reset();
                  setAsked(token);
                }}
              >
                Revoke
              </Button>
            </Actions>
          </tr>
        ))}
      </Table>
      <Confirm
        open={!!asked}
        onClose={() => setAsked(undefined)}
        title={`Revoke ${asked?.name ?? ""}?`}
        action="Revoke token"
        destructive
        busy={revoke.isPending}
        error={revoke.error?.message}
        onConfirm={() =>
          asked &&
          revoke.mutate(asked, {
            onSuccess: () => {
              onRevoked(asked.id);
              setAsked(undefined);
            },
          })
        }
      >
        The agent that uses it loses its access at once. What it made stays.
      </Confirm>
    </>
  );
}
