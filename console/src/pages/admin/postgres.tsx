import { Plus } from "lucide-react";
import { useState } from "react";
import { usePublish } from "../../api/admin";
import { type Catalog, type CatalogExtension, type CatalogVersion, said } from "../../api/client";
import { useCatalog, useDatabases } from "../../api/queries";
import { Button } from "../../ui/button";
import { Confirm } from "../../ui/dialog";
import { Field, Input, Lines } from "../../ui/field";
import { Cancel, Form, FormDialog } from "../../ui/form";
import { Panel } from "../../ui/panel";
import { Actions, Table } from "../../ui/table";
import { Intro, Loaded } from "./admin";

const majors = ["18", "19"] as const;
type Editing = { major: string; extension?: CatalogExtension | "new" };

/** The catalog with one major version in place of what it has. */
const withVersion = (catalog: Catalog, version: CatalogVersion): Catalog => ({
  versions: [...catalog.versions.filter(({ major }) => major !== version.major), version].toSorted((a, b) => Number(a.major) - Number(b.major)),
});

export function PostgresPage() {
  const catalog = useCatalog();
  const databases = useDatabases().data ?? [];
  const [editing, setEditing] = useState<Editing>();
  const [removing, setRemoving] = useState<{ version: CatalogVersion; name: string }>();
  const publish = usePublish();
  const close = () => setEditing(undefined);
  return (
    <>
      <Intro title="Postgres versions and extensions">
        Databases use what is published here. A new minor version reaches each of them in its maintenance window, or earlier when an owner applies it.
      </Intro>
      <Loaded query={catalog}>
        {(all) => {
          const version = all.versions.find(({ major }) => major === editing?.major);
          return (
            <div className="space-y-6">
              {majors.map((major) => {
                const published = all.versions.find((v) => v.major === major);
                const behind = published ? databases.filter((db) => db.postgres.version === major && db.runningVersion && db.runningVersion !== published.version).length : 0;
                return (
                  <Panel key={major} className="p-5" aria-label={`Postgres ${major}`}>
                    <div className="flex flex-wrap items-start justify-between gap-4">
                      <div>
                        <h3 className="font-display text-lg font-medium">Postgres {major}</h3>
                        {published ? (
                          <>
                            <p className="text-sm">Version {published.version} is published.</p>
                            <p className="mt-1 text-xs break-all text-muted-foreground">{published.image}</p>
                            {behind > 0 && <p className="mt-1 text-sm text-muted-foreground">{behind === 1 ? "1 database runs" : `${behind} databases run`} another version, until its maintenance window.</p>}
                          </>
                        ) : (
                          <p className="text-sm text-muted-foreground">Not published. No new database can use it.</p>
                        )}
                      </div>
                      <Button aria-label={published ? `Publish another version of Postgres ${major}` : `Publish Postgres ${major}`} onClick={() => setEditing({ major })}>
                        {published ? "Publish another version" : "Publish"}
                      </Button>
                    </div>
                    {published && (
                      <details className="mt-4">
                        <summary className="w-fit cursor-pointer rounded-sm text-sm font-medium">{published.extensions?.length ?? 0} extensions on offer</summary>
                        <div className="mt-3 space-y-3">
                          <Table label={`Extensions of Postgres ${major}`} head={["Extension", "Comes from", "(Actions)"]}>
                            {(published.extensions ?? [])
                              .toSorted((a, b) => a.name.localeCompare(b.name))
                              .map((extension) => (
                                <tr key={extension.name}>
                                  <th scope="row" className="font-medium">
                                    {extension.name}
                                  </th>
                                  <td className="text-xs break-all text-muted-foreground">{extension.image || "Postgres itself"}</td>
                                  <Actions>
                                    <Button intent="quiet" aria-label={`Edit ${extension.name}`} onClick={() => setEditing({ major, extension })}>
                                      Edit
                                    </Button>
                                    <Button intent="quiet" aria-label={`Withdraw ${extension.name}`} onClick={() => setRemoving({ version: published, name: extension.name })}>
                                      Withdraw
                                    </Button>
                                  </Actions>
                                </tr>
                              ))}
                          </Table>
                          <Button onClick={() => setEditing({ major, extension: "new" })}>
                            <Plus aria-hidden />
                            Offer another extension
                          </Button>
                        </div>
                      </details>
                    )}
                  </Panel>
                );
              })}
              <FormDialog
                open={!!editing && !editing.extension}
                onClose={close}
                title={`Publish Postgres ${editing?.major}`}
                about="Use a standard image of the CloudNativePG project. Databases on this major version move to it in their maintenance windows."
              >
                {editing && <Version major={editing.major as CatalogVersion["major"]} catalog={all} version={version} done={close} />}
              </FormDialog>
              <FormDialog
                open={!!editing?.extension}
                onClose={close}
                title={editing?.extension === "new" ? "Offer an extension" : "Edit an extension"}
                about={`For databases on Postgres ${editing?.major}.`}
              >
                {editing?.extension && version && <Extension catalog={all} version={version} extension={editing.extension === "new" ? undefined : editing.extension} done={close} />}
              </FormDialog>
              <Confirm
                open={!!removing}
                onClose={() => {
                  setRemoving(undefined);
                  publish.reset();
                }}
                title={`Withdraw ${removing?.name}?`}
                action="Withdraw extension"
                busy={publish.isPending}
                error={publish.error?.message}
                onConfirm={() =>
                  removing &&
                  publish.mutate(withVersion(all, { ...removing.version, extensions: removing.version.extensions?.filter(({ name }) => name !== removing.name) }), {
                    onSuccess: () => setRemoving(undefined),
                  })
                }
              >
                Databases that use it keep it. No other database on Postgres {removing?.version.major} can enable it.
              </Confirm>
            </div>
          );
        }}
      </Loaded>
    </>
  );
}

