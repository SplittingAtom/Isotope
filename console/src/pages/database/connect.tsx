import { type ReactNode, useState } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { type Credential, type Database, type PersonalCredential, said, saidOther } from "../../api/client";
import { useAdmitted, useBecomeSuperuser, useConnectionOptions, useCredentials, useIssue, useIssuePersonal, useRevoke, useRotate } from "../../api/connect";
import { isBusy, useChangeDatabase, useMe } from "../../api/queries";
import { range, spoken } from "../../lib/range";
import { thingStatus } from "../../lib/status";
import { access, accessLabel, at } from "../../lib/words";
import { Address } from "../../ui/address";
import { Button } from "../../ui/button";
import { CopyButton } from "../../ui/copy";
import { Confirm } from "../../ui/dialog";
import { Choice, Field, Input } from "../../ui/field";
import { Cancel, Form, FormDialog } from "../../ui/form";
import { Panel } from "../../ui/panel";
import { Problem } from "../../ui/problem";
import { Refused } from "../../ui/refused";
import { Status } from "../../ui/status";
import { Actions, Table } from "../../ui/table";
import { useThis } from "./database";

type Access = Exclude<Credential["access"], "superuser">;
const accesses = Object.entries(access).map(([value, { label, about }]) => ({ value, label, about }));

/** How to get at a database: for applications in the cluster, and for a person's own computer. */
export function ConnectPage() {
  const db = useThis();
  return (
    <div className="max-w-4xl space-y-10">
      <title>{`Connect to ${db.name} · Isotope`}</title>
      {db.sqlAccess !== "none" && (
        <p className="text-sm">
          To look at the data, nothing has to be set up:{" "}
          <Link to="../sql" className="underline underline-offset-4">
            run SQL here
          </Link>
          .
        </p>
      )}
      <Part title="Addresses inside the cluster" about="Applications in the cluster use these. They never change. Only a namespace with a credential gets through to them.">
        <Panel className="p-5">
          {db.endpoints ? (
            <dl className="space-y-4">
              <Address label="Pooled" about="For applications" address={db.endpoints.pooled} />
              <Address label="Direct" about="For migrations and tools that need a session of their own" address={db.endpoints.direct} />
              {db.endpoints.readOnly && <Address label="Read only" about="The replicas" address={db.endpoints.readOnly} />}
            </dl>
          ) : (
            <p className="text-sm text-muted-foreground">They are here once the database has been created.</p>
          )}
        </Panel>
      </Part>
      <Credentials db={db} />
      <Outside db={db} />
      <Superuser db={db} />
    </div>
  );
}

function Part({ title, about, action, children }: { title: string; about: string; action?: ReactNode; children: ReactNode }) {
  return (
    <section aria-label={title}>
      <div className="mb-3 flex flex-wrap items-end justify-between gap-3">
        <div>
          <h2 className="font-display text-lg font-medium">{title}</h2>
          <p className="max-w-prose text-sm text-pretty text-muted-foreground">{about}</p>
        </div>
        {action}
      </div>
      {children}
    </section>
  );
}

