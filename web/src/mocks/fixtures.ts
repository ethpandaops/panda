import type {
  Access,
  Connection,
  ConsentRequest,
  Info,
  Permissions,
  Session,
  Usage,
} from "@/lib/api";

const minutes = (n: number) => new Date(Date.now() - n * 60_000).toISOString();
const days = (n: number) => minutes(n * 24 * 60);
const inMinutes = (n: number) => new Date(Date.now() + n * 60_000).toISOString();

export const info: Info = {
  mcp_url: "https://panda.example.com/mcp",
  connect_md_url: "https://panda.example.com/connect.md",
  base_url: "https://panda.example.com",
};

export const adminSession: Session = {
  principal: "github:alexr",
  username: "alexr",
  name: "Alex Rivera",
  is_admin: true,
};

export const userSession: Session = {
  principal: "github:jordanm",
  username: "jordanm",
  is_admin: false,
};

export function connections(): Connection[] {
  return [
    {
      id: "conn_01JDQ7Z3K8",
      agent: {
        client_id: "https://claude.ai/oauth/mcp-oauth-client-metadata",
        name: "Claude",
        product: "Claude",
        kind: "client_metadata",
        host: "claude.ai",
        verified: true,
      },
      permissions: { all_data: true, datasources: [], workflows: [], features: [] },
      created_at: days(12),
      last_used_at: minutes(135),
      expires_at: inMinutes(60 * 24 * 30),
      calls_7d: 412,
    },
    {
      id: "conn_01JE2M4P9X",
      agent: {
        client_id: "dev_4b1f9e27c0",
        name: "Shell Agent",
        product: "Shell Agent",
        kind: "device",
        verified: false,
      },
      permissions: {
        all_data: false,
        datasources: ["clickhouse/xatu", "prometheus/metrics"],
        workflows: ["hive-tests"],
        features: ["ethnode", "faucet"],
      },
      created_at: days(3),
      last_used_at: minutes(4),
      expires_at: inMinutes(60 * 24 * 30),
      calls_7d: 1288,
    },
    {
      id: "conn_01JE5R8T2N",
      agent: {
        client_id: "https://chatgpt.com/oauth/codex-client-metadata",
        name: "Codex",
        product: "Codex",
        kind: "client_metadata",
        host: "chatgpt.com",
        verified: true,
      },
      permissions: {
        all_data: true,
        datasources: [],
        workflows: ["hive-tests", "sync-tests"],
        features: ["uploads"],
      },
      created_at: days(1),
      last_used_at: null,
      expires_at: inMinutes(60 * 24 * 14),
      calls_7d: 0,
    },
  ];
}

export const access: Access = {
  datasources: [
    {
      id: "clickhouse/xatu",
      type: "clickhouse",
      name: "xatu",
      description: "Raw network data from mainnet and testnets",
      datasets: ["xatu-raw", "otel-logs"],
    },
    {
      id: "clickhouse/xatu-cbt",
      type: "clickhouse",
      name: "xatu-cbt",
      description: "Aggregated tables built from xatu",
      datasets: ["xatu-cbt"],
    },
    {
      id: "prometheus/metrics",
      type: "prometheus",
      name: "metrics",
      description: "Devnet and infrastructure metrics",
    },
    { id: "dora/mainnet", type: "dora", name: "mainnet", description: "Beacon chain explorer" },
    { id: "dora/hoodi", type: "dora", name: "hoodi" },
  ],
  workflows: [
    {
      id: "hive-tests",
      description: "Conformance simulators against a client image",
    },
    {
      id: "sync-tests",
      description: "Syncs a client pair from scratch on a chosen network",
    },
  ],
  features: ["ethnode", "faucet", "uploads"],
};

const unverifiedAccess: Access = { ...access, workflows: [], features: ["ethnode"] };

const defaults: Permissions = { all_data: true, datasources: [], workflows: [], features: [] };

export function consentRequests(): Record<string, ConsentRequest> {
  return {
    req_claude: {
      id: "req_claude",
      flow: "authorization_code",
      agent: {
        client_id: "https://claude.ai/oauth/mcp-oauth-client-metadata",
        name: "Claude",
        product: "Claude",
        kind: "client_metadata",
        host: "claude.ai",
        verified: true,
      },
      expires_at: inMinutes(9),
      access,
      defaults,
    },
    req_unverified: {
      id: "req_unverified",
      flow: "authorization_code",
      agent: {
        client_id: "dcr_7f3a9c1e2b5d",
        name: "Research Assistant",
        product: "Other",
        kind: "registered",
        verified: false,
      },
      expires_at: inMinutes(9),
      access: unverifiedAccess,
      defaults,
    },
  };
}

export function deviceRequests(): Record<string, ConsentRequest> {
  return {
    "WDJB-MJHT": {
      id: "dev_req_wdjb",
      flow: "device",
      user_code: "WDJB-MJHT",
      agent: {
        client_id: "dev_91c2a7d4e8",
        name: "Shell Agent",
        product: "Shell Agent",
        kind: "device",
        verified: false,
      },
      expires_at: inMinutes(14),
      access,
      defaults,
    },
  };
}

function seeded(seed: number) {
  let s = seed;
  return () => {
    s = (s * 16807) % 2147483647;
    return (s - 1) / 2147483646;
  };
}

export function usage(): Usage {
  const rand = seeded(42);
  const products = [
    { product: "Claude", base: 180, growth: 4 },
    { product: "ChatGPT", base: 70, growth: 2.5 },
    { product: "Codex", base: 40, growth: 3.5 },
    { product: "Shell Agent", base: 25, growth: 1.5 },
  ];
  const daily: Usage["daily"] = [];
  const today = new Date();
  today.setUTCHours(0, 0, 0, 0);
  for (let i = 29; i >= 0; i--) {
    const date = new Date(today.getTime() - i * 86_400_000).toISOString().slice(0, 10);
    const weekday = new Date(date).getUTCDay();
    const weekend = weekday === 0 || weekday === 6 ? 0.55 : 1;
    for (const p of products) {
      const calls = Math.round((p.base + p.growth * (29 - i)) * weekend * (0.75 + rand() * 0.5));
      daily.push({ date, product: p.product, calls });
    }
  }
  const last7 = (product: string) =>
    daily
      .slice(-7 * products.length)
      .reduce((sum, d) => sum + (d.product === product ? d.calls : 0), 0);

  return {
    generated_at: minutes(2),
    totals: {
      users: 37,
      active_users_7d: 24,
      connections: 58,
      calls_7d: products.reduce((sum, p) => sum + last7(p.product), 0),
    },
    products: [
      {
        product: "Claude",
        connections: 26,
        users: 21,
        active_users_7d: 15,
        calls_7d: last7("Claude"),
        errors_7d: 31,
        denied_7d: 4,
        last_seen_at: minutes(1),
      },
      {
        product: "ChatGPT",
        connections: 14,
        users: 12,
        active_users_7d: 7,
        calls_7d: last7("ChatGPT"),
        errors_7d: 9,
        denied_7d: 0,
        last_seen_at: minutes(18),
      },
      {
        product: "Codex",
        connections: 11,
        users: 9,
        active_users_7d: 6,
        calls_7d: last7("Codex"),
        errors_7d: 0,
        denied_7d: 2,
        last_seen_at: minutes(47),
      },
      {
        product: "Shell Agent",
        connections: 7,
        users: 5,
        active_users_7d: 4,
        calls_7d: last7("Shell Agent"),
        errors_7d: 3,
        denied_7d: 11,
        last_seen_at: minutes(4),
      },
    ],
    daily,
  };
}
