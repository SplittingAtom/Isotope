import { useState } from "react";
import type { CatalogExtension, Database } from "../../api/client";
import { useCatalog } from "../../api/queries";
import { Switch } from "../../ui/field";
import { Empty } from "../../ui/panel";
import { Problem } from "../../ui/problem";
import { useThis } from "./database";
import { Setting, WhoMayChange } from "./setting";

export function ExtensionsPage() {
  const db = useThis();
  const catalog = useCatalog();
  const offered = catalog.data?.versions.find(({ major }) => major === db.postgres.version)?.extensions ?? [];
  const enabled = db.postgres.extensions ?? [];
  if (catalog.error && !catalog.data) return <Problem error={catalog.error} retry={() => void catalog.refetch()} />;
  if (!catalog.data) return <div role="status" aria-label="Loading" />;
  return (
    <div className="max-w-3xl space-y-6">
      <title>{`Extensions of ${db.name} · Isotope`}</title>
      <WhoMayChange db={db} />
      {offered.length + enabled.length === 0 ? (
        <Empty title={`There are no extensions for Postgres ${db.postgres.version}`}>A platform administrator chooses which are on offer.</Empty>
      ) : (
        <Extensions key={enabled.join()} db={db} offered={offered} enabled={enabled} />
      )}
    </div>
  );
}

function Extensions({ db, offered, enabled }: { db: Database; offered: CatalogExtension[]; enabled: string[] }) {
  const [wanted, setWanted] = useState(enabled);
  const known = new Map(offered.map((e) => [e.name, e]));
  // One that is enabled and no longer on offer can still be disabled.
  const all = [...offered, ...enabled.filter((name) => !known.has(name)).map((name): CatalogExtension => ({ name }))].toSorted((a, b) => a.name.localeCompare(b.name));
  const always = (name: string) => db.flavor === "vector" && name === "vector";
  const set = ({ name, requires }: CatalogExtension, on: boolean) => {
    if (on) return setWanted([...new Set([...wanted, name, ...(requires ?? [])])]);
    // What needs it goes with it.
    setWanted(wanted.filter((other) => other !== name && !known.get(other)?.requires?.includes(name)));
  };
  const about = ({ name, image, preloadLibrary, requires }: CatalogExtension) => {
    if (always(name)) return "A Vector database always has it.";
    if (!known.has(name)) return "It is no longer on offer. Once disabled, it cannot be enabled again.";
    return [image || preloadLibrary ? "Enabling or disabling it restarts the database." : "Enabled and disabled without a restart.", requires?.length ? `Needs ${requires.join(", ")}.` : ""].join(" ").trim();
  };
  const same = wanted.toSorted().join() === enabled.toSorted().join();
  return (
    <Setting
      db={db}
      title="Extensions"
      about="They are created in the database and removed from it for you. One that tables still use is not removed."
      change={same ? undefined : { postgres: { extensions: wanted } }}
    >
      {(_, disabled) => (
        <ul className="grid gap-x-8 gap-y-5 sm:grid-cols-2">
          {all.map((extension) => (
            <li key={extension.name}>
              <Switch
                label={extension.name}
                hint={about(extension)}
                checked={always(extension.name) || wanted.includes(extension.name)}
                disabled={disabled || always(extension.name)}
                onChange={(on) => set(extension, on)}
              />
            </li>
          ))}
        </ul>
      )}
    </Setting>
  );
}
