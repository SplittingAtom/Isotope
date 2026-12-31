import { useState } from "react";
import type { Groups } from "../api/client";
import { Lines } from "./field";

const roles = [
  { key: "owners", label: "Owners", hint: "They manage every database of the project, and who is in it." },
  { key: "members", label: "Members", hint: "They create databases and manage their own." },
  { key: "viewers", label: "Viewers", hint: "They can look, and not connect or change anything." },
] as const;

const names = (text: string) => [...new Set(text.split("\n").map((name) => name.trim()).filter(Boolean))];

/** Which Catalyst groups have which role in a project. */
export function GroupFields({ groups, onChange, disabled }: { groups: Groups; onChange: (groups: Groups) => void; disabled?: boolean }) {
  const [text, setText] = useState({ owners: groups.owners?.join("\n") ?? "", members: groups.members?.join("\n") ?? "", viewers: groups.viewers?.join("\n") ?? "" });
  return (
    <fieldset className="space-y-4">
      <legend className="text-sm font-medium">Catalyst groups</legend>
      <p className="text-xs text-muted-foreground">One on each line, named exactly as in Catalyst.</p>
      {roles.map(({ key, label, hint }) => (
        <Lines
          key={key}
          label={label}
          hint={hint}
          rows={2}
          disabled={disabled}
          value={text[key]}
          onChange={(next) => {
            setText({ ...text, [key]: next });
            onChange({ ...groups, [key]: names(next) });
          }}
        />
      ))}
    </fieldset>
  );
}
