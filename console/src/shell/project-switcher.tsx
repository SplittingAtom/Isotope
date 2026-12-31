import { Select } from "@base-ui/react/select";
import { Check, ChevronsUpDown } from "lucide-react";
import { useNavigate, useParams } from "react-router";
import type { Project } from "../api/client";
import { buttonStyle } from "../ui/button";
import { cn } from "../lib/cn";

const ALL = "";

/** Chooses the project the pages are about. */
export function ProjectSwitcher({ projects }: { projects: Project[] }) {
  const { project = ALL } = useParams();
  const navigate = useNavigate();
  const items = [{ value: ALL, label: "All projects" }, ...projects.map(({ name }) => ({ value: name, label: name }))];
  return (
    <Select.Root items={items} value={project} onValueChange={(value) => void navigate(value ? `/projects/${value}` : "/")}>
      <Select.Trigger aria-label="Project" className={cn(buttonStyle(), "w-44 justify-between sm:w-52")}>
        <Select.Value className="truncate">{(value: string) => value || "All projects"}</Select.Value>
        <Select.Icon>
          <ChevronsUpDown aria-hidden className="text-muted-foreground" />
        </Select.Icon>
      </Select.Trigger>
      <Select.Portal>
        <Select.Positioner sideOffset={6} alignItemWithTrigger={false} className="z-50">
          <Select.Popup className="popup max-h-80 min-w-(--anchor-width) overflow-y-auto rounded-lg border bg-popover p-1 shadow-lg outline-none">
            <Select.List>
              {items.map(({ value, label }) => (
                <Select.Item
                  key={value}
                  value={value}
                  className="flex cursor-default items-center gap-2 rounded-md px-2.5 py-1.5 text-sm outline-none data-highlighted:bg-accent data-highlighted:text-accent-foreground"
                >
                  <span className="size-4">
                    <Select.ItemIndicator>
                      <Check aria-hidden className="size-4" />
                    </Select.ItemIndicator>
                  </span>
                  <Select.ItemText>{label}</Select.ItemText>
                </Select.Item>
              ))}
            </Select.List>
          </Select.Popup>
        </Select.Positioner>
      </Select.Portal>
    </Select.Root>
  );
}
