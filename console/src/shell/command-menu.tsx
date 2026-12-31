import { Dialog } from "@base-ui/react/dialog";
import { Command } from "cmdk";
import { Bot, Database as DatabaseIcon, Folder, Search, Settings } from "lucide-react";
import { useEffect, useState } from "react";
import { useNavigate } from "react-router";
import type { Database, Project } from "../api/client";
import { adminPages } from "../pages/admin/admin";
import { Button } from "../ui/button";

const item = "flex cursor-default items-center gap-2 rounded-md px-2.5 py-2 text-sm data-[selected=true]:bg-accent data-[selected=true]:text-accent-foreground [&_svg]:size-4";
const group = "[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-xs [&_[cmdk-group-heading]]:text-muted-foreground";

/** Goes anywhere from the keyboard: Ctrl K, or ⌘ K. */
export function CommandMenu({ projects, databases, administrator }: { projects: Project[]; databases: Database[]; administrator: boolean }) {
  const [open, setOpen] = useState(false);
  const navigate = useNavigate();
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key.toLowerCase() !== "k" || !(event.metaKey || event.ctrlKey)) return;
      event.preventDefault();
      setOpen((is) => !is);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  const go = (to: string) => {
    setOpen(false);
    void navigate(to);
  };
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger render={<Button intent="quiet" aria-keyshortcuts="Control+K Meta+K" />}>
        <Search aria-hidden />
        <span className="max-sm:sr-only">Go to</span>
        <kbd aria-hidden className="rounded border px-1.5 font-sans text-xs max-sm:hidden">
          Ctrl K
        </kbd>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Backdrop className="fixed inset-0 z-50 bg-black/50" />
        <Dialog.Popup className="fixed top-[15vh] left-1/2 z-50 w-[min(36rem,calc(100vw-2rem))] -translate-x-1/2 overflow-hidden rounded-xl border bg-popover shadow-2xl outline-none">
          <Dialog.Title className="sr-only">Go to a project or database</Dialog.Title>
          <Command label="Go to a project or database" loop>
            <Command.Input placeholder="Project or database" className="h-12 w-full border-b bg-transparent px-4 text-sm outline-none placeholder:text-muted-foreground" />
            <Command.List className="max-h-80 overflow-y-auto p-1">
              <Command.Empty className="px-4 py-8 text-center text-sm text-muted-foreground">Nothing has that name.</Command.Empty>
              {databases.length > 0 && (
                <Command.Group heading="Databases" className={group}>
                  {databases.map((db) => (
                    <Command.Item key={`${db.project}/${db.name}`} value={`database ${db.project}/${db.name}`} className={item} onSelect={() => go(`/projects/${db.project}/databases/${db.name}`)}>
                      <DatabaseIcon aria-hidden />
                      {db.name}
                      <span className="ml-auto text-muted-foreground">{db.project}</span>
                    </Command.Item>
                  ))}
                </Command.Group>
              )}
              <Command.Group heading="Projects" className={group}>
                <Command.Item value="all projects" className={item} onSelect={() => go("/")}>
                  <Folder aria-hidden />
                  All projects
                </Command.Item>
                <Command.Item value="agents and access tokens" className={item} onSelect={() => go("/agents")}>
                  <Bot aria-hidden />
                  Agents and access tokens
                </Command.Item>
                {projects.map(({ name }) => (
                  <Command.Item key={name} value={`project ${name}`} className={item} onSelect={() => go(`/projects/${name}`)}>
                    <Folder aria-hidden />
                    {name}
                  </Command.Item>
                ))}
              </Command.Group>
              {administrator && (
                <Command.Group heading="Administration" className={group}>
                  {adminPages.map(({ to, label }) => (
                    <Command.Item key={to} value={`administration ${label}`} className={item} onSelect={() => go(to)}>
                      <Settings aria-hidden />
                      {label}
                    </Command.Item>
                  ))}
                </Command.Group>
              )}
            </Command.List>
          </Command>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
