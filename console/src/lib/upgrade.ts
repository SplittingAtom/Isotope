import type { Operation } from "../api/client";

type Watched = Pick<Operation, "phase" | "steps" | "finishedAt">;

export const over = ({ phase }: Pick<Operation, "phase">) => phase === "Succeeded" || phase === "Failed";

/** What a major upgrade does, in order, and what the API calls the steps of each part. */
const parts = [
  { title: "Back up the database", about: "The database stays online.", names: ["BackingUp"], serves: true },
  { title: "Stop the database", about: "So that everything in it is in the backup.", names: ["Stopping"], serves: false },
  { title: "Upgrade its files", about: "Usually the longest part.", names: ["Upgrading"], serves: false },
  { title: "Start the new version", about: "The database is online again after this.", names: ["Starting"], serves: false },
  { title: "Prepare the new version", about: "Its statistics are refreshed and its first backup is taken. The database is online again.", names: ["RefreshingStatistics", "FirstBackup"], serves: true },
  { title: "Check the result", about: "The database is online.", names: ["Checking"], serves: true },
];

export interface Part {
  title: string;
  about: string;
  state: "waiting" | "running" | "done" | "failed";
  startedAt?: string;
  finishedAt?: string;
}

/** How far a major upgrade is. Steps that belong to no part, such as waiting for a node, are left out. */
export function progress(operation?: Watched): { parts: Part[]; serves: boolean; stoppedAt?: string } {
  const started = parts.map(({ names }) =>
    operation?.steps
      .filter(({ name }) => names.includes(name))
      .flatMap(({ startedAt }) => startedAt ?? [])
      .toSorted()
      .at(0),
  );
  const now = Math.max(0, started.findLastIndex(Boolean));
  const failed = operation?.phase === "Failed";
  return {
    parts: parts.map(({ title, about }, i) => {
      const state = operation?.phase === "Succeeded" || i < now ? "done" : i > now ? "waiting" : failed ? "failed" : "running";
      return { title, about, state, startedAt: started[i], finishedAt: started.slice(i + 1).find(Boolean) ?? (state === "running" ? undefined : operation?.finishedAt) };
    }),
    serves: parts[now]?.serves ?? true,
    stoppedAt: started[1],
  };
}
