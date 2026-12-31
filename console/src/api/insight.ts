import { keepPreviousData, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { api, body, type Database } from "./client";

export const ranges = { "1h": "Last hour", "6h": "Last 6 hours", "24h": "Last 24 hours", "7d": "Last 7 days" } as const;
export type Range = keyof typeof ranges;

export const orders = { "total-time": "Total time", "mean-time": "Average time", calls: "Runs", rows: "Rows" } as const;
export type Order = keyof typeof orders;

export const severities = { all: "Everything", warning: "Warnings and errors", error: "Errors" } as const;
export type Severity = keyof typeof severities;

const at = ({ project, name }: Database) => ({ project, database: name });
const key = ({ project, name }: Database, ...rest: string[]) => ["databases", project, name, ...rest];

export const useMetrics = (db: Database, range: Range) =>
  useQuery({
    queryKey: key(db, "metrics", range),
    queryFn: () => body(api.GET("/api/v1/projects/{project}/databases/{database}/metrics", { params: { path: at(db), query: { range } } })),
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
  });

export const useTopQueries = (db: Database, order: Order) =>
  useQuery({
    queryKey: key(db, "top-queries", order),
    queryFn: () => body(api.GET("/api/v1/projects/{project}/databases/{database}/top-queries", { params: { path: at(db), query: { order, limit: 50 } } })),
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
  });

export const useLogs = (db: Database, severity: Severity, instance: string, follow: boolean) =>
  useQuery({
    queryKey: key(db, "logs", severity, instance),
    queryFn: () => body(api.GET("/api/v1/projects/{project}/databases/{database}/logs", { params: { path: at(db), query: { severity, limit: 300, ...(instance ? { instance } : {}) } } })),
    refetchInterval: follow && 5_000,
    placeholderData: keepPreviousData,
  });

const ended = (phase: string) => phase === "Succeeded" || phase === "Failed";

/** Everything that was done to a database, latest first. */
export const useOperations = ({ project, name }: Database) =>
  useInfiniteQuery({
    queryKey: ["operations of", project, name],
    initialPageParam: "",
    queryFn: ({ pageParam: before }) =>
      body(api.GET("/api/v1/projects/{project}/operations", { params: { path: { project }, query: { database: name, ...(before ? { before } : {}) } } })),
    getNextPageParam: ({ next }) => next,
    refetchInterval: ({ state }) => (state.data?.pages.some(({ items }) => items.some(({ phase }) => !ended(phase))) ? 3_000 : 15_000),
  });

/** Who did what, latest first: in a project, or in the whole installation. */
export const useAudit = (project?: string) =>
  useInfiniteQuery({
    queryKey: ["audit", project],
    initialPageParam: "",
    queryFn: ({ pageParam: before }) => {
      const query = before ? { before } : {};
      return body(project === undefined ? api.GET("/api/v1/audit", { params: { query } }) : api.GET("/api/v1/projects/{project}/audit", { params: { path: { project }, query } }));
    },
    getNextPageParam: ({ next }) => next,
  });
