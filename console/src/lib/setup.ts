import type { Project } from "../api/client";

export interface Missing {
  what: string;
  /** Where an administrator can put it right. */
  to: string;
  fix: string;
}

/** What has to be there before somebody can create a database in one of their projects. */
export function missing({ versions, presets, projects }: { versions: number; presets: number; projects: Pick<Project, "objectStore">[] }): Missing[] {
  const found: Missing[] = [];
  if (versions === 0) found.push({ what: "No Postgres version is published.", to: "/administration/postgres", fix: "Publish a version" });
  if (presets === 0) found.push({ what: "There are no compute sizes.", to: "/administration/sizes", fix: "Add a size" });
  if (!projects.some(({ objectStore }) => objectStore)) found.push({ what: "No project of yours has an object store for its backups.", to: "/setup", fix: "Set up an object store" });
  return found;
}
