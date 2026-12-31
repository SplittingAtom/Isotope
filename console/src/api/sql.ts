import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, body, type Database } from "./client";

const at = ({ project, name }: Database) => ({ project, database: name });

export interface Wanted {
  statement: string;
  allowChanges: boolean;
  signal: AbortSignal;
}

/** Runs one statement. The record of it is read again afterwards, whatever became of it. */
export function useRunSQL(db: Database) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ statement, allowChanges, signal }: Wanted) =>
      body(api.POST("/api/v1/projects/{project}/databases/{database}/sql", { params: { path: at(db) }, body: { statement, allowChanges }, signal })),
    onSettled: () => {
      void client.invalidateQueries({ queryKey: ["statements", db.project, db.name] });
    },
  });
}

/** What there is to complete while somebody types. Without it the editor works all the same. */
export const useSchema = (db: Database, enabled: boolean) =>
  useQuery({
    queryKey: ["schema of", db.project, db.name],
    queryFn: () => body(api.GET("/api/v1/projects/{project}/databases/{database}/schema", { params: { path: at(db) } })),
    enabled,
    retry: false,
    staleTime: 60_000,
  });

/** What was run in a database, latest first: everybody's for whoever manages it, and one's own otherwise. */
export const useStatements = ({ project, name }: Database) =>
  useInfiniteQuery({
    queryKey: ["statements", project, name],
    initialPageParam: "",
    queryFn: ({ pageParam: before }) =>
      body(api.GET("/api/v1/projects/{project}/statements", { params: { path: { project }, query: { database: name, limit: 20, ...(before ? { before } : {}) } } })),
    getNextPageParam: ({ next }) => next,
  });
