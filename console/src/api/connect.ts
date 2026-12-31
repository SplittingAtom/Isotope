import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, body, type Credential, type Database, type NewCredential, type NewPersonalCredential } from "./client";

const of = ({ project, name }: Database) => ({ project, database: name });
const key = ({ project, name }: Database) => ["databases", project, name, "credentials"];
const pending = ({ status }: Credential) => !["Ready", "Failed"].includes(status.phase);

export const useCredentials = (db: Database) =>
  useQuery({
    queryKey: key(db),
    queryFn: () => body(api.GET("/api/v1/projects/{project}/databases/{database}/credentials", { params: { path: of(db) } })).then(({ items }) => items),
    refetchInterval: ({ state }) => (state.data?.some(pending) ? 1_500 : 15_000),
  });

/** The namespaces that a credential can go into. */
export const useAdmitted = () =>
  useQuery({ queryKey: ["namespaces"], queryFn: () => body(api.GET("/api/v1/namespaces")).then(({ items }) => items.filter(({ accepts }) => accepts).map(({ name }) => name)) });

export const useConnectionOptions = () => useQuery({ queryKey: ["connection-options"], queryFn: () => body(api.GET("/api/v1/connection-options")) });

export function useIssue(db: Database) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (wanted: NewCredential) => body(api.POST("/api/v1/projects/{project}/databases/{database}/credentials", { params: { path: of(db) }, body: wanted })),
    onSuccess: () => client.invalidateQueries({ queryKey: key(db) }),
  });
}

export function useIssuePersonal(db: Database) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (wanted: NewPersonalCredential) => body(api.POST("/api/v1/projects/{project}/databases/{database}/personal-credentials", { params: { path: of(db) }, body: wanted })),
    // The answer has the password, which is not to stay in memory longer than it is shown.
    gcTime: 0,
    onSuccess: () => client.invalidateQueries({ queryKey: key(db) }),
  });
}

export function useBecomeSuperuser(db: Database) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (hours: number) => body(api.POST("/api/v1/projects/{project}/databases/{database}/superuser-credentials", { params: { path: of(db) }, body: { database: db.name, hours } })),
    gcTime: 0, // As above.
    onSuccess: () => client.invalidateQueries({ queryKey: key(db) }),
  });
}

export function useRotate(db: Database) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ name }: Credential) => body(api.POST("/api/v1/projects/{project}/databases/{database}/credentials/{credential}/rotate", { params: { path: { ...of(db), credential: name } } })),
    onSuccess: async (_, { name }) => {
      await client.invalidateQueries({ queryKey: key(db) });
      toast.success(`${name} has a new password`);
    },
  });
}

export function useRevoke(db: Database) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ name }: Credential) => api.DELETE("/api/v1/projects/{project}/databases/{database}/credentials/{credential}", { params: { path: { ...of(db), credential: name } } }),
    onSuccess: async (_, { name }) => {
      await client.invalidateQueries({ queryKey: key(db) });
      toast.success(`${name} is revoked`);
    },
  });
}
