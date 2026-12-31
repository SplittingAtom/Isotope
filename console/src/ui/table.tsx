import type { ReactNode } from "react";
import { cn } from "../lib/cn";
import { Panel } from "./panel";

/** A list with headings. A heading that begins with > is for numbers, and one in brackets is only heard. */
export function Table({ label, head, children }: { label: string; head: string[]; children: ReactNode }) {
  return (
    <Panel className="relative overflow-x-auto" aria-label={label} tabIndex={0}>
      <table className="w-full text-left text-sm">
        <thead className="text-muted-foreground">
          <tr className="border-b [&>th]:px-4 [&>th]:py-3 [&>th]:font-medium [&>th]:whitespace-nowrap">
            {head.map((title) => (
              <th key={title} scope="col" className={cn(title.startsWith(">") && "text-right")}>
                {title.startsWith("(") ? <span className="sr-only">{title.slice(1, -1)}</span> : title.replace(/^>/, "")}
              </th>
            ))}
          </tr>
        </thead>
        <tbody className="[&>tr]:border-b [&>tr]:last:border-0 [&>tr>*]:px-4 [&>tr>*]:py-3 [&>tr>*]:align-top">{children}</tbody>
      </table>
    </Panel>
  );
}

/** The cell with what can be done to a row. */
export const Actions = ({ children }: { children: ReactNode }) => (
  <td className="w-0">
    <div className="-my-1.5 flex justify-end gap-1">{children}</div>
  </td>
);
