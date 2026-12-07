import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { ColumnDef } from "@tanstack/react-table";
import { useState } from "react";
import { AgentLink, PersonLink, RevokeReason, When } from "@/components/admin";
import { AgentAvatar } from "@/components/agent-avatar";
import { AgentHost } from "@/components/agent-identity";
import { DataTable, FilterSelect, type TableState } from "@/components/data-table";
import { PermissionChips } from "@/components/permission-chips";
import { ErrorState } from "@/components/states";
import {
  api,
  queryKeys,
  type AdminConnection,
  type AdminUser,
  type ConnectionFilter,
  type ConnectionStatus,
  type OperationUsage,
  type ProductUsage,
} from "@/lib/api";
import { formatDateTime, formatNumber } from "@/lib/format";
import { listParams } from "@/lib/table-state";
import { cn } from "@/lib/utils";

function Num({ value, tone }: { value: number; tone?: "destructive" | "warning" }) {
  return (
    <span
      className={cn(
        value === 0 && "text-muted-foreground",
        value > 0 && tone === "destructive" && "text-destructive",
        value > 0 && tone === "warning" && "text-warning-foreground",
      )}
    >
      {formatNumber(value)}
    </span>
  );
}

function numeric<T>(
  key: keyof T & string,
  header: string,
  opts: { tone?: "destructive" | "warning"; wide?: boolean } = {},
): ColumnDef<T> {
  return {
    id: key,
    accessorFn: (row) => row[key],
    header,
    cell: ({ getValue }) => <Num value={getValue() as number} tone={opts.tone} />,
    meta: { numeric: true, wide: opts.wide },
  };
}

function lastSeen<T>(key: keyof T & string, header: string): ColumnDef<T> {
  return {
    id: key,
    accessorFn: (row) => row[key],
    header,
    cell: ({ getValue }) => (
      <span className="text-muted-foreground">
        <When at={getValue() as string | null} />
      </span>
    ),
    meta: { numeric: true, last: true },
  };
}

const userColumns: ColumnDef<AdminUser>[] = [
  {
    id: "username",
    accessorKey: "username",
    header: "Person",
    cell: ({ row }) => (
      <div className="flex min-w-0 items-center gap-2">
        <PersonLink person={row.original} overlay />
        {row.original.name && row.original.name !== row.original.username ? (
          <span className="hidden truncate text-muted-foreground lg:inline">
            {row.original.name}
          </span>
        ) : null}
      </div>
    ),
    meta: { first: true, cellClassName: "max-w-72" },
  },
  {
    id: "products",
    header: "Agents",
    enableSorting: false,
    cell: ({ row }) =>
      row.original.products.length === 0 ? (
        <span className="text-muted-foreground">None</span>
      ) : (
        <span className="flex items-center -space-x-1.5" title={row.original.products.join(", ")}>
          {row.original.products.slice(0, 6).map((p) => (
            <AgentAvatar
              key={p}
              agent={{ name: p, product: p }}
              size="sm"
              className="ring-2 ring-card"
            />
          ))}
        </span>
      ),
    meta: { wide: true },
  },
  numeric<AdminUser>("connections", "Connections", { wide: true }),
  numeric<AdminUser>("calls_7d", "Calls (7d)"),
  numeric<AdminUser>("errors_7d", "Errors (7d)", { tone: "destructive", wide: true }),
  numeric<AdminUser>("denied_7d", "Denied (7d)", { tone: "warning", wide: true }),
  lastSeen<AdminUser>("last_seen_at", "Last seen"),
];

export function UsersTable({
  state,
  onStateChange,
}: {
  state: TableState;
  onStateChange: (state: TableState) => void;
}) {
  const params = listParams(state);
  const users = useQuery({
    queryKey: queryKeys.adminUsers(params),
    queryFn: () => api.adminUsers(params),
    placeholderData: keepPreviousData,
  });
  if (users.isError) {
    return (
      <ErrorState
        title="Couldn't load users"
        error={users.error}
        onRetry={() => void users.refetch()}
      />
    );
  }
  return (
    <DataTable
      columns={userColumns}
      data={users.data?.users ?? []}
      total={users.data?.total ?? 0}
      loading={users.isFetching}
      rowId={(u) => u.principal}
      state={state}
      onStateChange={onStateChange}
      searchPlaceholder="Search people"
      empty={state.search ? "Nobody matches." : "Nobody has signed in yet."}
    />
  );
}

