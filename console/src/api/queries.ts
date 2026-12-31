import { QueryClient, queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, body, type Database, type DatabaseChange, type NewDatabase, Refusal } from "./client";

export const newQueryClient = () =>
  new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 2_000,
        // A refusal stays one. Only what is not there right now is asked again.
        retry: (count, error) => count < 2 && error instanceof Refusal && (error.status === 0 || error.status >= 500),
      },
    },
  });

export const me = queryOptions({ queryKey: ["me"], queryFn: () => body(api.GET("/api/v1/me")), staleTime: 60_000 });

export const projects = queryOptions({
  queryKey: ["projects"],
  queryFn: async () => (await body(api.GET("/api/v1/projects"))).items.toSorted((a, b) => a.name.localeCompare(b.name)),
  staleTime: 15_000,
});

/** Whether a change is running. Only one thing at a time happens to a database. */
export const isBusy = (db: Database) => !!db.operation && !["Succeeded", "Failed"].includes(db.operation.phase);
const changing = (db: Database) => isBusy(db) || !["Ready", "Stopped", "Failed"].includes(db.status.phase);

export const databases = queryOptions({
  queryKey: ["databases"],
  queryFn: async () =>
    (await body(api.GET("/api/v1/databases"))).items.toSorted((a, b) => a.name.localeCompare(b.name) || a.project.localeCompare(b.project)),
  // Often while something is happening, seldom otherwise.
  refetchInterval: ({ state }) => (state.data?.some(changing) ? 3_000 : 15_000),
});

export const useMe = () => useQuery(me);
export const useProjects = () => useQuery(projects);
export const useDatabases = () => useQuery(databases);

const database = (project: string, name: string) =>
  queryOptions({
    queryKey: ["databases", project, name],
    queryFn: () => body(api.GET("/api/v1/projects/{project}/databases/{database}", { params: { path: { project, database: name } } })),
    refetchInterval: ({ state }) => (state.data && changing(state.data) ? 2_000 : 15_000),
  });
export const useDatabase = (project: string, name: string) => useQuery(database(project, name));

/** An operation with its steps, while it runs. */
export const useOperation = (project: string, operation: string, running: boolean) =>
  useQuery({
    queryKey: ["operations", project, operation],
    queryFn: () => body(api.GET("/api/v1/projects/{project}/operations/{operation}", { params: { path: { project, operation } } })),
    enabled: running,
    refetchInterval: 2_000,
  });

export const usePresets = () => useQuery({ queryKey: ["presets"], queryFn: async () => (await body(api.GET("/api/v1/presets"))).items, staleTime: 60_000 });
export const useCatalog = () => useQuery({ queryKey: ["catalog"], queryFn: () => body(api.GET("/api/v1/catalog")), staleTime: 60_000 });

/** Takes in what a change answered, and asks again for what it touches: lists, and the use of quotas. */
export function useChanged() {
  const client = useQueryClient();
  return async (db?: Database) => {
    if (db) client.setQueryData(["databases", db.project, db.name], db);
    await Promise.all([client.invalidateQueries({ queryKey: ["databases"], exact: true }), client.invalidateQueries({ queryKey: ["projects"] })]);
  };
}

export function useCreateDatabase() {
  const changed = useChanged();
  return useMutation({
    mutationFn: ({ project, ...wanted }: NewDatabase & { project: string }) => body(api.POST("/api/v1/projects/{project}/databases", { params: { path: { project } }, body: wanted })),
    onSuccess: changed,
    onError: () => changed(), // Somebody else may have used the quota.
  });
}

const path = ({ project, name }: Database) => ({ params: { path: { project, database: name } } });

/** done is called whatever has become of the form by then: a form starts anew when what it shows is saved. */
export function useChangeDatabase(db: Database, done: (change: DatabaseChange) => void) {
  const changed = useChanged();
  return useMutation({
    mutationFn: (change: DatabaseChange) => body(api.PATCH("/api/v1/projects/{project}/databases/{database}", { ...path(db), body: change })),
    onSuccess: (saved, change) => {
      done(change);
      return changed(saved);
    },
  });
}

export const usePreview = (db: Database) =>
  useMutation({ mutationFn: (change: DatabaseChange) => body(api.POST("/api/v1/projects/{project}/databases/{database}/preview", { ...path(db), body: change })) });

export function useDeleteDatabase(db: Database) {
  const changed = useChanged();
  return useMutation({
    mutationFn: () => body(api.DELETE("/api/v1/projects/{project}/databases/{database}", path(db))),
    onSuccess: () => changed(),
  });
}
