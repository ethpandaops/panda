import { Link } from "@tanstack/react-router";
import { ChevronRightIcon, LockIcon } from "lucide-react";
import { useMemo, type ReactNode } from "react";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";
import { AgentAvatar } from "@/components/agent-avatar";
import { AgentHost } from "@/components/agent-identity";
import { PermissionChips } from "@/components/permission-chips";
import { RequireSession } from "@/components/require-session";
import { PageState } from "@/components/states";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  ChartContainer,
  ChartLegend,
  ChartLegendContent,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from "@/components/ui/chart";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { UserAvatar } from "@/components/user-avatar";
import type { AdminConnection, DailyUsage, OperationUsage, Person } from "@/lib/api";
import {
  formatCompact,
  formatDateTime,
  formatNumber,
  formatShortDate,
  relativeTime,
} from "@/lib/format";
import { cn } from "@/lib/utils";

export function AdminGate({ children, fallback }: { children: ReactNode; fallback: ReactNode }) {
  return (
    <RequireSession fallback={fallback}>
      {(session) => (session.is_admin ? children : <Forbidden />)}
    </RequireSession>
  );
}

export function Forbidden() {
  return (
    <PageState
      icon={LockIcon}
      title="Admins only"
      description="You don't have access to usage data."
    >
      <Button asChild variant="outline" size="sm">
        <Link to="/">Go home</Link>
      </Button>
    </PageState>
  );
}

const tabClass =
  "relative inline-flex h-10 items-center px-1 text-sm font-medium text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50";
const tabActive = {
  className:
    "text-foreground! after:absolute after:inset-x-0 after:-bottom-px after:h-0.5 after:rounded-full after:bg-foreground",
};

export function AdminNav() {
  return (
    <nav aria-label="Admin" className="mb-8 flex gap-6 border-b">
      <Link
        to="/admin"
        className={tabClass}
        activeProps={tabActive}
        activeOptions={{ exact: true }}
      >
        Overview
      </Link>
      <Link to="/admin/users" className={tabClass} activeProps={tabActive}>
        Users
      </Link>
      <Link to="/admin/audit" className={tabClass} activeProps={tabActive}>
        Audit log
      </Link>
    </nav>
  );
}

export function Breadcrumb({ children }: { children: ReactNode }) {
  return (
    <div className="mb-3 flex items-center gap-1 text-sm text-muted-foreground">
      {children}
      <ChevronRightIcon className="size-3.5" aria-hidden />
    </div>
  );
}

export type StatItem = { label: string; value: number; tone?: "destructive" | "warning" };

export function StatGrid({ stats }: { stats: StatItem[] }) {
  return (
    <div className="grid grid-cols-2 gap-px overflow-hidden rounded-md border bg-border lg:grid-cols-4">
      {stats.map((s) => (
        <div key={s.label} className="bg-card px-5 py-5">
          <div className="text-[13px] leading-5 text-muted-foreground">{s.label}</div>
          <div
            className={cn(
              "mt-1 text-[26px] leading-8 font-semibold tabular-nums",
              s.value > 0 && s.tone === "destructive" && "text-destructive",
              s.value > 0 && s.tone === "warning" && "text-warning-foreground",
            )}
          >
            {formatNumber(s.value)}
          </div>
        </div>
      ))}
    </div>
  );
}

export function Section({
  title,
  aside,
  children,
}: {
  title: ReactNode;
  aside?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="mt-6 overflow-hidden rounded-md border bg-card">
      <div className="flex h-14 items-center justify-between gap-4 border-b px-5">
        <h2 className="text-[15px] font-semibold">{title}</h2>
        {aside ? <div className="text-[13px] text-muted-foreground">{aside}</div> : null}
      </div>
      {children}
    </section>
  );
}

export function EmptyRow({ children }: { children: ReactNode }) {
  return <p className="px-5 py-10 text-center text-sm text-muted-foreground">{children}</p>;
}

export function NumHead({ children, wide }: { children: ReactNode; wide?: boolean }) {
  return (
    <TableHead className={cn("h-10 text-right", wide && "hidden md:table-cell")}>
      {children}
    </TableHead>
  );
}

export function NumCell({
  value,
  tone,
  wide,
}: {
  value: number;
  tone?: "destructive" | "warning";
  wide?: boolean;
}) {
  return (
    <TableCell
      className={cn(
        "text-right tabular-nums",
        wide && "hidden md:table-cell",
        value === 0 && "text-muted-foreground",
        value > 0 && tone === "destructive" && "text-destructive",
        value > 0 && tone === "warning" && "text-warning-foreground",
      )}
    >
      {formatNumber(value)}
    </TableCell>
  );
}

