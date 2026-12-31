import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, body, type Database, type NewUpgradeCheck } from "./client";
import { over } from "../lib/upgrade";
import { useChanged } from "./queries";

const path = ({ project, name }: Database) => ({ params: { path: { project, database: name } } });
const key = ({ project, name }: Database) => ["databases", project, name, "checks"];

/** The last check of a major upgrade, and the last rehearsal. */
export const useChecks = (db: Database) =>
  useQuery({
    queryKey: key(db),
    queryFn: () => body(api.GET("/api/v1/projects/{project}/databases/{database}/upgrade-checks", path(db))).then(({ items }) => items),
    refetchInterval: ({ state }) => (state.data?.some(({ status }) => !["Ready", "Failed"].includes(status.phase)) ? 2_000 : 30_000),
  });

export function useCheck(db: Database) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (wanted: NewUpgradeCheck) => body(api.POST("/api/v1/projects/{project}/databases/{database}/upgrade-checks", { ...path(db), body: wanted })),
    onSuccess: () => client.invalidateQueries({ queryKey: key(db) }),
  });
}

/** started is called before the page changes: what asked for the upgrade is gone from it then. */
export function useMajorUpgrade(db: Database, started: (db: Database) => void) {
  const changed = useChanged();
  return useMutation({
    mutationFn: (version: string) => body(api.POST("/api/v1/projects/{project}/databases/{database}/major-upgrade", { ...path(db), body: { version } })),
    onSuccess: (saved) => {
      started(saved);
      return changed(saved);
    },
  });
}

/** The operation of a major upgrade, until it is over. In its first moments it is not recorded yet. */
export const useUpgradeOperation = ({ project }: Database, operation: string) =>
  useQuery({
    queryKey: ["operations", project, operation],
    queryFn: () => body(api.GET("/api/v1/projects/{project}/operations/{operation}", { params: { path: { project, operation } } })),
    refetchInterval: ({ state }) => (state.data && over(state.data) ? false : 2_000),
  });

/** Applies the minor upgrade that waits, without waiting. */
export function useApplyUpgrade(db: Database) {
  const changed = useChanged();
  return useMutation({ mutationFn: () => body(api.POST("/api/v1/projects/{project}/databases/{database}/upgrade", path(db))), onSuccess: changed });
}

/** Puts it off until a time. One that has passed takes that back. */
export function useDefer(db: Database) {
  const changed = useChanged();
  return useMutation({ mutationFn: (until: string) => body(api.POST("/api/v1/projects/{project}/databases/{database}/upgrade/deferral", { ...path(db), body: { until } })), onSuccess: changed });
}
