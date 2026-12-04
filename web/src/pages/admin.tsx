import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { LockIcon } from "lucide-react";
import { useMemo } from "react";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";
import { AgentAvatar } from "@/components/agent-avatar";
import { PageHeader } from "@/components/page-header";
import { RequireSession } from "@/components/require-session";
import { ErrorState, PageState } from "@/components/states";
import { Button } from "@/components/ui/button";
import {
  ChartContainer,
  ChartLegend,
  ChartLegendContent,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from "@/components/ui/chart";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { api, ApiError, queryKeys, type Usage } from "@/lib/api";
import {
  formatCompact,
  formatDateTime,
  formatNumber,
  formatShortDate,
  relativeTime,
} from "@/lib/format";
import { cn } from "@/lib/utils";

export function AdminPage() {
  return (
    <RequireSession fallback={<AdminSkeleton />}>
      {(session) => (session.is_admin ? <Admin /> : <Forbidden />)}
    </RequireSession>
  );
}

function Forbidden() {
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

function Admin() {
  const usage = useQuery({ queryKey: queryKeys.usage, queryFn: api.usage });

  if (usage.isPending) return <AdminSkeleton />;
  if (usage.isError) {
    if (usage.error instanceof ApiError && usage.error.status === 403) return <Forbidden />;
    return (
      <>
        <PageHeader title="Usage" />
        <ErrorState
          title="Couldn't load usage"
          error={usage.error}
          onRetry={() => void usage.refetch()}
        />
      </>
    );
  }

  const { totals, products } = usage.data;

  return (
    <div>
      <PageHeader
        title="Usage"
        description={
          <>
            Hosted panda by agent product. Updated{" "}
            <time
              dateTime={usage.data.generated_at}
              title={formatDateTime(usage.data.generated_at)}
            >
              {relativeTime(usage.data.generated_at)}
            </time>
            .
          </>
        }
      />

      <div className="grid grid-cols-2 overflow-hidden rounded-md border bg-card lg:grid-cols-4">
        <Stat
          label="Connected users"
          value={totals.users}
          className="border-r border-b lg:border-b-0"
        />
        <Stat
          label="Active users (7d)"
          value={totals.active_users_7d}
          className="border-b lg:border-r lg:border-b-0"
        />
        <Stat label="Connections" value={totals.connections} className="border-r" />
        <Stat label="Calls (7d)" value={totals.calls_7d} />
      </div>

      <section className="mt-6 rounded-md border bg-card">
        <div className="flex h-14 items-center justify-between border-b px-5">
          <h2 className="text-[15px] font-semibold">Daily calls by product</h2>
          <span className="text-[13px] text-muted-foreground">Last 30 days</span>
        </div>
        <div className="px-2 pt-4 pb-2 sm:px-4">
          <DailyChart usage={usage.data} />
        </div>
      </section>

      <section className="mt-6 overflow-hidden rounded-md border bg-card">
        <div className="flex h-14 items-center border-b px-5">
          <h2 className="text-[15px] font-semibold">Products</h2>
        </div>
        {products.length === 0 ? (
          <p className="px-5 py-10 text-center text-sm text-muted-foreground">
            No agents have connected yet.
          </p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow className="hover:bg-transparent">
                <TableHead className="h-10 pl-5">Product</TableHead>
                <NumHead wide>Connections</NumHead>
                <NumHead wide>Users</NumHead>
                <NumHead wide>Active (7d)</NumHead>
                <NumHead>Calls (7d)</NumHead>
                <NumHead wide>Errors (7d)</NumHead>
                <NumHead wide>Denied (7d)</NumHead>
                <TableHead className="hidden h-10 pr-5 text-right sm:table-cell">
                  Last seen
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {products.map((p) => (
                <TableRow key={p.product} className="h-14 hover:bg-muted/30">
                  <TableCell className="pl-5">
                    <div className="flex items-center gap-2.5">
                      <AgentAvatar agent={{ name: p.product, product: p.product }} size="sm" />
                      <span className="font-medium">{p.product}</span>
                    </div>
                  </TableCell>
                  <NumCell wide value={p.connections} />
                  <NumCell wide value={p.users} />
                  <NumCell wide value={p.active_users_7d} />
                  <NumCell value={p.calls_7d} className="pr-5 sm:pr-2" />
                  <NumCell
                    wide
                    value={p.errors_7d}
                    tone={p.errors_7d > 0 ? "destructive" : undefined}
                  />
                  <NumCell
                    wide
                    value={p.denied_7d}
                    tone={p.denied_7d > 0 ? "warning" : undefined}
                  />
                  <TableCell className="hidden pr-5 text-right text-muted-foreground sm:table-cell">
                    {p.last_seen_at ? (
                      <time dateTime={p.last_seen_at} title={formatDateTime(p.last_seen_at)}>
                        {relativeTime(p.last_seen_at)}
                      </time>
                    ) : (
                      "Never"
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </section>
    </div>
  );
}

function Stat({ label, value, className }: { label: string; value: number; className?: string }) {
  return (
    <div className={cn("px-5 py-5", className)}>
      <div className="text-[13px] leading-5 text-muted-foreground">{label}</div>
      <div className="mt-1 text-[26px] leading-8 font-semibold tabular-nums">
        {formatNumber(value)}
      </div>
    </div>
  );
}

function NumHead({ children, wide }: { children: React.ReactNode; wide?: boolean }) {
  return (
    <TableHead className={cn("h-10 text-right", wide ? "hidden md:table-cell" : "pr-5 sm:pr-2")}>
      {children}
    </TableHead>
  );
}

function NumCell({
  value,
  tone,
  wide,
  className,
}: {
  value: number;
  tone?: "destructive" | "warning";
  wide?: boolean;
  className?: string;
}) {
  return (
    <TableCell
      className={cn(
        "text-right tabular-nums",
        wide && "hidden md:table-cell",
        className,
        tone === "destructive" && "text-destructive",
        tone === "warning" && "text-warning-foreground",
        value === 0 && "text-muted-foreground",
      )}
    >
      {formatNumber(value)}
    </TableCell>
  );
}

function DailyChart({ usage }: { usage: Usage }) {
  const { data, config, keys } = useMemo(() => {
    const totals = new Map<string, number>();
    for (const d of usage.daily) totals.set(d.product, (totals.get(d.product) ?? 0) + d.calls);
    const products = [...totals.keys()].sort((a, b) => (totals.get(b) ?? 0) - (totals.get(a) ?? 0));
    const keyOf = new Map(products.map((p, i) => [p, `p${i}`]));

    const byDate = new Map<string, Record<string, number | string>>();
    const end = new Date(usage.generated_at);
    for (let i = 29; i >= 0; i--) {
      const day = new Date(Date.UTC(end.getUTCFullYear(), end.getUTCMonth(), end.getUTCDate() - i));
      const date = day.toISOString().slice(0, 10);
      byDate.set(
        date,
        Object.fromEntries([["date", date], ...products.map((_, j) => [`p${j}`, 0])]),
      );
    }
    for (const d of usage.daily) {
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
  }, [usage.daily, usage.generated_at]);

  if (keys.length === 0) {
    return (
      <p className="py-16 text-center text-sm text-muted-foreground">
        No calls in the last 30 days.
      </p>
    );
  }

  return (
    <ChartContainer config={config} className="aspect-auto h-72 w-full">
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
          tickFormatter={(v: number) => formatCompact(v)}
        />
        <ChartTooltip
          cursor={{ fillOpacity: 0.5 }}
          content={<ChartTooltipContent labelFormatter={(v) => formatShortDate(String(v))} />}
        />
        <ChartLegend content={<ChartLegendContent />} />
        {keys.map((k) => (
          <Bar key={k} dataKey={k} stackId="calls" fill={`var(--color-${k})`} maxBarSize={22} />
        ))}
      </BarChart>
    </ChartContainer>
  );
}

function AdminSkeleton() {
  return (
    <>
      <PageHeader title="Usage" />
      <Skeleton className="h-[86px] w-full" />
      <Skeleton className="mt-6 h-[360px] w-full" />
      <Skeleton className="mt-6 h-64 w-full" />
    </>
  );
}
