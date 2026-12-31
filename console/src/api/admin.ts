import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, body, type Catalog, type Limits, type NewObjectStore, type NewProject, type Parameter, type PresetSize, type ProjectChange, type StoreKeys } from "./client";

const all = <T>(answer: Promise<{ data?: { items: T[] } }>) => body(answer).then(({ items }) => items);
const named = (name: string) => ({ params: { path: { name } } });

export const useStores = (enabled = true) =>
  useQuery({
    queryKey: ["object-stores"],
    queryFn: () => all(api.GET("/api/v1/object-stores")),
    enabled,
    refetchInterval: ({ state }) => (state.data?.some(({ status }) => status.phase !== "Ready") ? 3_000 : 30_000),
  });
export const useParameters = () => useQuery({ queryKey: ["parameters"], queryFn: () => all(api.GET("/api/v1/parameters")) });
export const useNamespaces = () => useQuery({ queryKey: ["namespaces", "all"], queryFn: () => all(api.GET("/api/v1/namespaces", { params: { query: { all: true } } })) });
/** The limits in force follow a change a moment later. */
export const useLimits = () => useQuery({ queryKey: ["settings"], queryFn: () => body(api.GET("/api/v1/settings")), refetchInterval: 10_000 });
export const useUsage = () => useQuery({ queryKey: ["usage"], queryFn: () => body(api.GET("/api/v1/usage")), refetchInterval: 60_000 });

/** Something an administrator or an owner does. It asks again for what it touches before it says so. */
function useAct<T, R>(act: (what: T) => Promise<R>, touched: string[], done: (what: T) => string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: act,
    onSuccess: async (_, what) => {
      await Promise.all(touched.map((key) => client.invalidateQueries({ queryKey: [key] })));
      toast.success(done(what));
    },
  });
}

export const useRegisterStore = () => useAct((store: NewObjectStore) => body(api.POST("/api/v1/object-stores", { body: store })), ["object-stores"], ({ name }) => `${name} works and is registered`);
export const useReplaceKeys = (name: string) => useAct((keys: StoreKeys) => api.PUT("/api/v1/object-stores/{name}/keys", { ...named(name), body: keys }), ["object-stores"], () => "The new keys work and are in use");
export const useDeleteStore = () => useAct((name: string) => api.DELETE("/api/v1/object-stores/{name}", named(name)), ["object-stores"], (name) => `${name} is forgotten`);
export const usePublish = () => useAct((catalog: Catalog) => body(api.PUT("/api/v1/catalog", { body: catalog })), ["catalog", "databases"], () => "Published");
export const useSavePreset = () =>
  useAct(({ name, size }: { name: string; size: PresetSize }) => body(api.PUT("/api/v1/presets/{name}", { ...named(name), body: size })), ["presets"], ({ name }) => `${name} is saved`);
export const useDeletePreset = () => useAct((name: string) => api.DELETE("/api/v1/presets/{name}", named(name)), ["presets"], (name) => `${name} is removed`);
export const useSaveParameters = () => useAct((items: Parameter[]) => body(api.PUT("/api/v1/parameters", { body: { items } })), ["parameters"], () => "Saved");
export const useAdmit = () =>
  useAct(
    ({ name, admitted }: { name: string; admitted: boolean }): Promise<unknown> => (admitted ? api.PUT("/api/v1/namespaces/{name}", named(name)) : api.DELETE("/api/v1/namespaces/{name}", named(name))),
    ["namespaces"],
    ({ name, admitted }) => (admitted ? `${name} can receive credentials` : `${name} receives no more credentials`),
  );
export const useSaveLimits = () => useAct((limits: Limits) => body(api.PUT("/api/v1/settings", { body: limits })), ["settings", "projects"], () => "Saved");
export const useCreateProject = () => useAct((project: NewProject) => body(api.POST("/api/v1/projects", { body: project })), ["projects"], ({ name }) => `${name} is created`);
export const useChangeProject = (project: string) =>
  useAct((change: ProjectChange) => body(api.PATCH("/api/v1/projects/{project}", { params: { path: { project } }, body: change })), ["projects"], () => "Saved");
export const useDeleteProject = () => useAct((project: string) => api.DELETE("/api/v1/projects/{project}", { params: { path: { project } } }), ["projects"], (project) => `${project} is being deleted`);
