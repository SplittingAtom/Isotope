import { Plus } from "lucide-react";
import { useState } from "react";
import { useDeleteStore, useRegisterStore, useReplaceKeys, useStores } from "../../api/admin";
import { said } from "../../api/client";
import { thingStatus } from "../../lib/status";
import { at } from "../../lib/words";
import { Button } from "../../ui/button";
import { Confirm } from "../../ui/dialog";
import { Field, Input } from "../../ui/field";
import { Cancel, Form, FormDialog } from "../../ui/form";
import { Empty } from "../../ui/panel";
import { Status } from "../../ui/status";
import { Actions, Table } from "../../ui/table";
import { Intro, Loaded } from "./admin";

export function StoresPage() {
  const stores = useStores();
  const [registering, setRegistering] = useState(false);
  const [keysOf, setKeysOf] = useState("");
  const [removing, setRemoving] = useState("");
  const remove = useDeleteStore();
  const add = (
    <Button intent="primary" onClick={() => setRegistering(true)}>
      <Plus aria-hidden />
      Register object store
    </Button>
  );
  return (
    <>
      <Intro title="Object stores" action={!!stores.data?.length && add}>
        Backups go to an S3-compatible object store. A project needs one before it can have databases.
      </Intro>
      <Loaded query={stores}>
        {(all) =>
          all.length === 0 ? (
            <Empty title="No object store yet" action={add}>
              You need its address, a bucket, and a pair of keys that can read, write and delete in it.
            </Empty>
          ) : (
            <Table label="Object stores" head={["Name", "Status", "Bucket", "Address", "Last tested", "(Actions)"]}>
              {all.map((store) => {
                const status = thingStatus(store.status);
                return (
                  <tr key={store.name}>
                    <th scope="row" className="font-medium">
                      {store.name}
                    </th>
                    <td>
                      <Status {...status} />
                      {status.why && <p className="mt-1 max-w-sm min-w-56 text-xs text-pretty text-muted-foreground">{status.why}</p>}
                    </td>
                    <td className="break-all">{store.prefix ? `${store.bucket}/${store.prefix}` : store.bucket}</td>
                    <td className="break-all">{store.endpointURL || "AWS S3"}</td>
                    <td className="whitespace-nowrap">{store.testedAt ? at(store.testedAt) : "Not yet"}</td>
                    <Actions>
                      <Button intent="quiet" aria-label={`Replace keys of ${store.name}`} onClick={() => setKeysOf(store.name)}>
                        Replace keys
                      </Button>
                      <Button intent="quiet" aria-label={`Forget ${store.name}`} onClick={() => setRemoving(store.name)}>
                        Forget
                      </Button>
                    </Actions>
                  </tr>
                );
              })}
            </Table>
          )
        }
      </Loaded>
      <FormDialog open={registering} onClose={() => setRegistering(false)} title="Register an object store" about="Isotope writes, reads and deletes a small file to test it. It keeps the keys in a Kubernetes Secret, and shows them to nobody.">
        <RegisterStore done={() => setRegistering(false)} inDialog />
      </FormDialog>
      <FormDialog open={!!keysOf} onClose={() => setKeysOf("")} title={`Replace the keys of ${keysOf}`} about="They are tested first. If they do not work, the present keys stay in use.">
        <Keys name={keysOf} done={() => setKeysOf("")} />
      </FormDialog>
      <Confirm
        open={!!removing}
        onClose={() => {
          setRemoving("");
          remove.reset();
        }}
        title={`Forget ${removing}?`}
        action="Forget object store"
        destructive
        busy={remove.isPending}
        error={remove.error?.message}
        onConfirm={() => remove.mutate(removing, { onSuccess: () => setRemoving("") })}
      >
        What is in the bucket stays there. It can be registered again.
      </Confirm>
    </>
  );
}

/** Asks for a store and its keys, tests them, and keeps them if they work. */
export function RegisterStore({ done, inDialog }: { done?: () => void; inDialog?: boolean }) {
  const register = useRegisterStore();
  const [store, setStore] = useState({ name: "main", endpointURL: "", bucket: "", prefix: "", region: "" });
  const [keys, setKeys] = useState({ accessKeyId: "", secretAccessKey: "" });
  const set = (field: keyof typeof store) => (value: string) => setStore({ ...store, [field]: value.trim() });
  const { error } = register;
  return (
    <Form
      action="Test and register"
      doing="Testing"
      cancel={inDialog && <Cancel />}
      busy={register.isPending}
      ready={!!(store.name && store.bucket && keys.accessKeyId && keys.secretAccessKey)}
      error={error}
      fields={["name", "endpointURL", "bucket", "prefix", "region"]}
      onSubmit={() => register.mutate({ ...store, keys }, { onSuccess: done })}
    >
      <Field label="Name" hint="Lowercase letters, digits and dashes." error={said(error, "name")}>
        <Input value={store.name} onValueChange={set("name")} />
      </Field>
      <Field label="Address" hint="Such as https://s3.example.com. Leave it empty for AWS S3." error={said(error, "endpointURL")}>
        <Input value={store.endpointURL} onValueChange={set("endpointURL")} inputMode="url" />
      </Field>
      <div className="grid gap-4 sm:grid-cols-3">
        <Field label="Bucket" error={said(error, "bucket")}>
          <Input value={store.bucket} onValueChange={set("bucket")} />
        </Field>
        <Field label="Folder, optional" error={said(error, "prefix")}>
          <Input value={store.prefix} onValueChange={set("prefix")} />
        </Field>
        <Field label="Region, optional" error={said(error, "region")}>
          <Input value={store.region} onValueChange={set("region")} />
        </Field>
      </div>
      <KeyFields keys={keys} onChange={setKeys} />
    </Form>
  );
}

function Keys({ name, done }: { name: string; done: () => void }) {
  const replace = useReplaceKeys(name);
  const [keys, setKeys] = useState({ accessKeyId: "", secretAccessKey: "" });
  return (
    <Form
      action="Test and replace"
      doing="Testing"
      cancel={<Cancel />}
      busy={replace.isPending}
      ready={!!(keys.accessKeyId && keys.secretAccessKey)}
      error={replace.error}
      onSubmit={() => replace.mutate(keys, { onSuccess: done })}
    >
      <KeyFields keys={keys} onChange={setKeys} />
    </Form>
  );
}

type KeyPair = { accessKeyId: string; secretAccessKey: string };

function KeyFields({ keys, onChange }: { keys: KeyPair; onChange: (keys: KeyPair) => void }) {
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      <Field label="Access key">
        <Input value={keys.accessKeyId} onValueChange={(accessKeyId) => onChange({ ...keys, accessKeyId: accessKeyId.trim() })} />
      </Field>
      <Field label="Secret key">
        <Input type="password" autoComplete="new-password" value={keys.secretAccessKey} onValueChange={(secretAccessKey) => onChange({ ...keys, secretAccessKey: secretAccessKey.trim() })} />
      </Field>
    </div>
  );
}