const agentColumns: ColumnDef<ProductUsage>[] = [
  {
    id: "product",
    accessorKey: "product",
    header: "Agent",
    cell: ({ row }) => <AgentLink product={row.original.product} overlay />,
    meta: { first: true, cellClassName: "max-w-72" },
  },
  numeric<ProductUsage>("connections", "Connections", { wide: true }),
  numeric<ProductUsage>("users", "Users", { wide: true }),
  numeric<ProductUsage>("active_users_7d", "Active (7d)", { wide: true }),
  numeric<ProductUsage>("calls_7d", "Calls (7d)"),
  numeric<ProductUsage>("errors_7d", "Errors (7d)", { tone: "destructive", wide: true }),
  numeric<ProductUsage>("denied_7d", "Denied (7d)", { tone: "warning", wide: true }),
  lastSeen<ProductUsage>("last_seen_at", "Last seen"),
];

export function AgentsTable({
  state,
  onStateChange,
  compact,
}: {
  state: TableState;
  onStateChange: (state: TableState) => void;
  compact?: boolean;
}) {
  const params = listParams(state);
  const agents = useQuery({
    queryKey: queryKeys.adminAgents(params),
    queryFn: () => api.adminAgents(params),
    placeholderData: keepPreviousData,
  });
  if (agents.isError) {
    return (
      <ErrorState
        title="Couldn't load agents"
        error={agents.error}
        onRetry={() => void agents.refetch()}
      />
    );
  }
  return (
    <DataTable
      columns={agentColumns}
      data={agents.data?.agents ?? []}
      total={agents.data?.total ?? 0}
      loading={agents.isFetching}
      rowId={(a) => a.product}
      state={state}
      onStateChange={onStateChange}
      searchPlaceholder={compact ? undefined : "Search agents"}
      footer={!compact}
      empty={state.search ? "No agent matches." : "No agents have connected yet."}
    />
  );
}

function connectionColumns(by: "person" | "agent"): ColumnDef<AdminConnection>[] {
  return [
    {
      id: by === "person" ? "username" : "agent",
      accessorFn: (c) => (by === "person" ? c.username : c.agent.name),
      header: by === "person" ? "Person" : "Agent",
      cell: ({ row }) => {
        const c = row.original;
        return (
          <div className="flex min-w-0 flex-col items-start gap-1">
            {by === "person" ? (
              <PersonLink person={c} />
            ) : (
              <AgentLink product={c.agent.product} name={c.agent.name} />
            )}
            <span className="flex max-w-full min-w-0 items-center gap-2 pl-[38px] text-xs text-muted-foreground">
              <AgentHost agent={c.agent} />
              <span className="truncate font-mono" title={`Client ID: ${c.agent.client_id}`}>
                {c.agent.client_id}
              </span>
            </span>
          </div>
        );
      },
      meta: { first: true, cellClassName: "max-w-72 py-2.5" },
    },
    {
      id: "status",
      accessorKey: "status",
      header: "Access",
      cell: ({ row }) => {
        const c = row.original;
        if (c.status === "revoked") {
          return (
            <span
              className="text-muted-foreground"
              title={c.revoked_at ? formatDateTime(c.revoked_at) : undefined}
            >
              <RevokeReason reason={c.revoked_reason} />
            </span>
          );
        }
        if (c.status === "expired") {
          return <span className="text-muted-foreground">Expired after going unused</span>;
        }
        return <PermissionChips permissions={c.permissions} />;
      },
      meta: { wide: true },
    },
    numeric<AdminConnection>("calls_7d", "Calls (7d)"),
    numeric<AdminConnection>("errors_7d", "Errors (7d)", { tone: "destructive", wide: true }),
    numeric<AdminConnection>("denied_7d", "Denied (7d)", { tone: "warning", wide: true }),
    {
      id: "last_used_at",
      accessorKey: "last_used_at",
      header: "Last used",
      cell: ({ row }) => {
        const c = row.original;
        return (
          <Link
            to="/admin/audit"
            search={{ connection: c.id }}
            className="rounded-sm text-muted-foreground outline-none hover:text-foreground hover:underline focus-visible:ring-[3px] focus-visible:ring-ring/50"
            aria-label={`Audit log for ${c.agent.name} used by ${c.username}`}
          >
            <When at={c.last_used_at} />
          </Link>
        );
      },
      meta: { numeric: true, last: true },
    },
  ];
}

