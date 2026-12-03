import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, queryKeys, type Connection, type Permission } from "@/lib/api";

type Snapshot = { connections: Connection[] } | undefined;

function useConnectionsCache() {
  const qc = useQueryClient();
  return {
    async snapshot(update: (list: Connection[]) => Connection[]) {
      await qc.cancelQueries({ queryKey: queryKeys.connections });
      const previous = qc.getQueryData<{ connections: Connection[] }>(queryKeys.connections);
      if (previous) {
        qc.setQueryData(queryKeys.connections, { connections: update(previous.connections) });
      }
      return previous;
    },
    restore(previous: Snapshot) {
      if (previous) qc.setQueryData(queryKeys.connections, previous);
    },
    invalidate() {
      return qc.invalidateQueries({ queryKey: queryKeys.connections });
    },
  };
}

function errorMessage(err: unknown) {
  return err instanceof Error ? err.message : "Something went wrong.";
}

export function useUpdatePermissions() {
  const cache = useConnectionsCache();
  return useMutation({
    mutationFn: (vars: { connection: Connection; permissions: Permission[] }) =>
      api.updateConnection(vars.connection.id, vars.permissions),
    onMutate: (vars) =>
      cache.snapshot((list) =>
        list.map((c) =>
          c.id === vars.connection.id ? { ...c, permissions: vars.permissions } : c,
        ),
      ),
    onError: (err, vars, previous) => {
      cache.restore(previous);
      toast.error(`Couldn't update ${vars.connection.agent.name}`, {
        description: errorMessage(err),
      });
    },
    onSuccess: (_data, vars) => {
      toast.success(`Updated permissions for ${vars.connection.agent.name}`);
    },
    onSettled: () => cache.invalidate(),
  });
}

export function useRevokeConnection() {
  const cache = useConnectionsCache();
  return useMutation({
    mutationFn: (connection: Connection) => api.revokeConnection(connection.id),
    onMutate: (connection) => cache.snapshot((list) => list.filter((c) => c.id !== connection.id)),
    onError: (err, connection, previous) => {
      cache.restore(previous);
      toast.error(`Couldn't revoke ${connection.agent.name}`, { description: errorMessage(err) });
    },
    onSuccess: (_data, connection) => {
      toast.success(`Revoked access for ${connection.agent.name}`);
    },
    onSettled: () => cache.invalidate(),
  });
}

export function useRevokeAll() {
  const cache = useConnectionsCache();
  return useMutation({
    mutationFn: () => api.revokeAllConnections(),
    onMutate: () => cache.snapshot(() => []),
    onError: (err, _vars, previous) => {
      cache.restore(previous);
      toast.error("Couldn't revoke all agents", { description: errorMessage(err) });
    },
    onSuccess: () => {
      toast.success("Revoked access for all agents");
    },
    onSettled: () => cache.invalidate(),
  });
}
