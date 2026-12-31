import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, body, type NewToken, type Token } from "./client";

export const useTokens = () => useQuery({ queryKey: ["tokens"], queryFn: () => body(api.GET("/api/v1/tokens")).then(({ items }) => items) });

export function useCreateToken() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (token: NewToken) => body(api.POST("/api/v1/tokens", { body: token })),
    // The answer has the token, which is not to stay in memory longer than it is shown.
    gcTime: 0,
    onSuccess: () => client.invalidateQueries({ queryKey: ["tokens"] }),
  });
}

export function useRevokeToken() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id }: Token) => api.DELETE("/api/v1/tokens/{id}", { params: { path: { id } } }),
    onSuccess: async (_, { name }) => {
      await client.invalidateQueries({ queryKey: ["tokens"] });
      toast.success(`${name} is revoked`);
    },
  });
}