function Credentials({ db }: { db: Database }) {
  const credentials = useCredentials(db);
  const rotate = useRotate(db);
  const revoke = useRevoke(db);
  const [issuing, setIssuing] = useState(false);
  const [asked, setAsked] = useState<{ what: "rotate" | "revoke"; credential: Credential }>();
  const doing = asked?.what === "rotate" ? rotate : revoke;
  const ask = (what: "rotate" | "revoke", credential: Credential) => {
    rotate.reset();
    revoke.reset();
    setAsked({ what, credential });
  };
  return (
    <Part
      title="Credentials"
      about="Each application has one of its own. Its password goes into a Secret in the application's namespace, and is shown to nobody."
      action={
        db.canManage && (
          <Button intent="primary" onClick={() => setIssuing(true)}>
            Issue a credential
          </Button>
        )
      }
    >
      {credentials.error && !credentials.data ? (
        <Problem error={credentials.error} retry={() => void credentials.refetch()} />
      ) : !credentials.data ? (
        <div role="status" aria-label="Loading" />
      ) : credentials.data.length === 0 ? (
        <Panel className="p-5 text-sm text-muted-foreground">Nobody has a credential for this database yet.</Panel>
      ) : (
        <Table label="Credentials" head={["Name", "For", "Can", "State", ...(db.canManage ? ["(What to do)"] : [])]}>
          {credentials.data.map((c) => (
            <tr key={c.name}>
              <th scope="row" className="font-medium">
                {c.name}
              </th>
              <td>
                {c.application ? (
                  <>
                    Secret <code className="font-mono text-xs">{c.application.secretName || c.name}</code> in {c.application.namespace}
                  </>
                ) : (
                  <>
                    {c.person?.name || "A person"}
                    {c.expiresAt && <span className="block text-xs text-muted-foreground">until {at(c.expiresAt)}</span>}
                  </>
                )}
              </td>
              <td>{accessLabel(c.access)}</td>
              <td>
                <Status {...thingStatus(c.status)} />
                {c.status.phase === "Failed" && <p className="max-w-xs text-xs text-pretty text-muted-foreground">{c.status.message}</p>}
              </td>
              {db.canManage && (
                <Actions>
                  {c.application && (
                    <Button intent="quiet" aria-label={`Rotate ${c.name}`} onClick={() => ask("rotate", c)}>
                      Rotate
                    </Button>
                  )}
                  <Button intent="quiet" aria-label={`Revoke ${c.name}`} onClick={() => ask("revoke", c)}>
                    Revoke
                  </Button>
                </Actions>
              )}
            </tr>
          ))}
        </Table>
      )}
      <FormDialog open={issuing} onClose={() => setIssuing(false)} title="Issue a credential" about="For one application in the cluster.">
        <Issue db={db} onDone={() => setIssuing(false)} />
      </FormDialog>
      <Confirm
        open={!!asked}
        onClose={() => setAsked(undefined)}
        title={asked?.what === "rotate" ? `Replace the password of ${asked.credential.name}?` : `Revoke ${asked?.credential.name ?? ""}?`}
        action={asked?.what === "rotate" ? "Replace password" : "Revoke credential"}
        destructive={asked?.what === "revoke"}
        busy={doing.isPending}
        error={doing.error?.message}
        onConfirm={() => asked && doing.mutate(asked.credential, { onSuccess: () => setAsked(undefined) })}
      >
        {asked?.what === "rotate"
          ? "The Secret gets the new password. The application has to read it again, which most do when they start. Until then its new connections are refused."
          : "Its connections are closed at once, and its Secret is removed. What it made in the database stays."}
      </Confirm>
    </Part>
  );
}

function Issue({ db, onDone }: { db: Database; onDone: () => void }) {
  const { data: me } = useMe();
  const admitted = useAdmitted();
  const issue = useIssue(db);
  const [name, setName] = useState("");
  const [can, setCan] = useState<Access>("read-write");
  const [chosen, setNamespace] = useState("");
  const [secret, setSecret] = useState("");
  if (admitted.error && !admitted.data) return <Problem error={admitted.error} retry={() => void admitted.refetch()} />;
  if (!admitted.data) return <div role="status" aria-label="Loading" />;
  if (admitted.data.length === 0) {
    return (
      <p className="text-sm">
        No namespace accepts credentials yet. {me?.administrator ? <Link to="/administration/namespaces" className="underline underline-offset-4">Admit one</Link> : "A platform administrator can admit one."}
      </p>
    );
  }
  const namespace = chosen || (admitted.data.length === 1 ? (admitted.data[0] ?? "") : "");
  return (
    <Form
      action="Issue credential"
      doing="Issuing"
      busy={issue.isPending}
      ready={!!name && !!namespace}
      error={issue.error}
      fields={["name", "application.secretName", "application.namespace"]}
      cancel={<Cancel />}
      onSubmit={() =>
        issue.mutate(
          { name, access: can, application: { namespace, secretName: secret || undefined } },
          {
            onSuccess: (made) => {
              toast.success(`The Secret is ${made.application?.secretName ?? name} in ${namespace}`);
              onDone();
            },
          },
        )
      }
    >
      <Field label="Name" hint="Such as the application it is for." error={said(issue.error, "name")}>
        <Input value={name} onValueChange={setName} maxLength={58} />
      </Field>
      <Field label="Can">
        <Choice options={accesses} value={can} onChange={(next) => setCan(next as Access)} />
      </Field>
      <Field label="Namespace of the application" hint="Those that a platform administrator has admitted." error={said(issue.error, "application.namespace")}>
        <Choice options={admitted.data.map((n) => ({ value: n, label: n }))} value={namespace} onChange={setNamespace} />
      </Field>
      <Field label="Name of the Secret" hint="Left empty, it is the name above." error={said(issue.error, "application.secretName")}>
        <Input value={secret} onValueChange={setSecret} placeholder={name} />
      </Field>
    </Form>
  );
}

