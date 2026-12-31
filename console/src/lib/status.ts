import type { Database } from "../api/client";

export type Tone = "success" | "warning" | "error" | "info" | "neutral";
export interface Shown {
  word: string;
  tone: Tone;
  /** Whether something is going on. */
  busy?: boolean;
  /** Why, in the API's words, when it matters. */
  why?: string;
}

const doing: Record<string, string> = {
  create: "Creating",
  update: "Changing",
  resize: "Resizing",
  stop: "Stopping",
  start: "Starting",
  delete: "Deleting",
  backup: "Backing up",
  restore: "Restoring",
  "minor-upgrade": "Upgrading",
  "major-upgrade": "Upgrading",
  "upgrade-rehearsal": "Rehearsing an upgrade",
};

/** What to call the state of a database. */
export function databaseStatus({ status, operation, backupWarning, storageWarning }: Pick<Database, "status" | "operation" | "backupWarning" | "storageWarning">): Shown {
  switch (status.phase) {
    case "Ready":
      if (backupWarning) return { word: "Backups failing", tone: "warning", why: [backupWarning, storageWarning].filter(Boolean).join(" ") };
      return storageWarning ? { word: "Storage nearly full", tone: "warning", why: storageWarning } : { word: "Ready", tone: "success" };
    case "Stopped":
      return { word: "Stopped", tone: "neutral" };
    case "Failed":
      return { word: "Failed", tone: "error", why: status.message };
    case "Deleting":
      return { word: "Deleting", tone: "info", busy: true };
    case "Pending":
    case "Changing": {
      const running = operation && !["Succeeded", "Failed"].includes(operation.phase) ? doing[operation.type] : undefined;
      return { word: running ?? (status.phase === "Pending" ? "Creating" : "Changing"), tone: "info", busy: true, why: status.message };
    }
    default: // A newer API may have more.
      return { word: status.phase, tone: "neutral", why: status.message };
  }
}

/** What to call the state of an operation, or of one of its steps. */
/** What became of something in the audit trail. */
export function outcomeStatus(outcome: string): Shown {
  switch (outcome) {
    case "done":
      return { word: "Done", tone: "success" };
    case "refused":
      return { word: "Refused", tone: "neutral" };
    case "failed":
      return { word: "Failed", tone: "error" };
    default:
      return { word: "No answer yet", tone: "info" };
  }
}

export function operationStatus(phase: string): Shown {
  switch (phase) {
    case "Succeeded":
      return { word: "Done", tone: "success" };
    case "Failed":
      return { word: "Failed", tone: "error" };
    case "Running":
      return { word: "Running", tone: "info", busy: true };
    case "Pending":
      return { word: "Waiting", tone: "neutral" };
    default:
      return { word: phase, tone: "neutral" };
  }
}

/** What to call the state of anything else. */
export function thingStatus({ phase, message }: { phase: string; message?: string }): Shown {
  switch (phase) {
    case "Ready":
      return { word: "Ready", tone: "success" };
    case "Failed":
      return { word: "Failed", tone: "error", why: message };
    default:
      return { word: phase || "Waiting", tone: "info", busy: true, why: message };
  }
}
