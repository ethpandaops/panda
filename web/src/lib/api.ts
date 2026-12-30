import { z } from "zod";
import type { ListParams } from "@/lib/table-state";

export const permissionsSchema = z.object({
  all_data: z.boolean(),
  datasources: z.array(z.string()),
  workflows: z.array(z.string()),
  features: z.array(z.string()),
});
export type Permissions = z.infer<typeof permissionsSchema>;

export const accessSchema = z.object({
  datasources: z.array(
    z.object({
      id: z.string(),
      type: z.string(),
      name: z.string(),
      description: z.string().optional(),
      datasets: z.array(z.string()).optional(),
    }),
  ),
  workflows: z.array(z.object({ id: z.string(), description: z.string().optional() })),
  features: z.array(z.string()),
});
export type Access = z.infer<typeof accessSchema>;

export const infoSchema = z.object({
  mcp_url: z.string(),
  connect_md_url: z.string(),
  base_url: z.string(),
});
export type Info = z.infer<typeof infoSchema>;

export const sessionSchema = z.object({
  principal: z.string(),
  username: z.string(),
  name: z.string().optional(),
  avatar_url: z.string().optional(),
  is_admin: z.boolean(),
});
export type Session = z.infer<typeof sessionSchema>;

export const agentSchema = z.object({
  client_id: z.string(),
  name: z.string(),
  product: z.string(),
  kind: z.enum(["client_metadata", "registered", "device"]),
  host: z.string().optional(),
  verified: z.boolean(),
});
export type Agent = z.infer<typeof agentSchema>;

export const connectionSchema = z.object({
  id: z.string(),
  agent: agentSchema,
  permissions: permissionsSchema,
  created_at: z.string(),
  last_used_at: z.string().nullable(),
  expires_at: z.string(),
  calls_7d: z.number(),
  clusters_approved_at: z.string().optional(),
});
export type Connection = z.infer<typeof connectionSchema>;

export const connectionsSchema = z.object({ connections: z.array(connectionSchema) });

export const consentRequestSchema = z.object({
  id: z.string(),
  flow: z.enum(["authorization_code", "device"]),
  user_code: z.string().optional(),
  agent: agentSchema,
  expires_at: z.string(),
  access: accessSchema,
  defaults: permissionsSchema,
});
export type ConsentRequest = z.infer<typeof consentRequestSchema>;

export const consentResultSchema = z.object({ redirect_url: z.string() });
export const deviceResultSchema = z.object({ agent_waiting: z.boolean() });

const productUsageSchema = z.object({
  product: z.string(),
  connections: z.number(),
  users: z.number(),
  active_users_7d: z.number(),
  calls_7d: z.number(),
  errors_7d: z.number(),
  denied_7d: z.number(),
  last_seen_at: z.string().nullable(),
});
export type ProductUsage = z.infer<typeof productUsageSchema>;

const dailyUsageSchema = z.array(
  z.object({ date: z.string(), product: z.string(), calls: z.number() }),
);
export type DailyUsage = z.infer<typeof dailyUsageSchema>;

const operationUsageSchema = z.object({
  operation: z.string(),
  calls_7d: z.number(),
  errors_7d: z.number(),
  denied_7d: z.number(),
  users_7d: z.number(),
  last_at: z.string(),
});
export type OperationUsage = z.infer<typeof operationUsageSchema>;

export const usageSchema = z.object({
  generated_at: z.string(),
  totals: z.object({
    users: z.number(),
    active_users_7d: z.number(),
    connections: z.number(),
    calls_7d: z.number(),
  }),
  daily: dailyUsageSchema,
  operations: z.array(operationUsageSchema),
});
export type Usage = z.infer<typeof usageSchema>;

const personSchema = z.object({
  principal: z.string(),
  username: z.string(),
  name: z.string(),
});
export type Person = z.infer<typeof personSchema>;