function Outside({ db }: { db: Database }) {
  const options = useConnectionOptions();
  const on = db.exposure.external;
  return (
    <Part title="Your own computer" about="A desktop tool connects from outside the cluster. That is off until it is switched on for this database, and then works only from the addresses on its list.">
      <Panel className="space-y-6 p-5">
        {options.error && !options.data ? (
          <Problem error={options.error} retry={() => void options.refetch()} />
        ) : !options.data ? (
          <div role="status" aria-label="Loading" />
        ) : (
          <>
            {!on && (
              <p className="text-sm text-pretty">
                {!options.data.externalAccess
                  ? "This installation does not offer access from outside the cluster. That is decided where Isotope is installed."
                  : db.canManage
                    ? "Access from outside is off, so a desktop tool cannot connect. Add your address to switch it on."
                    : "Access from outside is off, so a desktop tool cannot connect. An owner of the project, or the member who created the database, can switch it on."}
              </p>
            )}
            {(on || options.data.externalAccess) && <Addresses db={db} mine={options.data.address} />}
            {on && <Personal db={db} hours={options.data.credentialHours} most={options.data.maxCredentialHours} />}
          </>
        )}
      </Panel>
    </Part>
  );
}

function Addresses({ db, mine }: { db: Database; mine?: string }) {
  const on = db.exposure.external;
  const list = (on && db.exposure.allowedAddresses) || [];
  const [other, setOther] = useState("");
  const [closing, setClosing] = useState(false);
  const change = useChangeDatabase(db, () => toast.success("Saved"));
  const disabled = isBusy(db) || change.isPending;
  const allow = (addresses: string[], done?: () => void) => change.mutate({ exposure: { external: addresses.length > 0, allowedAddresses: addresses } }, { onSuccess: done });
  const typed = range(other);
  return (
    <div className="space-y-4">
      {on && (
        <>
          {db.endpoints?.external ? (
            <dl>
              <Address label="Outside" about="For the addresses below" address={db.endpoints.external} />
            </dl>
          ) : (
            <p role="status" className="text-sm text-muted-foreground">
              The address for outside is being made.
            </p>
          )}
          <ul aria-label="Allowed addresses" className="divide-y rounded-md border">
            {list.map((address) => (
              <li key={address} className="flex min-h-11 items-center justify-between gap-3 px-3 py-1">
                <span className="font-mono text-sm break-all">
                  {spoken(address)}
                  {address === mine && <span className="font-sans text-muted-foreground"> · where you are now</span>}
                </span>
                {db.canManage && list.length > 1 && (
                  <Button intent="quiet" disabled={disabled} aria-label={`Remove ${spoken(address)}`} onClick={() => allow(list.filter((a) => a !== address))}>
                    Remove
                  </Button>
                )}
              </li>
            ))}
          </ul>
        </>
      )}
      {db.canManage && (
        <>
          {mine && !list.includes(mine) && (
            <Button intent={on ? "secondary" : "primary"} disabled={disabled} onClick={() => allow([...list, mine])}>
              Add my current address, {spoken(mine)}
            </Button>
          )}
          <form
            noValidate
            className="flex flex-wrap items-end gap-2"
            onSubmit={(event) => {
              event.preventDefault();
              if (typed && !disabled) allow([...new Set([...list, typed])], () => setOther(""));
            }}
          >
            <Field label="Another address, or a range" className="w-64">
              <Input value={other} onValueChange={setOther} placeholder="203.0.113.0/24" className="font-mono" />
            </Field>
            <Button type="submit" disabled={!typed || disabled}>
              Add
            </Button>
          </form>
          <Refused>{closing ? undefined : saidOther(change.error)}</Refused>
          {on && (
            <Button
              disabled={disabled}
              onClick={() => {
                change.reset();
                setClosing(true);
              }}
            >
              Switch off access from outside
            </Button>
          )}
          <Confirm open={closing} onClose={() => setClosing(false)} title="Switch off access from outside?" action="Switch off" busy={change.isPending} error={closing ? change.error?.message : undefined} onConfirm={() => allow([], () => setClosing(false))}>
            Nobody can connect from outside the cluster any more, and the list of addresses is cleared. A connection that is open stays until it ends, or until its credential is revoked.
          </Confirm>
        </>
      )}
    </div>
  );
}

