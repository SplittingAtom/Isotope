import { cn } from "../lib/cn";
import type { Shown, Tone } from "../lib/status";

const colours: Record<Tone, string> = {
  success: "bg-status-success",
  warning: "bg-status-warning",
  error: "bg-status-error",
  info: "bg-status-info",
  neutral: "bg-muted-foreground",
};

/** A state as a word, with a colour to find it by. */
export function Status({ word, tone, busy }: Shown) {
  return (
    <span className="inline-flex items-center gap-2 whitespace-nowrap">
      <span aria-hidden className={cn("size-2 shrink-0 rounded-full", colours[tone], busy && "animate-pulse")} />
      {word}
    </span>
  );
}
