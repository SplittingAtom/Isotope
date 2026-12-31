import { useState } from "react";
import { toast } from "sonner";
import { useAdmit, useNamespaces } from "../../api/admin";
import { Field, Input, Switch } from "../../ui/field";
import { Empty, Panel } from "../../ui/panel";
import { Intro, Loaded } from "./admin";

export function NamespacesPage() {
  const namespaces = useNamespaces();
  const admit = useAdmit();
  const [wanted, setWanted] = useState("");
  return (
    <>
      <Intro title="Namespaces">
        An application gets its password as a Secret in its own namespace. That works only in the namespaces that you admit here.
      </Intro>
      <Loaded query={namespaces}>
        {(all) => {
          const found = all.filter(({ name }) => name.includes(wanted.trim().toLowerCase())).toSorted((a, b) => a.name.localeCompare(b.name));
          return (
            <div className="max-w-2xl space-y-4">
              <Field label="Find a namespace" className="max-w-xs">
                <Input type="search" value={wanted} onValueChange={setWanted} />
              </Field>
              {found.length === 0 ? (
                <Empty title={all.length === 0 ? "There are no namespaces for applications" : "Nothing has that name"} />
              ) : (
                <Panel aria-label="Namespaces">
                  <ul className="divide-y">
                    {found.map(({ name, accepts }) => (
                      <li key={name} className="px-5 py-3">
                        <Switch
                          label={name}
                          checked={accepts}
                          disabled={admit.isPending}
                          onChange={(on) => admit.mutate({ name, admitted: on }, { onError: ({ message }) => toast.error(message) })}
                        />
                      </li>
                    ))}
                  </ul>
                </Panel>
              )}
            </div>
          );
        }}
      </Loaded>
    </>
  );
}