export function When({ at, empty = "Never" }: { at: string | null; empty?: string }) {
  if (!at) return <>{empty}</>;
  return (
    <time dateTime={at} title={formatDateTime(at)}>
      {relativeTime(at)}
    </time>
  );
}

const rowLink =
  "outline-none after:absolute after:inset-0 focus-visible:after:ring-[3px] focus-visible:after:ring-ring/50 focus-visible:after:ring-inset";

export function PersonLink({
  person,
  overlay,
  compact,
}: {
  person: Person;
  overlay?: boolean;
  compact?: boolean;
}) {
  return (
    <Link
      to="/admin/users/$principal"
      params={{ principal: person.principal }}
      className={cn(
        "group/person inline-flex min-w-0 items-center",
        compact ? "gap-1.5" : "gap-2.5",
        overlay && rowLink,
      )}
    >
      <UserAvatar session={person} className={compact ? "size-5 text-[9px]" : undefined} />
      <span
        className={cn(
          "truncate group-hover/person:underline",
          compact ? "text-foreground/80" : "font-medium",
        )}
      >
        {person.username || person.principal}
      </span>
    </Link>
  );
}

export function AgentLink({
  product,
  name,
  overlay,
  compact,
}: {
  product: string;
  name?: string;
  overlay?: boolean;
  compact?: boolean;
}) {
  return (
    <Link
      to="/admin/agents/$product"
      params={{ product }}
      className={cn(
        "group/agent inline-flex min-w-0 items-center",
        compact ? "gap-1.5" : "gap-2.5",
        overlay && rowLink,
      )}
    >
      <AgentAvatar agent={{ name: name || product, product }} size={compact ? "xs" : "sm"} />
      <span className="min-w-0 truncate">
        <span
          className={cn(
            "group-hover/agent:underline",
            compact ? "text-foreground/80" : "font-medium",
          )}
        >
          {name || product}
        </span>
        {name && name !== product ? (
          <span className="ml-1.5 text-muted-foreground">{product}</span>
        ) : null}
      </span>
    </Link>
  );
}

const revokeReasons: Record<string, string> = {
  revoked_by_user: "Disconnected by the person",
  revoked_by_agent: "Disconnected by the agent",
  refresh_token_reuse: "Revoked after a refresh token was reused",
  upstream_revoked: "Revoked when sign-in access ended",
};

export function RevokeReason({ reason }: { reason: string }) {
  return <>{revokeReasons[reason] ?? (reason ? `Revoked: ${reason}` : "Revoked")}</>;
}

