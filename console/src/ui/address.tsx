import { CopyButton } from "./copy";

/** An address in a list of them, to copy. */
export function Address({ label, about, address }: { label: string; about?: string; address: string }) {
  return (
    <div>
      <dt className="text-sm">
        {label} {about && <span className="text-muted-foreground">· {about}</span>}
      </dt>
      <dd className="mt-1 flex items-center gap-1">
        <code className="min-w-0 flex-1 rounded-md bg-muted px-2.5 py-2 font-mono text-xs break-all">{address}</code>
        <CopyButton text={address} what={`the ${label.toLowerCase()} address`} />
      </dd>
    </div>
  );
}
