import { AlertDialog } from "@base-ui/react/alert-dialog";
import { type ReactNode, useId, useState } from "react";
import { Button } from "./button";
import { inputStyle } from "./field";

interface Props {
  open: boolean;
  onClose: () => void;
  title: string;
  children: ReactNode;
  /** What the button that does it says. */
  action: string;
  onConfirm: () => void;
  busy?: boolean;
  destructive?: boolean;
  /** What the person has to type first, against a slip. */
  typing?: string;
  error?: string;
}

/** Asks before something is done. */
export function Confirm({ open, onClose, title, children, action, onConfirm, busy, destructive, typing, error }: Props) {
  return (
    <AlertDialog.Root open={open} onOpenChange={(is) => !is && onClose()}>
      <AlertDialog.Portal>
        <AlertDialog.Backdrop className="fixed inset-0 z-50 bg-black/50" />
        <AlertDialog.Popup className="fixed top-1/2 left-1/2 z-50 max-h-[90dvh] w-[min(28rem,calc(100vw-2rem))] -translate-1/2 overflow-y-auto rounded-xl border bg-popover p-6 shadow-2xl outline-none">
          <AlertDialog.Title className="font-display text-lg font-medium">{title}</AlertDialog.Title>
          <AlertDialog.Description render={<div />} className="mt-2 space-y-2 text-sm text-pretty text-muted-foreground">
            {children}
          </AlertDialog.Description>
          <Asked {...{ typing, onConfirm, busy, destructive, action, error }} />
        </AlertDialog.Popup>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  );
}

function Asked({ typing, onConfirm, busy, destructive, action, error }: Pick<Props, "typing" | "onConfirm" | "busy" | "destructive" | "action" | "error">) {
  const [typed, setTyped] = useState("");
  const id = useId();
  const ready = !typing || typed === typing;
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault();
        if (ready && !busy) onConfirm();
      }}
    >
      {typing && (
        <div className="mt-4 space-y-1.5">
          <label htmlFor={id} className="text-sm">
            Type <strong className="font-mono font-medium">{typing}</strong> to confirm
          </label>
          <input id={id} className={inputStyle} value={typed} onChange={(event) => setTyped(event.target.value)} autoComplete="off" spellCheck={false} />
        </div>
      )}
      {error && (
        <p role="alert" className="mt-4 text-sm text-destructive">
          {error}
        </p>
      )}
      <div className="mt-6 flex justify-end gap-2">
        <AlertDialog.Close render={<Button />}>Cancel</AlertDialog.Close>
        <Button type="submit" intent={destructive ? "destructive" : "primary"} disabled={!ready || busy}>
          {action}
        </Button>
      </div>
    </form>
  );
}