const adminUserSchema = personSchema.extend({
  created_at: z.string(),
  connections: z.number(),
  products: z.array(z.string()),
  calls_7d: z.number(),
  errors_7d: z.number(),
  denied_7d: z.number(),
  last_seen_at: z.string().nullable(),
});
export type AdminUser = z.infer<typeof adminUserSchema>;

const adminConnectionSchema = personSchema.extend({
  id: z.string(),
  agent: agentSchema,
  permissions: permissionsSchema,
  status: z.enum(["active", "expired", "revoked"]),
  created_at: z.string(),
  last_used_at: z.string().nullable(),
  revoked_at: z.string().nullable(),
  revoked_reason: z.string(),
  calls_7d: z.number(),
  errors_7d: z.number(),
  denied_7d: z.number(),
});
export type AdminConnection = z.infer<typeof adminConnectionSchema>;

export type ConnectionStatus = AdminConnection["status"];

const adminDetailFields = {
  generated_at: z.string(),
  daily: dailyUsageSchema,
  operations: z.array(operationUsageSchema),
};

export const adminUsersSchema = z.object({ users: z.array(adminUserSchema), total: z.number() });
export const adminAgentsSchema = z.object({
  agents: z.array(productUsageSchema),
  total: z.number(),
});
export const adminConnectionsSchema = z.object({
  connections: z.array(adminConnectionSchema),
  total: z.number(),
});
export type ConnectionFilter = { principal?: string; product?: string; status?: ConnectionStatus };
export const adminUserDetailSchema = z.object({ user: adminUserSchema, ...adminDetailFields });
export type AdminUserDetail = z.infer<typeof adminUserDetailSchema>;
export const adminAgentDetailSchema = z.object({ agent: productUsageSchema, ...adminDetailFields });
export type AdminAgentDetail = z.infer<typeof adminAgentDetailSchema>;

export const auditEventSchema = personSchema.extend({
  id: z.number(),
  at: z.string(),
  kind: z.enum(["call", "connected", "permissions_changed", "revoked"]),
  connection_id: z.string(),
  product: z.string(),
  agent_name: z.string(),
  operation: z.string(),
  outcome: z.string(),
  detail: z.object({ permissions: permissionsSchema.optional(), reason: z.string().optional() }),
});
export type AuditEvent = z.infer<typeof auditEventSchema>;

export const auditPageSchema = z.object({
  events: z.array(auditEventSchema),
  next_before: z.number().nullable(),
});

export const auditFilterSchema = z.object({
  principal: z.string().optional(),
  product: z.string().optional(),
  connection: z.string().optional(),
  kind: z.enum(["call", "connected", "permissions_changed", "revoked"]).optional(),
  outcome: z.enum(["ok", "error", "denied"]).optional(),
});
export type AuditFilter = z.infer<typeof auditFilterSchema>;

const errorBodySchema = z.object({ error: z.string(), message: z.string() });

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

export const API_BASE = "/api/hosted/v1";

type Method = "GET" | "POST" | "PATCH" | "DELETE";

async function request<T>(
  method: Method,
  path: string,
  schema: z.ZodType<T> | null,
  body?: unknown,
): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (method !== "GET") {
    headers["Content-Type"] = "application/json";
    headers["X-Panda-CSRF"] = "1";
  }

  let res: Response;
  try {
    res = await fetch(API_BASE + path, {
      method,
      headers,
      credentials: "same-origin",
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, "network_error", "Could not reach panda. Check your connection.");
  }

  if (!res.ok) {
    const parsed = errorBodySchema.safeParse(await res.json().catch(() => null));
    throw new ApiError(
      res.status,
      parsed.success ? parsed.data.error : "http_error",
      parsed.success ? parsed.data.message : `Request failed with status ${res.status}.`,
    );
  }

  if (schema === null || res.status === 204) {
    return undefined as T;
  }

  const result = schema.safeParse(await res.json().catch(() => null));
  if (!result.success) {
    throw new ApiError(res.status, "invalid_response", "panda returned an unexpected response.");
  }
  return result.data;
}

