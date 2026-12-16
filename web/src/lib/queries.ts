import { useQuery } from "@tanstack/react-query";
import { api, queryKeys } from "@/lib/api";

export function useSession() {
  return useQuery({ queryKey: queryKeys.session, queryFn: api.session, staleTime: 60_000 });
}

export function useInfo() {
  return useQuery({ queryKey: queryKeys.info, queryFn: api.info, staleTime: Infinity });
}

export function useConnections(enabled = true) {
  return useQuery({ queryKey: queryKeys.connections, queryFn: api.connections, enabled });
}

export function useAccess() {
  return useQuery({ queryKey: queryKeys.access, queryFn: api.access, staleTime: 60_000 });
}
