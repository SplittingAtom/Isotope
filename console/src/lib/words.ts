export const shapes: Record<string, string> = { single: "Single", "highly-available": "Highly available" };
export const flavors: Record<string, string> = { standard: "Standard", vector: "Vector" };
export const days = ["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"] as const;

export const capital = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

const time = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
export const at = (when: string) => time.format(new Date(when));

export const operations: Record<string, string> = {
  create: "Create",
  update: "Change of settings",
  resize: "Resize",
  stop: "Stop",
  start: "Start",
  delete: "Delete",
  backup: "Backup",
  restore: "Restore",
  "minor-upgrade": "Minor upgrade",
  "major-upgrade": "Major upgrade",
  "upgrade-rehearsal": "Upgrade rehearsal",
  superuser: "Superuser access",
  "superuser-end": "End of superuser access",
};

export const access = {
  "read-only": { label: "Read", about: "Look at everything in the database" },
  "read-write": { label: "Read and write", about: "Also change what is in the tables" },
  owner: { label: "Own", about: "Also make, change and remove tables" },
};

/** What a credential in the list may do. Superusers are not on offer with the others. */
export const accessLabel = (a: keyof typeof access | "superuser") => (a === "superuser" ? "Everything, as a superuser" : access[a].label);