export const api = {
  info: () => request("GET", "/info", infoSchema),
  session: async (): Promise<Session | null> => {
    try {
      return await request("GET", "/session", sessionSchema);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return null;
      throw err;
    }
  },
  connections: () => request("GET", "/connections", connectionsSchema),
  access: () => request("GET", "/access", accessSchema),
  updateConnection: (id: string, permissions: Permissions) =>
    request("PATCH", `/connections/${encodeURIComponent(id)}`, connectionSchema, { permissions }),
  revokeConnection: (id: string) =>
    request("DELETE", `/connections/${encodeURIComponent(id)}`, null),
  revokeAllConnections: () => request("DELETE", "/connections", null),
  consent: (id: string) =>
    request("GET", `/consent/${encodeURIComponent(id)}`, consentRequestSchema),
  decideConsent: (id: string, decision: "allow" | "deny", permissions: Permissions) =>
    request("POST", `/consent/${encodeURIComponent(id)}`, consentResultSchema, {
      decision,
      permissions,
    }),
  device: (userCode: string) =>
    request("GET", `/device/${encodeURIComponent(userCode)}`, consentRequestSchema),
  decideDevice: (userCode: string, decision: "allow" | "deny", permissions: Permissions) =>
    request("POST", `/device/${encodeURIComponent(userCode)}`, deviceResultSchema, {
      decision,
      permissions,
    }),
  usage: () => request("GET", "/admin/usage", usageSchema),
  adminUsers: (params: ListParams) =>
    request("GET", `/admin/users?${query(params)}`, adminUsersSchema),
  adminAgents: (params: ListParams) =>
    request("GET", `/admin/agents?${query(params)}`, adminAgentsSchema),
  adminConnections: (filter: ConnectionFilter, params: ListParams) =>
    request("GET", `/admin/connections?${query({ ...filter, ...params })}`, adminConnectionsSchema),
  adminUser: (principal: string) =>
    request("GET", `/admin/users/${encodeURIComponent(principal)}`, adminUserDetailSchema),
  adminAgent: (product: string) =>
    request("GET", `/admin/agents/${encodeURIComponent(product)}`, adminAgentDetailSchema),
  auditEvents: (filter: AuditFilter, before?: number, limit?: number) => {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(filter)) if (value) params.set(key, value);
    if (before) params.set("before", String(before));
    if (limit) params.set("limit", String(limit));
    return request("GET", `/admin/events?${params.toString()}`, auditPageSchema);
  },
  logout: async () => {
    const res = await fetch("/auth/logout", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json", "X-Panda-CSRF": "1" },
    });
    if (!res.ok && res.status !== 401) {
      throw new ApiError(res.status, "logout_failed", "Could not sign out. Try again.");
    }
  },
};

export const queryKeys = {
  info: ["info"] as const,
  session: ["session"] as const,
  connections: ["connections"] as const,
  access: ["access"] as const,
  consent: (id: string) => ["consent", id] as const,
  device: (code: string) => ["device", code] as const,
  usage: ["admin", "usage"] as const,
  adminUsers: (params: ListParams) => ["admin", "users", params] as const,
  adminAgents: (params: ListParams) => ["admin", "agents", params] as const,
  adminConnections: (filter: ConnectionFilter, params: ListParams) =>
    ["admin", "connections", filter, params] as const,
  adminUser: (principal: string) => ["admin", "user", principal] as const,
  adminAgent: (product: string) => ["admin", "agent", product] as const,
  audit: (filter: AuditFilter, limit?: number) => ["admin", "audit", filter, limit] as const,
};

function query(values: Record<string, string | number | undefined>) {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(values)) {
    if (value !== undefined && value !== "") params.set(key, String(value));
  }
  return params.toString();
}

export function loginUrl(returnTo = window.location.pathname + window.location.search) {
  return `/auth/login?return_to=${encodeURIComponent(returnTo)}`;
}