function Personal({ db, hours, most }: { db: Database; hours: number; most: number }) {
  // The password is kept here only, so that leaving the page is the end of it.
  const [issued, setIssued] = useState<PersonalCredential>();
  const issue = useIssuePersonal(db);
  const [can, setCan] = useState<Access>("read-only");
  const [life, setLife] = useState(String(hours));
  if (!db.canManage) return null;
  if (issued) return <Shown credential={issued} onDone={() => setIssued(undefined)} />;
  return (
    <div className="border-t pt-5">
      <h3 className="mb-3 text-sm font-medium">Get a connection string</h3>
      <Form
        action="Show me a connection string"
        doing="Making it"
        busy={issue.isPending}
        ready={!!db.endpoints?.external && !isBusy(db) && Number(life) > 0}
        error={issue.error}
        fields={["hours"]}
        onSubmit={() => issue.mutate({ access: can, hours: Number(life) }, { onSuccess: setIssued })}
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="You can">
            <Choice options={accesses} value={can} onChange={(next) => setCan(next as Access)} />
          </Field>
          <Field label="Ends after, in hours" hint={`${most} at most.`} error={said(issue.error, "hours")}>
            <Input inputMode="numeric" value={life} onValueChange={setLife} className="tabular-nums" />
          </Field>
        </div>
      </Form>
    </div>
  );
}

/** Break-glass: what no other access can do, for an administrator, one database and a short time. */
function Superuser({ db }: { db: Database }) {
  const { data: me } = useMe();
  const [issued, setIssued] = useState<PersonalCredential>();
  const [asking, setAsking] = useState(false);
  const [life, setLife] = useState("1");
  const become = useBecomeSuperuser(db);
  const hours = Number(life);
  if (!me?.administrator) return null;
  return (
    <Part title="Superuser access" about="For an emergency that no other access can solve. It is for you alone and this database only, lasts a day at most, and is in the database's history and the audit trail.">
      <Panel className="p-5">
        {issued ? (
          <Shown credential={issued} onDone={() => setIssued(undefined)} />
        ) : !db.endpoints?.external ? (
          <p className="text-sm text-muted-foreground">It needs access from outside the cluster, which is off for this database.</p>
        ) : (
          <form
            noValidate
            className="flex flex-wrap items-end gap-2"
            onSubmit={(event) => {
              event.preventDefault();
              become.reset();
              setAsking(true);
            }}
          >
            <Field label="Ends after, in hours" hint="24 at most." className="w-48">
              <Input inputMode="numeric" value={life} onValueChange={setLife} className="tabular-nums" />
            </Field>
            <Button type="submit" intent="destructive" disabled={isBusy(db) || !Number.isInteger(hours) || hours < 1 || hours > 24}>
              Become a superuser
            </Button>
          </form>
        )}
        <Confirm
          open={asking}
          onClose={() => setAsking(false)}
          title={`Become a superuser of ${db.name}?`}
          action="Become a superuser"
          destructive
          typing={db.name}
          busy={become.isPending}
          error={become.error?.message}
          onConfirm={() =>
            become.mutate(hours, {
              onSuccess: (made) => {
                setIssued(made);
                setAsking(false);
              },
            })
          }
        >
          A superuser can change and remove everything in the database, also what Isotope needs to look after it. What you change stays when the access ends.
        </Confirm>
      </Panel>
    </Part>
  );
}

function Shown({ credential, onDone }: { credential: PersonalCredential; onDone: () => void }) {
  const parts: [string, string][] = [
    ["Host", credential.host],
    ["Port", credential.port],
    ["Database", new URL(credential.uri).pathname.slice(1)],
    ["User", credential.user],
    ["Password", credential.password],
  ];
  return (
    <section aria-label="Your connection string" className="space-y-4 border-t pt-5">
      <div>
        <p className="text-sm font-medium">This is the only time that the password is shown. Copy the line into your desktop tool now.</p>
        {credential.expiresAt && <p className="text-sm text-muted-foreground">It works until {at(credential.expiresAt)}.</p>}
      </div>
      <p className="flex items-center gap-1 rounded-md border bg-background px-3 py-1">
        <code className="min-w-0 flex-1 font-mono text-xs break-all" data-testid="connection-string">
          {credential.uri}
        </code>
        <CopyButton text={credential.uri} what="the connection string" />
      </p>
      <dl className="grid grid-cols-[auto_1fr] items-center gap-x-6 text-sm">
        {parts.map(([name, value]) => (
          <div key={name} className="contents">
            <dt className="text-muted-foreground">{name}</dt>
            <dd className="flex items-center gap-1">
              <span className="min-w-0 font-mono text-xs break-all">{value}</span>
              <CopyButton text={value} what={`the ${name.toLowerCase()}`} />
            </dd>
          </div>
        ))}
        <dt className="text-muted-foreground">TLS</dt>
        <dd className="py-2">Required</dd>
      </dl>
      <Button intent="primary" onClick={onDone}>
        Done
      </Button>
    </section>
  );
}
