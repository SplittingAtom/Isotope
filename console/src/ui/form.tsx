import { Dialog } from "@base-ui/react/dialog";
import type { ReactNode } from "react";
import { saidOther } from "../api/client";
import { Button } from "./button";
import { Refused } from "./refused";

interface FormProps {
  children: ReactNode;
  /** What the button says, and what it says meanwhile. */
  action: string;
  doing: string;
  onSubmit: () => void;
  busy: boolean;
  ready?: boolean;
  error: Error | null;
  /** The fields that show their own errors. */
  fields?: string[];
}

/** Closes the dialog that a form is in, without saving. */
export const Cancel = () => <Dialog.Close render={<Button />}>Cancel</Dialog.Close>;

/** Fields that are saved together. */
export function Form({ children, action, doing, onSubmit, busy, ready = true, error, fields = [], cancel }: FormProps & { cancel?: ReactNode }) {
  return (
    <form
      noValidate
      className="space-y-4"
      onSubmit={(event) => {
        event.preventDefault();
        if (ready && !busy) onSubmit();
      }}
    >
      {children}
      <Refused>{saidOther(error, ...fields)}</Refused>
      <div className={cancel ? "flex justify-end gap-2 pt-2" : undefined}>
        {cancel}
        <Button type="submit" intent={ready ? "primary" : "secondary"} disabled={!ready || busy}>
          {busy ? doing : action}
        </Button>
      </div>
    </form>
  );
}

/** A form over the page. What is in it starts anew each time it opens. */
export function FormDialog({ open, onClose, title, about, children }: { open: boolean; onClose: () => void; title: string; about?: ReactNode; children: ReactNode }) {
  return (
    <Dialog.Root open={open} onOpenChange={(is) => !is && onClose()}>
      <Dialog.Portal>
        <Dialog.Backdrop className="fixed inset-0 z-50 bg-black/50" />
        <Dialog.Popup className="fixed top-1/2 left-1/2 z-50 max-h-[90dvh] w-[min(36rem,calc(100vw-2rem))] -translate-1/2 overflow-y-auto rounded-xl border bg-popover p-6 shadow-2xl outline-none">
          <Dialog.Title className="font-display text-lg font-medium">{title}</Dialog.Title>
          {about && <Dialog.Description className="mt-1 text-sm text-pretty text-muted-foreground">{about}</Dialog.Description>}
          <div className="mt-5">{children}</div>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
