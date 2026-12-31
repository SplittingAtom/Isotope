import { QueryClient, queryOptions, useQuery } from "@tanstack/react-query";
import { api, body, type Database, Refusal } from "./client";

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

const changing = (db: Database) => !["Ready", "Stopped", "Failed"].includes(db.status.phase);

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
