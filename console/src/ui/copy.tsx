import { Copy } from "lucide-react";
import { toast } from "sonner";
import { Button } from "./button";

/** Puts a text on the clipboard. what is how it is called in the middle of a sentence. */
export function CopyButton({ text, what, label }: { text: string; what: string; label?: string }) {
  return (
    <Button
      intent={label ? "secondary" : "quiet"}
      size={label ? "md" : "icon"}
      aria-label={label ? undefined : `Copy ${what}`}
      onClick={() =>
        navigator.clipboard.writeText(text).then(
          () => toast.success(`${what.charAt(0).toUpperCase()}${what.slice(1)} is copied`),
          () => toast.error("The browser did not allow copying. Select the text instead."),
        )
      }
    >
      <Copy aria-hidden />
      {label}
    </Button>
  );
}
