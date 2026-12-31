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
};