/** The path that the API gives to a field of one version. */
const at = (catalog: Catalog, major: string, field: string) => `versions[${catalog.versions.findIndex((v) => v.major === major)}].${field}`;

function Version({ major, catalog, version, done }: { major: CatalogVersion["major"]; catalog: Catalog; version?: CatalogVersion; done: () => void }) {
  const publish = usePublish();
  const [minor, setMinor] = useState(version?.version ?? "");
  const [image, setImage] = useState(version?.image ?? "");
  const wanted = withVersion(catalog, { ...version, major, version: minor, image });
  const { error } = publish;
  const fields = [at(wanted, major, "version"), at(wanted, major, "image")] as const;
  return (
    <Form
      action="Publish"
      doing="Publishing"
      cancel={<Cancel />}
      busy={publish.isPending}
      ready={!!minor && !!image && (minor !== version?.version || image !== version.image)}
      error={error}
      fields={[...fields]}
      onSubmit={() => publish.mutate(wanted, { onSuccess: done })}
    >
      <Field label="Version" hint={`Such as ${major}.4.`} error={said(error, fields[0])} className="max-w-xs">
        <Input
          value={minor}
          onValueChange={(next) => {
            const typed = next.trim();
            // The version is in the name of the image. What pins the old one goes.
            if (minor && image.includes(`:${minor}`)) setImage(image.replace(`:${minor}`, `:${typed}`).replace(/@sha256:.*$/, ""));
            setMinor(typed);
          }}
        />
      </Field>
      <Field label="Image" hint="Check that this image exists before you publish it. Databases cannot start without it." error={said(error, fields[1])}>
        <Input value={image} onValueChange={(next) => setImage(next.trim())} />
      </Field>
    </Form>
  );
}

const pairs = (text: string) =>
  Object.fromEntries(
    text
      .split("\n")
      .filter((line) => line.trim())
      .map((line) => {
        const [name = "", ...value] = line.split("=");
        return [name.trim(), value.join("=").trim()];
      }),
  );
const lined = (values?: Record<string, string>) =>
  Object.entries(values ?? {})
    .map(([name, value]) => `${name}=${value}`)
    .join("\n");
const list = (text: string) =>
  text
    .split(/[\s,]+/)
    .filter(Boolean);

function Extension({ catalog, version, extension, done }: { catalog: Catalog; version: CatalogVersion; extension?: CatalogExtension; done: () => void }) {
  const publish = usePublish();
  const [name, setName] = useState(extension?.name ?? "");
  const [image, setImage] = useState(extension?.image ?? "");
  const [preload, setPreload] = useState(extension?.preloadLibrary ?? "");
  const [requires, setRequires] = useState(extension?.requires?.join(", ") ?? "");
  const [settings, setSettings] = useState(lined(extension?.settings));
  const [libraries, setLibraries] = useState(extension?.libraryPaths?.join("\n") ?? "");
  const [environment, setEnvironment] = useState(lined(extension?.environment));
  const taken = !extension && version.extensions?.some((e) => e.name === name);
  return (
    <Form
      action={extension ? "Save" : "Offer extension"}
      doing="Saving"
      cancel={<Cancel />}
      busy={publish.isPending}
      ready={!!name && !taken}
      error={publish.error}
      onSubmit={() =>
        publish.mutate(
          withVersion(catalog, {
            ...version,
            extensions: [
              ...(version.extensions ?? []).filter((e) => e.name !== name),
              {
                name,
                image: image || undefined,
                preloadLibrary: preload || undefined,
                requires: list(requires),
                settings: pairs(settings),
                libraryPaths: list(libraries),
                environment: pairs(environment),
              },
            ],
          }),
          { onSuccess: done },
        )
      }
    >
      <Field label="Name" hint="As CREATE EXTENSION takes it." error={taken ? `${name} is on offer already. Edit it instead.` : undefined}>
        <Input value={name} onValueChange={(next) => setName(next.trim())} disabled={!!extension} />
      </Field>
      <Field label="Image" hint="An extension image of the CloudNativePG project. Leave it empty for one that is part of Postgres.">
        <Input value={image} onValueChange={(next) => setImage(next.trim())} />
      </Field>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="Library to preload, optional" hint="Enabling it then restarts the database.">
          <Input value={preload} onValueChange={(next) => setPreload(next.trim())} />
        </Field>
        <Field label="Needs these extensions, optional" hint="Separated by commas.">
          <Input value={requires} onValueChange={setRequires} />
        </Field>
      </div>
      <details>
        <summary className="w-fit cursor-pointer rounded-sm text-sm font-medium">More that it needs</summary>
        <div className="mt-3 space-y-4">
          <Lines label="Postgres settings" hint="One on each line, such as name=value." value={settings} onChange={setSettings} />
          <Lines label="Library folders in the image" hint="One on each line." value={libraries} onChange={setLibraries} />
          <Lines label="Environment variables" hint="One on each line, such as NAME=value." value={environment} onChange={setEnvironment} />
        </div>
      </details>
    </Form>
  );
}