const statusOptions: { value: ConnectionStatus | "all"; label: string }[] = [
  { value: "all", label: "Any status" },
  { value: "active", label: "Active" },
  { value: "expired", label: "Expired" },
  { value: "revoked", label: "Revoked" },
];

export function ConnectionsTable({
  filter,
  by,
}: {
  filter: ConnectionFilter;
  by: "person" | "agent";
}) {
  const [status, setStatus] = useState<ConnectionStatus | "all">("all");
  const [state, setState] = useState<TableState>({
    search: "",
    sorting: [{ id: "last_used_at", desc: true }],
    pagination: { pageIndex: 0, pageSize: 10 },
  });
  const scoped = { ...filter, status: status === "all" ? undefined : status };
  const params = listParams(state);
  const connections = useQuery({
    queryKey: queryKeys.adminConnections(scoped, params),
    queryFn: () => api.adminConnections(scoped, params),
    placeholderData: keepPreviousData,
  });
  if (connections.isError) {
    return (
      <ErrorState
        title="Couldn't load connections"
        error={connections.error}
        onRetry={() => void connections.refetch()}
      />
    );
  }
  return (
    <DataTable
      columns={connectionColumns(by)}
      data={connections.data?.connections ?? []}
      total={connections.data?.total ?? 0}
      loading={connections.isFetching}
      rowId={(c) => c.id}
      state={state}
      onStateChange={setState}
      rowClassName={(c) => (c.status === "active" ? undefined : "text-muted-foreground")}
      searchPlaceholder={by === "person" ? "Search people or clients" : "Search agents or clients"}
      filters={
        <FilterSelect
          label="Status"
          value={status}
          options={statusOptions}
          onChange={(v) => {
            setStatus(v);
            setState((s) => ({ ...s, pagination: { ...s.pagination, pageIndex: 0 } }));
          }}
        />
      }
      empty={state.search || status !== "all" ? "No connection matches." : "No connections."}
    />
  );
}

const operationColumns: ColumnDef<OperationUsage>[] = [
  {
    id: "operation",
    accessorKey: "operation",
    header: "Operation",
    cell: ({ getValue }) => <span className="font-mono text-[13px]">{getValue() as string}</span>,
    meta: { first: true },
  },
  numeric<OperationUsage>("calls_7d", "Calls"),
  numeric<OperationUsage>("errors_7d", "Errors", { tone: "destructive", wide: true }),
  numeric<OperationUsage>("denied_7d", "Denied", { tone: "warning", wide: true }),
  numeric<OperationUsage>("users_7d", "People", { wide: true }),
  lastSeen<OperationUsage>("last_at", "Last called"),
];

export function OperationsTable({ operations }: { operations: OperationUsage[] }) {
  const [state, setState] = useState<TableState>({
    search: "",
    sorting: [{ id: "calls_7d", desc: true }],
    pagination: { pageIndex: 0, pageSize: 10 },
  });
  return (
    <DataTable
      columns={operationColumns}
      data={operations}
      rowId={(o) => o.operation}
      state={state}
      onStateChange={setState}
      searchPlaceholder="Search operations"
      empty={state.search ? "No operation matches." : "No calls in the last 7 days."}
    />
  );
}
