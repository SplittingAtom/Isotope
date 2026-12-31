import { type QueryClient, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, type Backup, body, type Database, type NewRestore } from "./client";

const running = ({ status }: { status: { phase: string } }) => !["Ready", "Failed"].includes(status.phase);
const latestFirst = (a: { createdAt: string }, b: { createdAt: string }) => b.createdAt.localeCompare(a.createdAt);
const inProject = (project: string) => ({ params: { path: { project } } });

/** The named backups of a project. */
export const useBackups = (project: string) =>
  useQuery({
    queryKey: ["backups", project],
    queryFn: () => body(api.GET("/api/v1/projects/{project}/backups", inProject(project))).then(({ items }) => items.toSorted(latestFirst)),
    refetchInterval: ({ state }) => (state.data?.some(running) ? 2_000 : 30_000),
  });

export const useRestores = (project: string) =>
  useQuery({
    queryKey: ["restores", project],
    queryFn: () => body(api.GET("/api/v1/projects/{project}/restores", inProject(project))).then(({ items }) => items.toSorted(latestFirst)),
    refetchInterval: ({ state }) => (state.data?.some(running) ? 2_000 : 30_000),
  });

/** Databases that were deleted, or that were another major version, and can still be restored. */
export const useDeleted = (project: string) =>
  useQuery({
    queryKey: ["deleted", project],
    queryFn: () => body(api.GET("/api/v1/projects/{project}/deleted-databases", inProject(project))).then(({ items }) => items.toSorted((a, b) => b.deletedAt.localeCompare(a.deletedAt))),
    refetchInterval: 30_000,
  });

export function useBackUp(project: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (wanted: { name: string; database: string }) => body(api.POST("/api/v1/projects/{project}/backups", { ...inProject(project), body: wanted })),
    onSuccess: () => client.invalidateQueries({ queryKey: ["backups", project] }),
  });
}

export function useDeleteBackup(project: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ name }: Backup) => api.DELETE("/api/v1/projects/{project}/backups/{backup}", { params: { path: { project, backup: name } } }),
    onSuccess: async (_, { name }) => {
      await client.invalidateQueries({ queryKey: ["backups", project] });
      toast.success(`The backup ${name} is being deleted`);
    },
  });
}

export function useRestore(project: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (wanted: NewRestore) => body(api.POST("/api/v1/projects/{project}/restores", { ...inProject(project), body: wanted })),
    onSuccess: async ({ name }) => {
      await Promise.all([["restores", project], ["databases"], ["projects"]].map((queryKey) => client.invalidateQueries({ queryKey })));
      toast.success(`${name} is being made`);
      void appears(client, project, name);
    },
  });
}

/** Reads the databases until one that was asked for is there: a restore is accepted a moment before its database exists. */
async function appears(client: QueryClient, project: string, name: string) {
  for (let i = 0; i < 20; i++) {
    if (client.getQueryData<Database[]>(["databases"])?.some((db) => db.project === project && db.name === name)) return;
    await new Promise((next) => setTimeout(next, 1_000));
    await client.invalidateQueries({ queryKey: ["databases"] });
  }
}