export function ConnectionsTable({
  connections,
  by,
}: {
  connections: AdminConnection[];
  by: "person" | "agent";
}) {
  if (connections.length === 0) return <EmptyRow>No connections.</EmptyRow>;
  return (
    <Table>
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          <TableHead className="h-10 pl-5">{by === "person" ? "Person" : "Agent"}</TableHead>
          <TableHead className="hidden h-10 md:table-cell">Permissions</TableHead>
          <NumHead>Calls (7d)</NumHead>
          <NumHead wide>Errors (7d)</NumHead>
          <NumHead wide>Denied (7d)</NumHead>
          <TableHead className="h-10 pr-5 text-right">Last used</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {connections.map((c) => (
          <TableRow
            key={c.id}
            className={cn("h-16 hover:bg-muted/30", !c.active && "text-muted-foreground")}
          >
            <TableCell className="max-w-72 py-2.5 pl-5">
              <div className="flex min-w-0 flex-col items-start gap-1">
                {by === "person" ? (
                  <PersonLink person={c} />
                ) : (
                  <AgentLink product={c.agent.product} name={c.agent.name} />
                )}
                <span className="flex min-w-0 items-center gap-2 pl-[38px] text-xs text-muted-foreground">
                  <AgentHost agent={c.agent} />
                  <span className="truncate font-mono" title={`Client ID: ${c.agent.client_id}`}>
                    {c.agent.client_id}
                  </span>
                </span>
              </div>
            </TableCell>
            <TableCell className="hidden md:table-cell">
              {c.revoked_at ? (
                <span title={formatDateTime(c.revoked_at)}>
                  <RevokeReason reason={c.revoked_reason} />
                </span>
              ) : c.active ? (
                <PermissionChips permissions={c.permissions} />
              ) : (
                "Expired after going unused"
              )}
            </TableCell>
            <NumCell value={c.calls_7d} />
            <NumCell wide value={c.errors_7d} tone="destructive" />
            <NumCell wide value={c.denied_7d} tone="warning" />
            <TableCell className="pr-5 text-right text-muted-foreground">
              <Link
                to="/admin/audit"
                search={{ connection: c.id }}
                className="rounded-sm outline-none hover:text-foreground hover:underline focus-visible:ring-[3px] focus-visible:ring-ring/50"
                aria-label={`Audit log for ${c.agent.name} used by ${c.username}`}
              >
                <When at={c.last_used_at} />
              </Link>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

export function OperationsTable({
  operations,
  limit,
}: {
  operations: OperationUsage[];
  limit?: number;
}) {
  if (operations.length === 0) return <EmptyRow>No calls in the last 7 days.</EmptyRow>;
  const shown = limit ? operations.slice(0, limit) : operations;
  return (
    <Table>
      <TableHeader>
        <TableRow className="hover:bg-transparent">
          <TableHead className="h-10 pl-5">Operation</TableHead>
          <NumHead>Calls</NumHead>
          <NumHead wide>Errors</NumHead>
          <NumHead wide>Denied</NumHead>
          <NumHead wide>People</NumHead>
          <TableHead className="h-10 pr-5 text-right">Last called</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {shown.map((o) => (
          <TableRow key={o.operation} className="h-12 hover:bg-muted/30">
            <TableCell className="pl-5 font-mono text-[13px]">{o.operation}</TableCell>
            <NumCell value={o.calls_7d} />
            <NumCell wide value={o.errors_7d} tone="destructive" />
            <NumCell wide value={o.denied_7d} tone="warning" />
            <NumCell wide value={o.users_7d} />
            <TableCell className="pr-5 text-right text-muted-foreground">
              <When at={o.last_at} />
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

export function OutcomeBadge({ outcome }: { outcome: string }) {
  if (outcome === "error") {
    return (
      <Badge variant="outline" className="border-destructive/25 bg-destructive/10 text-destructive">
        Error
      </Badge>
    );
  }
  if (outcome === "denied") return <Badge variant="warning">Denied</Badge>;
  return null;
}

export function DailyChart({ daily, generatedAt }: { daily: DailyUsage; generatedAt: string }) {
  const { data, config, keys } = useMemo(() => {
    const totals = new Map<string, number>();
    for (const d of daily) totals.set(d.product, (totals.get(d.product) ?? 0) + d.calls);
    const products = [...totals.keys()].sort((a, b) => (totals.get(b) ?? 0) - (totals.get(a) ?? 0));
    const keyOf = new Map(products.map((p, i) => [p, `p${i}`]));

    const byDate = new Map<string, Record<string, number | string>>();
    const end = new Date(generatedAt);
    for (let i = 29; i >= 0; i--) {
      const day = new Date(Date.UTC(end.getUTCFullYear(), end.getUTCMonth(), end.getUTCDate() - i));
      const date = day.toISOString().slice(0, 10);
      byDate.set(
        date,
        Object.fromEntries([["date", date], ...products.map((_, j) => [`p${j}`, 0])]),
      );
    }
    for (const d of daily) {
      const row = byDate.get(d.date) ?? { date: d.date };
      const key = keyOf.get(d.product);
      if (key) row[key] = ((row[key] as number | undefined) ?? 0) + d.calls;
      byDate.set(d.date, row);
    }
    const data = [...byDate.values()].sort((a, b) => String(a.date).localeCompare(String(b.date)));
    const config: ChartConfig = Object.fromEntries(
      products.map((p, i) => [`p${i}`, { label: p, color: `var(--chart-${(i % 5) + 1})` }]),
    );
    return { data, config, keys: products.map((_, i) => `p${i}`) };
  }, [daily, generatedAt]);

  if (keys.length === 0) {
    return (
      <p className="py-16 text-center text-sm text-muted-foreground">
        No calls in the last 30 days.
      </p>
    );
  }

  return (
    <div className="px-2 pt-4 pb-2 sm:px-4">
      <ChartContainer config={config} className="aspect-auto h-64 w-full">
        <BarChart data={data} margin={{ left: 0, right: 8, top: 4 }}>
          <CartesianGrid vertical={false} />
          <XAxis
            dataKey="date"
            tickLine={false}
            axisLine={false}
            tickMargin={8}
            minTickGap={28}
            tickFormatter={(v: string) => formatShortDate(v)}
          />
          <YAxis
            tickLine={false}
            axisLine={false}
            width={40}
            allowDecimals={false}
            tickFormatter={(v: number) => formatCompact(v)}
          />
          <ChartTooltip
            cursor={{ fillOpacity: 0.5 }}
            content={<ChartTooltipContent labelFormatter={(v) => formatShortDate(String(v))} />}
          />
          {keys.length > 1 ? <ChartLegend content={<ChartLegendContent />} /> : null}
          {keys.map((k) => (
            <Bar
              key={k}
              dataKey={k}
              stackId="calls"
              fill={`var(--color-${k})`}
              maxBarSize={22}
              isAnimationActive={false}
            />
          ))}
        </BarChart>
      </ChartContainer>
    </div>
  );
}
