import { type ReactNode, useState } from "react";
import { toast } from "sonner";
import { type Database, type DatabaseChange, type Preview, saidOther } from "../../api/client";
import { isBusy, useChangeDatabase, usePreview } from "../../api/queries";
import { cn } from "../../lib/cn";
import { capital } from "../../lib/words";
import { Button } from "../../ui/button";
import { Confirm } from "../../ui/dialog";
import { Panel } from "../../ui/panel";
import { Refused } from "../../ui/refused";

/** Says why nothing on a page can be changed, when that is so. */
export function WhoMayChange({ db }: { db: Database }) {
  if (!db.canManage) return <p className="text-sm text-muted-foreground">You can look at this. An owner of the project, or the member who created the database, can change it.</p>;
  if (!isBusy(db)) return null;
  return (
    <p role="status" className="text-sm text-muted-foreground">
      A change is running. The next one can be made when it is done.
    </p>
  );
}

/** What a restart means for a database. */
export const interruption = (db: Database) => (db.instances > 1 ? "Another instance takes over. Connections are interrupted for some seconds." : "It has one instance, so it cannot be used until that has started again.");

interface SettingProps {
  db: Database;
  title: string;
  about?: string;
  /** What saving would change, or nothing when it is all as it was. */
  change?: DatabaseChange;
  /** The fields that show their own errors. */
  fields?: string[];
  /** For a long list: the button stays in view. */
  long?: boolean;
  /** What the button says. */
  action?: string;
  children: (error: Error | null, disabled: boolean) => ReactNode;
}

/** A group of settings that are saved together. A change that restarts the database is asked about first. */
export function Setting({ db, title, about, change, fields = [], action = "Save", long, children }: SettingProps) {
  const preview = usePreview(db);
  const save = useChangeDatabase(db, () => toast.success("Saved"));
  const [asked, setAsked] = useState<Preview>();
  const disabled = !db.canManage || isBusy(db);
  const pending = preview.isPending || save.isPending;
  const error = save.error ?? preview.error;
  const apply = (wanted: DatabaseChange) =>
save.mutate(wanted, { onSettled: () => setAsked(undefined) });
  return (
    <Panel className="p-5" aria-label={title}>
      <h2 className="font-display text-lg font-medium">{title}</h2>
      {about && <p className="text-sm text-pretty text-muted-foreground">{about}</p>}
      <form
        noValidate
        className="mt-4 space-y-4"
        onSubmit={(event) => {
          event.preventDefault();
          if (!change || pending || disabled) return;
          save.reset();
          preview.mutate(change, { onSuccess: (would) => (would.restarts ? setAsked(would) : apply(change)) });
        }}
      >
        {children(error, disabled)}
        <div className={cn("space-y-4 empty:hidden", long && "sticky bottom-0 -mx-5 -mb-5 rounded-b-xl border-t bg-card px-5 py-4")}>
          <Refused>{saidOther(error, ...fields)}</Refused>
          {db.canManage && (
            <Button type="submit" intent={change ? "primary" : "secondary"} disabled={!change || pending || disabled}>
              {pending ? "Saving" : action}
            </Button>
          )}
        </div>
      </form>
      <Confirm open={!!asked} onClose={() => setAsked(undefined)} title="This restarts the database" action="Save and restart" busy={save.isPending} onConfirm={() => change && apply(change)}>
        <p>{interruption(db)}</p>
        {asked?.because.map((line) => (
          <p key={line}>{capital(line)}</p>
        ))}
      </Confirm>
    </Panel>
  );
}
